package web

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/aros-utveckling/factory-hub/internal/fakeworker"
	"github.com/aros-utveckling/factory-hub/internal/store"
)

// epicWithDiagram takes a new requirement to an epic in review; the epic
// has one diagram.
func (s planSetup) epicWithDiagram(goal string, diagram []byte) store.Epic {
	s.t.Helper()
	n := s.approve(goal)
	ep := epicFor(goal, n)
	ep.Images = []fakeworker.ReportImage{fakeworker.NewReportImage("d.png", "A diagram", diagram)}
	es := s.propose(ep)
	e := es[len(es)-1]
	s.mustPost("/epics/"+itoa(e.ID)+"/approve", nil)
	s.accepted(s.claim("split"), splitReport())
	s.accepted(s.claim("check"), passReport())
	for i := 0; i < 3; i++ {
		s.accepted(s.claimBuild(), done(fmt.Sprintf("a1b2c3%d%d", e.ID, i)))
	}
	s.finishReview(e)
	if e = s.epic(e.ID); e.State != store.EpicReview {
		s.t.Fatalf("epic is %s, want review", e.State)
	}
	return e
}

var deleteWords = regexp.MustCompile(`(?i)(delete|remove|discard)[^<>"]{0,20}image|image[^<>"]{0,20}(delete|remove)|/images/\d+/(delete|remove)`)

func TestImagesKeptWhenWorkIsFinished(t *testing.T) {
	t.Run("T122: images are kept when their work is finished", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		diagA, diagB := pngBytes(t, 6, 6, 11), pngBytes(t, 7, 7, 12)
		fbA, fbB := pngBytes(t, 8, 8, 13), pngBytes(t, 9, 9, 14)
		msg := pngBytes(t, 10, 10, 15)

		// A session with an image, which is closed afterwards.
		sid := s.openSession(s.pid, s.wid)
		if w := s.postImages(sid, "look", []upFile{{"m.png", msg}}, false); w.Code != http.StatusSeeOther {
			t.Fatalf("send: %d %s", w.Code, w.Body.String())
		}
		s.mustPost("/sessions/"+itoa(sid)+"/close", nil)
		// A done epic: sent back once with an image, then accepted and merged.
		done1 := s.epicWithDiagram("Done work", diagA)
		if w := s.postSendBack(done1.ID, "see the mark-up", []upFile{{"f.png", fbA}}); w.Code != http.StatusSeeOther {
			t.Fatalf("send back: %d %s", w.Code, w.Body.String())
		}
		s.finishCycle(done1)
		s.acceptShown(s.epic(done1.ID))
		// A cancelled epic with the same.
		gone := s.epicWithDiagram("Dropped work", diagB)
		if w := s.postSendBack(gone.ID, "see this too", []upFile{{"g.png", fbB}}); w.Code != http.StatusSeeOther {
			t.Fatalf("send back: %d %s", w.Code, w.Body.String())
		}
		before := len(s.imageFiles())
		if before != 5 {
			t.Fatalf("want 5 files, got %v", s.imageFiles())
		}

		s.accepted(s.claimNew("merge"), merged("m3rge1"))
		s.mustPost("/epics/"+itoa(gone.ID)+"/cancel", nil)
		if s.epic(done1.ID).State != store.EpicDone || s.epic(gone.ID).State != store.EpicCancelled {
			t.Fatalf("states: %s %s", s.epic(done1.ID).State, s.epic(gone.ID).State)
		}
		if sess, err := s.st.Session(sid); err != nil || sess.Open() {
			t.Fatalf("session not closed: %+v %v", sess, err)
		}
		if after := len(s.imageFiles()); after != before || s.imageRowCount() != before {
			t.Fatalf("files %d -> %d, rows %d", before, after, s.imageRowCount())
		}

		type shown struct {
			page, imgURL string
			want         []byte
		}
		var all []shown
		ms, _ := s.st.Messages(sid)
		all = append(all, shown{"/sessions/" + itoa(sid), fmt.Sprintf("/sessions/%d/images/%d", sid, ms[0].Images[0].ID), msg})
		for _, c := range []struct {
			e        store.Epic
			diag, fb []byte
		}{{done1, diagA, fbA}, {gone, diagB, fbB}} {
			ds, err := s.st.EpicImages(c.e.ID)
			sbs, err2 := s.st.EpicSendBacks(c.e.ID)
			if err != nil || err2 != nil || len(ds) != 1 || len(sbs) != 1 || len(sbs[0].Images) != 1 {
				t.Fatalf("%v %v %v %v", ds, sbs, err, err2)
			}
			p := "/epics/" + itoa(c.e.ID)
			all = append(all, shown{p, fmt.Sprintf("%s/images/%d", p, ds[0].ID), c.diag}, shown{p, fmt.Sprintf("%s/images/%d", p, sbs[0].Images[0].ID), c.fb})
		}
		for _, x := range all {
			page := s.get(x.page)
			if page.Code != 200 || !strings.Contains(page.Body.String(), `href="`+x.imgURL+`"`) {
				t.Errorf("%s does not show %s (%d)", x.page, x.imgURL, page.Code)
			}
			if m := deleteWords.FindString(page.Body.String()); m != "" {
				t.Errorf("%s offers to delete an image: %q", x.page, m)
			}
			w := s.get(x.imgURL)
			if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), x.want) || w.Header().Get("Content-Type") != "image/png" {
				t.Errorf("%s: %d %s", x.imgURL, w.Code, w.Header().Get("Content-Type"))
			}
		}
		// No route deletes an image.
		for _, x := range all {
			for _, req := range []*http.Request{
				httptest.NewRequest(http.MethodDelete, x.imgURL, nil),
				httptest.NewRequest(http.MethodPost, x.imgURL+"/delete", nil),
				httptest.NewRequest(http.MethodPost, x.imgURL, strings.NewReader(url.Values{"action": {"delete"}}.Encode())),
			} {
				if w := s.roundTrip(req); w.Code < 400 {
					t.Errorf("%s %s = %d", req.Method, req.URL, w.Code)
				}
			}
		}
		if after := len(s.imageFiles()); after != before || s.imageRowCount() != before {
			t.Fatalf("after delete attempts: files %d, rows %d", after, s.imageRowCount())
		}
		for _, x := range all {
			if w := s.get(x.imgURL); w.Code != 200 || !bytes.Equal(w.Body.Bytes(), x.want) {
				t.Errorf("%s gone after delete attempts: %d", x.imgURL, w.Code)
			}
		}
	})
}

var commitField = regexp.MustCompile(`name="commit" value="([^"]+)"`)

// acceptShown accepts an epic in review at the commit its page offers.
func (s planSetup) acceptShown(e store.Epic) {
	s.t.Helper()
	m := commitField.FindStringSubmatch(s.get("/epics/" + itoa(e.ID)).Body.String())
	if m == nil {
		s.t.Fatal("the page offers no accept")
	}
	s.accept(e, m[1])
}
