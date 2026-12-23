package web

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/aros-utveckling/factory-hub/internal/fakeworker"
	"github.com/aros-utveckling/factory-hub/internal/store"
)

type fbImage struct {
	Feedback int    `json:"feedback"`
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Type     string `json:"type"`
	Size     int64  `json:"size"`
	SHA256   string `json:"sha256"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
}

// fbPart is the feedback fields of a split, check or build claim.
func fbPart(t *testing.T, raw []byte) (texts []string, imgs []fbImage, has map[string]bool) {
	t.Helper()
	m := decode(t, raw)
	has = map[string]bool{}
	for k := range m {
		has[k] = true
	}
	var p struct {
		Feedback       []string  `json:"feedback"`
		FeedbackImages []fbImage `json:"feedback_images"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	return p.Feedback, p.FeedbackImages, has
}

func (s planSetup) fetchOK(c *fakeworker.Claim, im fbImage, want []byte) {
	s.t.Helper()
	r, err := s.wk.FetchImage(c.RunID, im.ID)
	sum := sha256.Sum256(want)
	if err != nil || r.Status != 200 || string(r.Body) != string(want) || hex.EncodeToString(sum[:]) != im.SHA256 || im.Size != int64(len(want)) {
		s.t.Fatalf("%s run fetch of %d: %d %v", c.Kind, im.ID, r.Status, err)
	}
}

func TestFeedbackImagesInClaims(t *testing.T) {
	a, b := pngBytes(t, 4, 3, 1), pngBytes(t, 5, 6, 2)

	t.Run("claims list the text and both images; fetch rights", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		_, w2 := s.harness.worker("W2", s.pid)
		s.approvedEpic("Other")
		oc, _, err := w2.ClaimKinds(0, []string{"split"}, "", "")
		if err != nil || oc == nil || oc.Kind != "split" {
			t.Fatalf("other claim %+v %v", oc, err)
		}
		e := s.reviewEpic("Snake")
		if w := s.postSendBack(e.ID, "Mark-up attached", []upFile{{"a.png", a}, {"b.png", b}}); w.Code != http.StatusSeeOther {
			t.Fatalf("%d", w.Code)
		}
		check := func(c *fakeworker.Claim, raw []byte) {
			texts, imgs, has := fbPart(t, raw)
			if len(texts) != 1 || texts[0] != "Mark-up attached" || len(imgs) != 2 || !has["feedback_images"] {
				t.Fatalf("%s: %v %+v", c.Kind, texts, imgs)
			}
			for i, want := range [][]byte{a, b} {
				im := imgs[i]
				if im.Feedback != 1 || im.Type != "image/png" || im.Name != []string{"a.png", "b.png"}[i] || im.Width == 0 || im.Height == 0 {
					t.Fatalf("%s image %d: %+v", c.Kind, i, im)
				}
				s.fetchOK(c, im, want)
				if r, _ := w2.FetchImage(c.RunID, im.ID); r.Status == 200 {
					t.Fatalf("another worker got the image")
				}
			}
		}
		sp := s.claimNew("split")
		check(sp, sp.Split)
		_, imgs, _ := fbPart(t, sp.Split)
		s.accepted(sp, splitReport())
		if r, _ := s.wk.FetchImage(sp.RunID, imgs[0].ID); r.Status == 200 {
			t.Fatal("ended run fetched an image")
		}
		ck := s.claimNew("check")
		check(ck, ck.Check)
		s.accepted(ck, passReport())
		bd := s.claimBuild()
		check(bd, bd.Build)
		if r, _ := w2.FetchImage(oc.RunID, imgs[0].ID); r.Status != 404 {
			t.Fatalf("other epic's run: %d", r.Status)
		}
		// With the image folder away the claim works and the fetch gives 503.
		files, _ := os.ReadDir(s.srv.cfg.Images.Dir())
		for _, f := range files {
			if f.Name() != "" && f.Name()[0] != '.' {
				os.Remove(filepath.Join(s.srv.cfg.Images.Dir(), f.Name()))
			}
		}
		if r, _ := s.wk.FetchImage(bd.RunID, imgs[0].ID); r.Status != 503 || r.Err().Error != "image_unavailable" {
			t.Fatalf("folder away: %d", r.Status)
		}
		s.accepted(bd, done("c0ffee1"))
	})

	t.Run("a review run can't fetch, two send backs keep their own images", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		e := s.reviewEpic("Snake")
		s.postSendBack(e.ID, "first", []upFile{{"a.png", a}})
		s.finishCycle(e)
		s.postSendBack(e.ID, "second", []upFile{{"b.png", b}})
		sp := s.claimNew("split")
		texts, imgs, _ := fbPart(t, sp.Split)
		if len(texts) != 2 || len(imgs) != 2 || imgs[0].Feedback != 1 || imgs[1].Feedback != 2 || texts[0] != "first" || texts[1] != "second" {
			t.Fatalf("%v %+v", texts, imgs)
		}
		s.fetchOK(sp, imgs[0], a)
		s.fetchOK(sp, imgs[1], b)
		s.accepted(sp, splitReport())
		s.accepted(s.claimNew("check"), passReport())
		bd := s.claimBuild()
		_, bimgs, _ := fbPart(t, bd.Build)
		if len(bimgs) != 2 || bimgs[1].Feedback != 2 {
			t.Fatalf("build: %+v", bimgs)
		}
		s.accepted(bd, done("d00d001"))
		s.accepted(s.claimBuild(), done("d00d002"))
		s.accepted(s.claimBuild(), done("d00d003"))
		rv := s.claimReview()
		if r, _ := s.wk.FetchImage(rv.RunID, imgs[0].ID); r.Status != 404 {
			t.Fatalf("review run: %d", r.Status)
		}
	})

	t.Run("an epic never sent back has no feedback fields", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		s.approvedEpic("Snake")
		sp := s.claim("split")
		_, _, has := fbPart(t, sp.Split)
		if has["feedback_images"] || !has["feedback"] {
			t.Fatalf("split: %v", has)
		}
		s.accepted(sp, splitReport())
		ck := s.claim("check")
		_, _, has = fbPart(t, ck.Check)
		if has["feedback_images"] {
			t.Fatal("check has feedback_images")
		}
		s.accepted(ck, passReport())
		_, _, has = fbPart(t, s.claimBuild().Build)
		if has["feedback_images"] || has["feedback"] {
			t.Fatalf("build: %v", has)
		}
	})

	t.Run("a send back without images has feedback and no images", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		e := s.reviewEpic("Snake")
		s.mustPost("/epics/"+itoa(e.ID)+"/send-back", url.Values{"feedback": {"plain"}})
		sp := s.claimNew("split")
		texts, _, has := fbPart(t, sp.Split)
		if len(texts) != 1 || has["feedback_images"] {
			t.Fatalf("%v %v", texts, has)
		}
	})
}

// finishCycle runs a sent-back epic through split, check, builds and review.
func (s planSetup) finishCycle(e store.Epic) {
	s.t.Helper()
	s.accepted(s.claimNew("split"), splitReport())
	s.accepted(s.claimNew("check"), passReport())
	for i := 0; i < 3; i++ {
		s.accepted(s.claimBuild(), done("beef00"+itoa(int64(i))))
	}
	s.finishReview(e)
}
