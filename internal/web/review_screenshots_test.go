package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/aros-utveckling/factory-hub/internal/fakeworker"
	"github.com/aros-utveckling/factory-hub/internal/images"
	"github.com/aros-utveckling/factory-hub/internal/store"
)

func (s planSetup) upload(runID int64, name string, data []byte) int64 {
	s.t.Helper()
	r, err := s.wk.UploadImage(runID, name, data)
	if err != nil || r.Status != http.StatusOK {
		s.t.Fatalf("upload: %v %v", r, err)
	}
	var out struct {
		ID, Width, Height int64
	}
	if err := json.Unmarshal(r.Body, &out); err != nil || out.ID == 0 {
		s.t.Fatalf("upload answer %s %v", r.Body, err)
	}
	return out.ID
}

func (s planSetup) imageFiles() int {
	es, _ := os.ReadDir(s.srv.cfg.Images.Dir())
	n := 0
	for _, e := range es {
		if e.Name() != images.MarkerName {
			n++
		}
	}
	return n
}

func (s planSetup) reviewClaim() (store.Epic, *fakeworker.Claim) {
	e := s.builtWithAsk("c1c1000")
	return e, s.claimReview()
}

func TestReviewScreenshotUpload(t *testing.T) {
	t.Run("a held review run uploads a picture, and the same bytes give the same ID", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		_, c := s.reviewClaim()
		img := pngBytes(t, 20, 10, 1)
		a := s.upload(c.RunID, "a.png", img)
		b := s.upload(c.RunID, "again.png", img)
		if a != b || s.imageFiles() != 1 {
			t.Fatalf("ids %d %d, files %d", a, b, s.imageFiles())
		}
		s.upload(c.RunID, "other.png", pngBytes(t, 20, 10, 2))
		if s.imageFiles() != 2 {
			t.Fatalf("files %d", s.imageFiles())
		}
	})

	t.Run("other worker, ended run, other kind and no token are refused", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		_, c := s.reviewClaim()
		img := pngBytes(t, 5, 5, 1)
		_, other := s.worker("W2", s.pid)
		if r, _ := other.UploadImage(c.RunID, "a.png", img); r.Status != 403 {
			t.Fatalf("other worker: %v", r)
		}
		anon := fakeworker.New(s.url(), "")
		if r, _ := anon.UploadImage(c.RunID, "a.png", img); r.Status != 401 {
			t.Fatalf("no token: %v", r)
		}
		s.accepted(c, fullReview().FullParts("reqs/a.md", "reqs/b.md"))
		if r, _ := s.wk.UploadImage(c.RunID, "a.png", img); r.Status != 409 {
			t.Fatalf("ended run: %v", r)
		}
		s2 := newPlanSetup(t, 0)
		s2.activeEpic("Snake")
		b := s2.claimBuild()
		if r, _ := s2.wk.UploadImage(b.RunID, "a.png", img); r.Status != 404 {
			t.Fatalf("build run: %v", r)
		}
		if s.imageFiles() != 0 || s2.imageFiles() != 0 {
			t.Fatal("a file was stored")
		}
	})

	t.Run("wrong content, too big and folder away give no file", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		_, c := s.reviewClaim()
		if r, _ := s.wk.UploadImage(c.RunID, "a.png", []byte("just text")); r.Status != 400 || r.Err().Error != "invalid" {
			t.Fatalf("text: %v", r)
		}
		if r, _ := s.wk.UploadImage(c.RunID, "big.png", append(pngBytes(t, 4, 4, 1), bytes.Repeat([]byte{0}, 10<<20)...)); r.Status != 400 {
			t.Fatalf("big: %v", r)
		}
		if s.imageFiles() != 0 {
			t.Fatal("a file was stored")
		}
		dir := s.srv.cfg.Images.Dir()
		if err := os.Rename(dir, dir+".away"); err != nil {
			t.Fatal(err)
		}
		if r, _ := s.wk.UploadImage(c.RunID, "a.png", pngBytes(t, 4, 4, 1)); r.Status != 503 || r.Err().Error != "image_unavailable" {
			t.Fatalf("away: %v", r)
		}
		os.Rename(dir+".away", dir)
		if s.imageFiles() != 0 {
			t.Fatal("a file was stored")
		}
		s.upload(c.RunID, "a.png", pngBytes(t, 4, 4, 1)) // nothing was recorded by the failures
	})
}

