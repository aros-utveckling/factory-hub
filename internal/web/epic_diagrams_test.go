package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aros-utveckling/factory-hub/internal/fakeworker"
	"github.com/aros-utveckling/factory-hub/internal/store"
)

// diagramSetup is a plan task that has been claimed, for two requirements.
type diagramSetup struct {
	planSetup
	r1, r2 int64
	claim1 *fakeworker.Claim
}

func newDiagramSetup(t *testing.T) diagramSetup {
	s := newPlanSetup(t, 2)
	s.startPlan(1, 2)
	return diagramSetup{planSetup: s, r1: 1, r2: 2, claim1: s.claim("plan")}
}

func (s diagramSetup) files() []string {
	es, _ := os.ReadDir(s.srv.cfg.Images.Dir())
	var out []string
	for _, e := range es {
		if e.Name() != ".factory-hub-images" {
			out = append(out, e.Name())
		}
	}
	return out
}

func (s diagramSetup) plan(imgs ...fakeworker.ReportImage) fakeworker.Report {
	e1 := epicFor("First", s.r1)
	e1.Images = imgs
	return fakeworker.Report{Outcome: "success", Summary: "planned", Epics: []fakeworker.Epic{e1, epicFor("Second", s.r2)}}
}

func (s diagramSetup) imageRows() int {
	var n int
	s.st.DB().QueryRow(`SELECT COUNT(*) FROM images`).Scan(&n)
	return n
}

