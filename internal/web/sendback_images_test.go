package web

import (
	"bytes"
	"database/sql"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aros-utveckling/factory-hub/internal/images"
	"github.com/aros-utveckling/factory-hub/internal/store"
)

func (s planSetup) postSendBack(epicID int64, text string, files []upFile) *httptest.ResponseRecorder {
	s.t.Helper()
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	mw.WriteField("feedback", text)
	for _, f := range files {
		fw, _ := mw.CreateFormFile("images", f.name)
		fw.Write(f.data)
	}
	mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/epics/"+itoa(epicID)+"/send-back", bytes.NewReader(b.Bytes()))
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return s.roundTrip(req)
}

func (s planSetup) imageFiles() []string {
	es, _ := os.ReadDir(s.srv.cfg.Images.Dir())
	var out []string
	for _, e := range es {
		if e.Name() != images.MarkerName {
			out = append(out, e.Name())
		}
	}
	return out
}

func (s planSetup) imageRowCount() int {
	s.t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(s.dir, "factory-hub.db"))
	if err != nil {
		s.t.Fatal(err)
	}
	defer db.Close()
	var n int
	db.QueryRow(`SELECT COUNT(*) FROM images`).Scan(&n)
	return n
}

func TestSendBackImages(t *testing.T) {
	t.Run("T129: a refused file or missing feedback stops the send back", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		e := s.reviewEpic("Snake")
		w := s.postSendBack(e.ID, "keep this text", []upFile{{"a.png", []byte("just text")}})
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "a.png") || !strings.Contains(w.Body.String(), "keep this text") {
			t.Fatalf("bad file: %d %s", w.Code, w.Body.String())
		}
		if s.epic(e.ID).State != store.EpicReview {
			t.Fatal("epic left review")
		}
		w = s.postSendBack(e.ID, "  ", []upFile{{"a.png", pngBytes(t, 4, 4, 1)}})
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "feedback is required") {
			t.Fatalf("no feedback: %d", w.Code)
		}
		if s.epic(e.ID).State != store.EpicReview || len(s.imageFiles()) != 0 || s.imageRowCount() != 0 {
			t.Fatalf("state %s, files %v, rows %d", s.epic(e.ID).State, s.imageFiles(), s.imageRowCount())
		}
	})

	t.Run("two images shown and opened", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		e := s.reviewEpic("Snake")
		a, b := pngBytes(t, 4, 4, 1), pngBytes(t, 5, 5, 2)
		if w := s.postSendBack(e.ID, "Mark-up attached", []upFile{{"a.png", a}, {"b.png", b}}); w.Code != http.StatusSeeOther {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
		if e = s.epic(e.ID); e.State != store.EpicApproved || e.Cycle != 2 {
			t.Fatalf("%s %d", e.State, e.Cycle)
		}
		sbs, err := s.st.EpicSendBacks(e.ID)
		if err != nil || len(sbs) != 1 || len(sbs[0].Images) != 2 || sbs[0].Text != "Mark-up attached" {
			t.Fatalf("%+v %v", sbs, err)
		}
		page := s.get("/epics/" + itoa(e.ID)).Body.String()
		for i, want := range [][]byte{a, b} {
			u := fmt.Sprintf("/epics/%d/images/%d", e.ID, sbs[0].Images[i].ID)
			if !strings.Contains(page, u) {
				t.Errorf("page lacks %s", u)
			}
			if w := s.get(u); w.Code != 200 || !bytes.Equal(w.Body.Bytes(), want) {
				t.Errorf("image %d: %d", i, w.Code)
			}
		}
		if ds, _ := s.st.EpicImages(e.ID); len(ds) != 0 {
			t.Errorf("feedback images listed as diagrams: %v", ds)
		}
		p2 := s.epic(e.ID)
		_ = p2
		if w := s.get(fmt.Sprintf("/epics/%d/images/%d", e.ID+1000, sbs[0].Images[0].ID)); w.Code != http.StatusNotFound {
			t.Errorf("other epic: %d", w.Code)
		}
	})

	t.Run("limits", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		e := s.reviewEpic("Snake")
		big := append(pngBytes(t, 4, 4, 1), make([]byte, 10<<20+1)...)
		if w := s.postSendBack(e.ID, "keep", []upFile{{"big.png", big}}); w.Code != 422 || !strings.Contains(w.Body.String(), "bigger than") || !strings.Contains(w.Body.String(), "keep") {
			t.Fatalf("big: %d", w.Code)
		}
		var many []upFile
		for i := 0; i < 11; i++ {
			many = append(many, upFile{fmt.Sprintf("%d.png", i), pngBytes(t, 4, 4, i)})
		}
		if w := s.postSendBack(e.ID, "keep", many); w.Code != 422 || !strings.Contains(w.Body.String(), "at most") {
			t.Fatalf("many: %d", w.Code)
		}
		if s.epic(e.ID).State != store.EpicReview || len(s.imageFiles()) != 0 || s.imageRowCount() != 0 {
			t.Fatal("something was left")
		}
	})

	t.Run("database failure leaves no files", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		e := s.reviewEpic("Snake")
		db, err := sql.Open("sqlite", "file:"+filepath.Join(s.dir, "factory-hub.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err := db.Exec(`CREATE TRIGGER boom BEFORE INSERT ON epic_event_images BEGIN SELECT RAISE(ABORT, 'boom'); END`); err != nil {
			t.Fatal(err)
		}
		w := s.postSendBack(e.ID, "x", []upFile{{"a.png", pngBytes(t, 4, 4, 1)}})
		if w.Code < 400 || s.epic(e.ID).State != store.EpicReview || len(s.imageFiles()) != 0 || s.imageRowCount() != 0 {
			t.Fatalf("%d %s", w.Code, s.epic(e.ID).State)
		}
	})

	t.Run("image folder away and back", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		e := s.reviewEpic("Snake")
		orig := s.srv.cfg.Images
		keep := pngBytes(t, 4, 4, 3)
		if w := s.postSendBack(e.ID, "first", []upFile{{"a.png", keep}}); w.Code != http.StatusSeeOther {
			t.Fatalf("%d", w.Code)
		}
		sbs, _ := s.st.EpicSendBacks(e.ID)
		u := fmt.Sprintf("/epics/%d/images/%d", e.ID, sbs[0].Images[0].ID)
		s.srv.cfg.Images = images.New(t.TempDir())
		if w := s.get("/epics/" + itoa(e.ID)); w.Code != 200 || !strings.Contains(w.Body.String(), "the image may be unavailable") {
			t.Fatalf("page %d", w.Code)
		}
		if w := s.get(u); w.Code != http.StatusServiceUnavailable {
			t.Fatalf("image %d", w.Code)
		}
		s.srv.cfg.Images = orig
		if w := s.get(u); w.Code != 200 || !bytes.Equal(w.Body.Bytes(), keep) {
			t.Fatalf("back: %d", w.Code)
		}
		// Send back again from a new review, with the folder away.
		s2 := newPlanSetup(t, 0)
		e2 := s2.reviewEpic("Snake")
		s2.srv.cfg.Images = images.New(t.TempDir())
		w := s2.postSendBack(e2.ID, "keep me", []upFile{{"a.png", pngBytes(t, 4, 4, 1)}})
		if w.Code != 422 || !strings.Contains(w.Body.String(), "image folder is not available") || !strings.Contains(w.Body.String(), "keep me") {
			t.Fatalf("away: %d %s", w.Code, w.Body.String())
		}
		if s2.epic(e2.ID).State != store.EpicReview {
			t.Fatal("left review")
		}
		if w := s2.postSendBack(e2.ID, "text only", nil); w.Code != http.StatusSeeOther {
			t.Fatalf("text only: %d", w.Code)
		}
	})

	t.Run("after a failed merge", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		e, last := s.builtEpic("Snake")
		s.accept(e, last)
		c := s.claimNew("merge")
		s.setState(c.TaskID, store.TaskFailed)
		if w := s.postSendBack(e.ID, "retry", []upFile{{"a.png", pngBytes(t, 4, 4, 1)}}); w.Code != http.StatusSeeOther {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
		if sbs, _ := s.st.EpicSendBacks(e.ID); len(sbs) != 1 || len(sbs[0].Images) != 1 {
			t.Fatalf("%+v", sbs)
		}
	})

	t.Run("urlencoded and wrong state", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		e := s.reviewEpic("Snake")
		s.mustPost("/epics/"+itoa(e.ID)+"/send-back", url.Values{"feedback": {"plain"}})
		if w := s.postSendBack(e.ID, "again", []upFile{{"a.png", pngBytes(t, 4, 4, 1)}}); w.Code != http.StatusConflict {
			t.Fatalf("%d", w.Code)
		}
		if s.imageRowCount() != 0 {
			t.Fatal("rows left")
		}
	})
}
