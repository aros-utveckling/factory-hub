package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// R55: Approve all protected files.
func TestApproveAllFilesButton(t *testing.T) {
	t.Run("T178: only offered when files need approval", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		e := s.builtWithAsk("a1a1000")
		s.accepted(s.claimReview(), fullReview().FullParts("reqs/a.md", "reqs/b.md"))
		body := s.get("/epics/" + itoa(e.ID)).Body.String()
		if n := strings.Count(body, "data-approve-all"); n != 1 {
			t.Fatalf("buttons: %d", n)
		}
		i := strings.Index(body, "data-approve-all")
		start := strings.LastIndex(body[:i], "<button")
		if !strings.HasPrefix(body[start:], `<button type="button"`) || !strings.Contains(body[start:i], "") {
			t.Error("button is not type=button")
		}
		form := strings.LastIndex(body[:i], "<form")
		if end := strings.Index(body[form:], "</form>"); end < 0 || i-form > end {
			t.Error("button is not inside the accept form")
		}
		if !strings.Contains(body[form:i], "/accept") {
			t.Error("not the accept form")
		}
		if strings.Count(body, `name="ask_file"`) != 2 || strings.Count(body, `name="ask_ok"`) != 1 || strings.Contains(body, "checked") {
			t.Error("ticks wrong or ticked from the start")
		}
		for _, w := range []string{"DIFF-A", "DIFF-B", "explains reqs/a.md", "explains reqs/b.md"} {
			if !strings.Contains(body, w) {
				t.Errorf("missing %q", w)
			}
		}
		if strings.Count(body, `/static/approve-all.js`) != 1 {
			t.Error("script not referenced once")
		}
		js := s.get("/static/approve-all.js")
		if js.Code != http.StatusOK {
			t.Fatalf("script status %d", js.Code)
		}
		src := js.Body.String()
		for _, bad := range []string{"submit", "fetch", "XMLHttpRequest", "toggle"} {
			if strings.Contains(src, bad) {
				t.Errorf("script contains %q", bad)
			}
		}
		// accept is still checked by the hub
		last := "a1a10009"
		if w := s.post("/epics/"+itoa(e.ID)+"/accept", url.Values{"commit": {last}}); w.Code == http.StatusSeeOther {
			t.Error("accepted without ask_ok")
		}
		if w := s.post("/epics/"+itoa(e.ID)+"/accept", url.Values{"commit": {last}, "ask_ok": {"c0ffee1"}}); w.Code != http.StatusConflict {
			t.Errorf("wrong commit: %d", w.Code)
		}
		if ep, _ := s.st.Epic(e.ID); ep.State != "review" {
			t.Errorf("state %s", ep.State)
		}
		s.mustPost("/epics/"+itoa(e.ID)+"/accept", url.Values{"commit": {last}, "ask_ok": {last}})
	})

	t.Run("no button and no script without ask files", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		e, _ := s.activeEpic("Snake")
		for i := 0; i < 3; i++ {
			s.accepted(s.claimBuild(), done("b2b2000"+itoa(int64(i))))
		}
		s.accepted(s.claimReview(), fullReview())
		body := s.get("/epics/" + itoa(e.ID)).Body.String()
		if !strings.Contains(body, "Accept this commit") || strings.Contains(body, "data-approve-all") || strings.Contains(body, "approve-all.js") {
			t.Error("button or script on a page without ask files")
		}
	})
}
