package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestA39_ProjectFormRequiresFields(t *testing.T) {
	h := newHarness(t)
	full := url.Values{"name": {"Game"}, "repo_url": {"git@x:game"}, "base_branch": {"main"}, "test_approach": {"unit tests"}}
	for _, missing := range []string{"name", "repo_url", "base_branch", "test_approach"} {
		form := url.Values{}
		for k, v := range full {
			if k != missing {
				form[k] = v
			}
		}
		if w := h.post("/projects", form); w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("without %s: %d", missing, w.Code)
		}
	}
	if ps, _ := h.st.Projects(); len(ps) != 0 {
		t.Fatalf("refused forms created %d projects", len(ps))
	}
	w := h.post("/projects", full)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("complete form: %d %s", w.Code, w.Body.String())
	}
	if page := h.get(w.Header().Get("Location")); !strings.Contains(page.Body.String(), "git@x:game") {
		t.Fatalf("project page: %s", page.Body.String())
	}
}