func TestEpicDiagrams(t *testing.T) {
	a, b := pngBytes(t, 8, 6, 1), pngBytes(t, 9, 6, 2)
	two := func() []fakeworker.ReportImage {
		return []fakeworker.ReportImage{fakeworker.NewReportImage("a.png", "The flow", a), fakeworker.NewReportImage("b.png", "The data", b)}
	}

	t.Run("a plan with diagrams on one epic shows them before Reject", func(t *testing.T) {
		s := newDiagramSetup(t)
		s.accepted(s.claim1, s.plan(two()...))
		es := s.epics()
		if len(es) != 2 {
			t.Fatal(len(es))
		}
		page := s.get("/epics/" + itoa(es[0].ID)).Body.String()
		i1, i2, rej := strings.Index(page, "The flow"), strings.Index(page, "The data"), strings.Index(page, "<h2>Reject</h2>")
		if i1 < 0 || i2 < i1 || rej < i2 || !strings.Contains(page, "<h2>Diagrams</h2>") {
			t.Fatalf("diagrams are not before Reject: %d %d %d", i1, i2, rej)
		}
		imgs, err := s.st.EpicImages(es[0].ID)
		if err != nil || len(imgs) != 2 {
			t.Fatal(imgs, err)
		}
		for i, want := range [][]byte{a, b} {
			w := s.get("/epics/" + itoa(es[0].ID) + "/images/" + itoa(imgs[i].ID))
			if w.Code != 200 || w.Body.String() != string(want) || w.Header().Get("Content-Type") != "image/png" {
				t.Fatalf("image %d: %d", i, w.Code)
			}
			if !strings.Contains(page, `href="/epics/`+itoa(es[0].ID)+`/images/`+itoa(imgs[i].ID)+`"`) {
				t.Fatal("no link to full size")
			}
		}
		if p2 := s.get("/epics/" + itoa(es[1].ID)).Body.String(); strings.Contains(p2, "Diagrams") {
			t.Fatal("the second epic has a Diagrams card")
		}
	})

	t.Run("a bad diagram refuses the plan and keeps nothing", func(t *testing.T) {
		s := newDiagramSetup(t)
		r := s.refused(s.claim1, s.plan(fakeworker.NewReportImage("a.png", "ok", a), fakeworker.NewReportImage("x.txt", "Not a picture", []byte("hello"))))
		if body := string(r.Body); !strings.Contains(body, "epic 1, image 2 (Not a picture)") {
			t.Fatal(body)
		}
		if len(s.epics()) != 0 || s.imageRows() != 0 || len(s.files()) != 0 {
			t.Fatal("something was kept")
		}
		s.accepted(s.claim1, s.plan(two()...))
		if len(s.epics()) != 2 {
			t.Fatal("corrected plan not accepted")
		}
	})

	t.Run("a plan refused for another reason leaves no files", func(t *testing.T) {
		s := newDiagramSetup(t)
		rep := s.plan(two()...)
		rep.Epics[1].Goal = ""
		s.refused(s.claim1, rep)
		if len(s.epics()) != 0 || s.imageRows() != 0 || len(s.files()) != 0 {
			t.Fatal("something was kept")
		}
	})

	t.Run("the same plan sent twice gives the same answer and no extra files", func(t *testing.T) {
		s := newDiagramSetup(t)
		rep := s.plan(two()...)
		r1, _ := s.wk.Report(s.claim1.RunID, rep)
		files, rows := len(s.files()), s.imageRows()
		r2, _ := s.wk.Report(s.claim1.RunID, rep)
		if r1.Status != 200 || r2.Status != 200 || string(r1.Body) != string(r2.Body) {
			t.Fatal(r1.Status, r2.Status, string(r2.Body))
		}
		if len(s.epics()) != 2 || len(s.files()) != files || s.imageRows() != rows || files != 2 {
			t.Fatalf("epics %d files %d/%d rows %d/%d", len(s.epics()), len(s.files()), files, s.imageRows(), rows)
		}
	})

	t.Run("access rules", func(t *testing.T) {
		s := newDiagramSetup(t)
		s.accepted(s.claim1, s.plan(two()...))
		es := s.epics()
		imgs, _ := s.st.EpicImages(es[0].ID)
		url := "/epics/" + itoa(es[0].ID) + "/images/" + itoa(imgs[0].ID)
		if w := s.get("/epics/" + itoa(es[1].ID) + "/images/" + itoa(imgs[0].ID)); w.Code != 404 {
			t.Fatal("image of another epic:", w.Code)
		}
		// an image of a session
		sid := s.openSession(s.pid, s.wid)
		s.postImages(sid, "x", []upFile{{"s.png", pngBytes(t, 4, 4, 9)}}, false)
		ms, _ := s.st.Messages(sid)
		if w := s.get("/epics/" + itoa(es[0].ID) + "/images/" + itoa(ms[0].Images[0].ID)); w.Code != 404 {
			t.Fatal("image of a session:", w.Code)
		}
		w := httptest.NewRecorder()
		s.srv.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, url, nil))
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
			t.Fatal("without sign-in:", w.Code)
		}
	})

	t.Run("the page answers with the image folder away", func(t *testing.T) {
		s := newDiagramSetup(t)
		s.accepted(s.claim1, s.plan(two()...))
		es := s.epics()
		marker := filepath.Join(s.srv.cfg.Images.Dir(), ".factory-hub-images")
		os.Remove(marker)
		if w := s.get("/epics/" + itoa(es[0].ID)); w.Code != 200 || !strings.Contains(w.Body.String(), "The flow") {
			t.Fatal(w.Code)
		}
	})

	t.Run("diagrams stay after edit and approval", func(t *testing.T) {
		s := newDiagramSetup(t)
		s.accepted(s.claim1, s.plan(two()...))
		e := s.epics()[0]
		f := map[string][]string{"title": {"New title"}, "goal": {e.Goal}, "criteria": {e.Criteria}, "test_note": {e.TestNote}, "priority": {"2"}, "requirement": {"1"}}
		w := s.post("/epics/"+itoa(e.ID)+"/edit", f)
		if w.Code != http.StatusSeeOther {
			t.Fatal(w.Code, w.Body.String())
		}
		if got := s.epic(e.ID); got.Title != "New title" {
			t.Fatal("edit did not apply")
		}
		s.mustPost("/epics/"+itoa(e.ID)+"/approve", nil)
		if s.epic(e.ID).State == store.EpicProposed {
			t.Fatal("not approved")
		}
		page := s.get("/epics/" + itoa(e.ID)).Body.String()
		if !strings.Contains(page, "The flow") || !strings.Contains(page, "The data") {
			t.Fatal("diagrams gone")
		}
	})
}
