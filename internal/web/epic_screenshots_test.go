package web

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/aros-utveckling/factory-hub/internal/fakeworker"
	"github.com/aros-utveckling/factory-hub/internal/store"
)

// reviewWith finishes the epic's review with the given screenshots or reason.
func (s planSetup) reviewWith(shots []fakeworker.Screenshot, reason string) (store.Epic, *fakeworker.Claim) {
	e, c := s.reviewClaim()
	rep := fullReview().FullParts("reqs/a.md", "reqs/b.md")
	rep.Screenshots, rep.NoScreenshots = shots, reason
	s.accepted(c, rep)
	return e, c
}

func TestEpicPageScreenshots(t *testing.T) {
	t.Run("pair, new view, order, bytes and headers", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		e, c := s.reviewClaim()
		aBytes, bBytes, nBytes := pngBytes(t, 30, 10, 1), pngBytes(t, 30, 12, 2), pngBytes(t, 20, 10, 3)
		a, b, n := s.upload(c.RunID, "a.png", aBytes), s.upload(c.RunID, "b.png", bBytes), s.upload(c.RunID, "n.png", nBytes)
		rep := fullReview().FullParts("reqs/a.md", "reqs/b.md")
		rep.NoScreenshots = ""
		rep.Screenshots = []fakeworker.Screenshot{
			{Caption: "Task <list>", Size: "computer", Image: a, Before: b},
			{Caption: "Fresh page", Size: "phone", Image: n, NewView: true},
		}
		s.accepted(c, rep)
		body := s.get("/epics/" + itoa(e.ID)).Body.String()
		if strings.Contains(body, "Task <list>") || !strings.Contains(body, "Task &lt;list&gt;") {
			t.Error("caption not escaped")
		}
		figs := regexp.MustCompile(`(?s)<figure.*?</figure>`).FindAllString(body, -1)
		if len(figs) != 2 {
			t.Fatalf("figures: %d", len(figs))
		}
		p := "/epics/" + itoa(e.ID) + "/images/"
		for _, w := range []string{">Before<", ">After<", p + itoa(a), p + itoa(b), `loading="lazy"`, `width="30" height="12"`, "alt="} {
			if !strings.Contains(figs[0], w) {
				t.Errorf("pair lacks %q", w)
			}
		}
		if strings.Contains(figs[1], "Before") || !strings.Contains(figs[1], ">New<") || !strings.Contains(figs[1], p+itoa(n)) {
			t.Errorf("new view: %s", figs[1])
		}
		i := strings.Index(body, "Screenshots</h2>")
		for _, after := range []string{"Reviewer's summary"} {
			if j := strings.Index(body, after); j < 0 || j > i {
				t.Errorf("%s not before screenshots", after)
			}
		}
		for _, later := range []string{"Ready for your review", "Build work", ">Tasks</h2>"} {
			if j := strings.Index(body, later); j >= 0 && j < i {
				t.Errorf("%s before screenshots", later)
			}
		}
		w := s.get(p + itoa(a))
		h := w.Header()
		if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), aBytes) || h.Get("Content-Type") != "image/png" || h.Get("X-Content-Type-Options") != "nosniff" ||
			!strings.Contains(h.Get("Content-Security-Policy"), "default-src 'none'") {
			t.Fatalf("image: %d %v", w.Code, h)
		}
		if w := s.get(p + itoa(b)); w.Code != 200 || !bytes.Equal(w.Body.Bytes(), bBytes) {
			t.Errorf("before image: %d", w.Code)
		}
		// sign-in
		_, wk := s.worker("W2", s.pid)
		for _, auth := range []string{"", "Bearer " + wk.Token} {
			req := httptest.NewRequest(http.MethodGet, p+itoa(a), nil)
			if auth != "" {
				req.Header.Set("Authorization", auth)
			}
			w := httptest.NewRecorder()
			s.srv.Handler().ServeHTTP(w, req)
			if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
				t.Errorf("auth %q: %d", auth, w.Code)
			}
		}
		// another epic
		if w := s.get("/epics/" + itoa(e.ID+1000) + "/images/" + itoa(a)); w.Code != 404 {
			t.Errorf("other epic: %d", w.Code)
		}
		// folder away
		dir := s.srv.cfg.Images.Dir()
		os.Rename(dir, dir+".away")
		if w := s.get("/epics/" + itoa(e.ID)); w.Code != 200 {
			t.Errorf("page with folder away: %d", w.Code)
		}
		if w := s.get(p + itoa(a)); w.Code != http.StatusServiceUnavailable {
			t.Errorf("image with folder away: %d", w.Code)
		}
		os.Rename(dir+".away", dir)
	})

	t.Run("a session image is not served under an epic", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		e, c := s.reviewClaim()
		id := s.upload(c.RunID, "u.png", pngBytes(t, 5, 5, 1)) // uploaded but on no screenshot
		rep := fullReview().FullParts("reqs/a.md", "reqs/b.md")
		s.accepted(c, rep)
		if w := s.get("/epics/" + itoa(e.ID) + "/images/" + itoa(id)); w.Code != 404 {
			t.Errorf("unused image: %d", w.Code)
		}
	})

	t.Run("the reason is shown as escaped text", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		e, _ := s.reviewWith(nil, "nothing <b>visible</b> changed")
		body := s.get("/epics/" + itoa(e.ID)).Body.String()
		if !strings.Contains(body, "Screenshots</h2>") || !strings.Contains(body, "nothing &lt;b&gt;visible&lt;/b&gt; changed") || strings.Contains(body, "<figure") {
			t.Error("reason not shown right")
		}
	})

	t.Run("epics without a review or screenshots open", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		s0 := newPlanSetup(t, 0)
		e, _ := s0.activeEpic("g")
		w := s0.get("/epics/" + itoa(e.ID))
		if w.Code != 200 || strings.Contains(w.Body.String(), "Screenshots</h2>") {
			t.Errorf("unreviewed: %d", w.Code)
		}
		e2, c := s.reviewClaim()
		s.accepted(c, fullReview().FullParts("reqs/a.md", "reqs/b.md"))
		// A review from before this change has no rows.
		if _, err := s.st.DB().Exec(`DELETE FROM review_no_screenshots`); err != nil {
			t.Fatal(err)
		}
		w = s.get("/epics/" + itoa(e2.ID))
		if w.Code != 200 || strings.Contains(w.Body.String(), "Screenshots</h2>") {
			t.Errorf("old review: %d", w.Code)
		}
	})
}
