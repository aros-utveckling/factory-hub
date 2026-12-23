package web

import (
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// badgeClass returns the class of the badge showing word on page, or "".
func badgeClass(page, word string) string {
	m := regexp.MustCompile(`<span class="(badge[^"]*)">` + regexp.QuoteMeta(word) + `</span>`).FindStringSubmatch(page)
	if m == nil {
		return ""
	}
	return m[1]
}

func (s planSetup) humanResult(n int64, result, note string) {
	s.t.Helper()
	r, err := s.st.Requirement(s.pid, n)
	if err != nil {
		s.t.Fatal(err)
	}
	s.mustPost("/projects/"+itoa(s.pid)+"/requirements/"+itoa(n)+"/results", url.Values{"test": {"T" + itoa(r.Approved.Tests[0].Number)}, "result": {result}, "note": {note}})
}

func neutralBadge(t *testing.T, page, word string) {
	t.Helper()
	c := badgeClass(page, word)
	if c == "" {
		t.Errorf("no badge shows %q", word)
	} else if strings.Contains(c, "badge--success") || strings.Contains(c, "badge--danger") {
		t.Errorf("badge for %q is %q, want neither success nor danger", word, c)
	}
}

func TestRQ2_ProgressColours(t *testing.T) {
	s := newPlanSetup(t, 0)
	ver := s.approveTests("Verified", "human")
	s.mergeEpicFor(ver, func() {})
	s.humanResult(ver, "pass", "")
	fail := s.approveTests("Failing", "human")
	s.mergeEpicFor(fail, func() {})
	s.humanResult(fail, "fail", "It broke.")
	built := s.approveTests("Built", "human")
	s.mergeEpicFor(built, func() {})
	unc := s.approveTests("Uncovered", "human")
	work := s.approveTests("Working", "human")
	proj := "/projects/" + itoa(s.pid)
	reqURL := func(n int64) string { return proj + "/requirements/" + itoa(n) }

	t.Run("T7: requirement pages colour verified, failing and uncovered", func(t *testing.T) {
		if c := badgeClass(s.get(reqURL(ver)).Body.String(), "verified"); c != "badge badge--success" {
			t.Errorf("verified badge %q", c)
		}
		if c := badgeClass(s.get(reqURL(fail)).Body.String(), "failing"); c != "badge badge--danger" {
			t.Errorf("failing badge %q", c)
		}
		neutralBadge(t, s.get(reqURL(unc)).Body.String(), "uncovered")
	})

	t.Run("T8: home page shows built without success or danger", func(t *testing.T) {
		neutralBadge(t, s.get("/").Body.String(), "built")
	})

	t.Run("T6: Requirements page colours each progress state", func(t *testing.T) {
		s.mergeEpicFor(work, func() {
			page := s.get("/requirements").Body.String()
			if !strings.Contains(page, `<span class="badge badge--success">verified</span>`) {
				t.Error("no success badge for verified")
			}
			if !strings.Contains(page, `<span class="badge badge--danger">failing</span>`) {
				t.Error("no danger badge for failing")
			}
			for _, w := range []string{"uncovered", "in work", "built"} {
				neutralBadge(t, page, w)
			}
		})
	})
}