func TestReviewScreenshotReport(t *testing.T) {
	shots := func(rep fakeworker.Report, sh ...fakeworker.Screenshot) fakeworker.Report {
		rep.NoScreenshots = ""
		rep.Screenshots = sh
		return rep
	}
	t.Run("valid screenshots are accepted and read back in order", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		e, c := s.reviewClaim()
		after1, before1 := s.upload(c.RunID, "a1.png", pngBytes(t, 30, 10, 1)), s.upload(c.RunID, "b1.png", pngBytes(t, 30, 12, 2))
		after2 := s.upload(c.RunID, "a2.png", pngBytes(t, 10, 10, 3))
		rep := shots(fullReview().FullParts("reqs/a.md", "reqs/b.md"),
			fakeworker.Screenshot{Caption: " Task list ", Size: "computer", Image: after1, Before: before1},
			fakeworker.Screenshot{Caption: "New page", Size: "phone", Image: after2, NewView: true})
		s.accepted(c, rep)
		rr, err := s.st.EpicReview(e.ID)
		if err != nil || len(rr.Screenshots) != 2 || rr.NoScreenshots != "" {
			t.Fatalf("%+v %v", rr, err)
		}
		a, b := rr.Screenshots[0], rr.Screenshots[1]
		if a.Caption != "Task list" || a.Size != "computer" || a.After.ID != after1 || a.Before == nil || a.Before.ID != before1 || a.After.Height != 10 || a.Before.Height != 12 {
			t.Errorf("first %+v", a)
		}
		if b.Caption != "New page" || b.Before != nil || !b.NewView || b.After.ID != after2 {
			t.Errorf("second %+v", b)
		}
		if _, err := s.st.ReviewImage(e.ID, before1); err != nil {
			t.Errorf("before image: %v", err)
		}
		if _, err := s.st.ReviewImage(e.ID+1000, before1); err == nil {
			t.Error("image served for another epic")
		}
	})

	t.Run("a reason instead of screenshots is read back", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		e, c := s.reviewClaim()
		s.accepted(c, fullReview().FullParts("reqs/a.md", "reqs/b.md"))
		rr, _ := s.st.EpicReview(e.ID)
		if len(rr.Screenshots) != 0 || rr.NoScreenshots != "nothing visible changed" {
			t.Fatalf("%+v", rr)
		}
	})

	t.Run("a report without either field is refused, naming both and the worker update", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		_, c := s.reviewClaim()
		base := fullReview().FullParts("reqs/a.md", "reqs/b.md")
		spaces := base
		spaces.NoScreenshots = "   \t "
		empty := base
		empty.NoScreenshots, empty.Screenshots = "", []fakeworker.Screenshot{}
		none := base
		none.NoScreenshots = ""
		for name, rep := range map[string]fakeworker.Report{"older worker": none, "blank reason": spaces, "empty list": empty} {
			r := s.refused(c, rep)
			for _, w := range []string{"screenshots", "no_screenshots", "update the worker"} {
				if !strings.Contains(string(r.Body), w) {
					t.Errorf("%s: want %q in %s", name, w, r.Body)
				}
			}
		}
	})

	t.Run("bad screenshots are refused, name the screenshot, and the task stays running", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		_, c := s.reviewClaim()
		o := s.upload(c.RunID, "a.png", pngBytes(t, 30, 10, 1))
		o2 := s.upload(c.RunID, "b.png", pngBytes(t, 40, 10, 2))
		base := fullReview().FullParts("reqs/a.md", "reqs/b.md")
		cases := []struct {
			name string
			rep  fakeworker.Report
			want string
		}{
			{"no caption", shots(base, fakeworker.Screenshot{Caption: "  ", Size: "phone", Image: o, NewView: true}), `screenshot 1: the caption is empty`},
			{"bad size", shots(base, fakeworker.Screenshot{Caption: "X", Size: "tablet", Image: o, NewView: true}), `screenshot 1 "X": size`},
			{"neither", shots(base, fakeworker.Screenshot{Caption: "A", Size: "phone", Image: o, NewView: true}, fakeworker.Screenshot{Caption: "Task list", Size: "phone", Image: o}),
				`screenshot 2 "Task list": no before picture and not marked as a new view`},
			{"both", shots(base, fakeworker.Screenshot{Caption: "Both", Size: "phone", Image: o, Before: o, NewView: true}), `screenshot 1 "Both"`},
			{"other run", shots(base, fakeworker.Screenshot{Caption: "Far", Size: "phone", Image: 9999, NewView: true}), `screenshot 1 "Far": the picture was not uploaded by this run`},
			{"width", shots(base, fakeworker.Screenshot{Caption: "Wide", Size: "phone", Image: o, Before: o2}), `screenshot 1 "Wide": before is 40 px wide and after 30 px`},
			{"reason and screenshots", func() fakeworker.Report {
				r := shots(base, fakeworker.Screenshot{Caption: "A", Size: "phone", Image: o, NewView: true})
				r.NoScreenshots = "none"
				return r
			}(), "not both"},
		}
		for _, tc := range cases {
			r := s.refused(c, tc.rep)
			var e struct{ Problems []string }
			json.Unmarshal(r.Body, &e)
			if !strings.Contains(strings.Join(e.Problems, "|"), tc.want) {
				t.Errorf("%s: want %q in %s", tc.name, tc.want, r.Body)
			}
		}
		many := make([]fakeworker.Screenshot, 41)
		for i := range many {
			many[i] = fakeworker.Screenshot{Caption: "A", Size: "phone", Image: o, NewView: true}
		}
		if r := s.refused(c, shots(base, many...)); !strings.Contains(string(r.Body), "at most 40") {
			t.Errorf("many: %s", r.Body)
		}
	})

}
