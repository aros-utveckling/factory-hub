package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/aros-utveckling/factory-hub/internal/fakeworker"
)

var tokenRE = regexp.MustCompile(`fh_[A-Za-z0-9_-]{20,}`)

// worker creates a worker through the UI and returns its ID and a fake
// worker holding its token.
func (h *harness) worker(name string, projects ...int64) (int64, *fakeworker.Worker) {
	h.t.Helper()
	id, token, err := h.st.CreateWorker(name)
	if err != nil {
		h.t.Fatal(err)
	}
	if err := h.st.SetWorkerAccess(id, nil, projects); err != nil {
		h.t.Fatal(err)
	}
	return id, fakeworker.New(h.url(), token)
}

func TestA6_TokenShownOnceReplacedAndRevoked(t *testing.T) {
	h := newHarness(t)
	w := h.mustPost("/workers", url.Values{"name": {"w1"}})
	token := tokenRE.FindString(w.Body.String())
	if token == "" {
		t.Fatalf("token not shown on create: %s", w.Body.String())
	}
	ws, _ := h.st.Workers()
	id := ws[0].ID
	page := h.get("/workers/" + itoa(id)).Body.String()
	if strings.Contains(page, token) || tokenRE.MatchString(page) {
		t.Fatal("token shown again on reopening the page")
	}
	var hash string
	h.st.DB().QueryRow(`SELECT token_hash FROM workers WHERE id = ?`, id).Scan(&hash)
	if hash == token || len(hash) != 64 {
		t.Fatalf("token not stored as a hash: %q", hash)
	}

	old := fakeworker.New(h.url(), token)
	if r, _ := old.Me(); r.Status != http.StatusOK {
		t.Fatalf("new token refused: %v", r)
	}
	newToken := tokenRE.FindString(h.mustPost("/workers/"+itoa(id)+"/token", nil).Body.String())
	if r, _ := old.Me(); r.Status != http.StatusUnauthorized {
		t.Fatalf("old token works after replace: %v", r)
	}
	fresh := fakeworker.New(h.url(), newToken)
	if r, _ := fresh.Me(); r.Status != http.StatusOK {
		t.Fatalf("replaced token refused: %v", r)
	}
	h.mustPost("/workers/"+itoa(id)+"/revoke", nil)
	if r, _ := fresh.Me(); r.Status != http.StatusUnauthorized {
		t.Fatalf("token works after revoke: %v", r)
	}
}

func TestA7_ClaimWithoutValidTokenRefused(t *testing.T) {
	h := newHarness(t)
	for _, token := range []string{"", "fh_unknown"} {
		_, r, err := fakeworker.New(h.url(), token).Claim(0)
		if err != nil || r.Status != http.StatusUnauthorized || r.Err().Error != "bad_token" {
			t.Fatalf("token %q: %v %v", token, r, err)
		}
	}
}

func TestA8_TokenAndBrowserAreSeparate(t *testing.T) {
	h := newHarness(t)
	_, wk := h.worker("w1")
	for _, path := range []string{"/", "/projects", "/workers"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+wk.Token)
		w := httptest.NewRecorder()
		h.srv.Handler().ServeHTTP(w, req)
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
			t.Fatalf("worker token opened %s: %d", path, w.Code)
		}
	}
	for _, path := range []string{"/api/worker/me", "/api/worker/claim", "/api/worker/runs/1/renew", "/api/worker/runs/1/report"} {
		method := http.MethodPost
		if strings.HasSuffix(path, "/me") {
			method = http.MethodGet
		}
		req := httptest.NewRequest(method, path, strings.NewReader(`{}`))
		req.AddCookie(h.cookie)
		w := httptest.NewRecorder()
		h.srv.Handler().ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("browser session called %s: %d", path, w.Code)
		}
	}
}

func TestA9_OnlyTheUIChangesWorkerAccess(t *testing.T) {
	h := newHarness(t)
	p1 := h.project("p1")
	p2 := h.project("p2")
	h.st.AddCapability("godot")
	h.st.AddCapability("gpu")
	id, wk := h.worker("w1")
	h.mustPost("/workers/"+itoa(id)+"/access", url.Values{"capability": {"godot"}, "project": {itoa(p1)}})

	// A worker has no API to change access, and its token does not open the UI form.
	for _, path := range []string{"/api/worker/me", "/api/worker/capabilities", "/api/worker/projects"} {
		if r, _ := wk.Do(http.MethodPost, path, map[string]any{"capabilities": []string{"gpu"}, "project_ids": []int64{p2}}); r.Status < 400 {
			t.Fatalf("worker POST %s accepted: %v", path, r)
		}
	}
	req := httptest.NewRequest(http.MethodPost, "/workers/"+itoa(id)+"/access", strings.NewReader("capability=gpu"))
	req.Header.Set("Authorization", "Bearer "+wk.Token)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
		t.Fatalf("worker token reached the UI form: %d", w.Code)
	}
	got, _ := h.st.Worker(id)
	if strings.Join(got.Capabilities, ",") != "godot" || len(got.ProjectIDs) != 1 || got.ProjectIDs[0] != p1 {
		t.Fatalf("access changed: %+v", got)
	}
}

func TestA38_CapabilitiesComeFromTheList(t *testing.T) {
	// TQ-38 for workers. Task capabilities come with later task kinds.
	h := newHarness(t)
	h.mustPost("/capabilities", url.Values{"name": {"blender"}})
	h.mustPost("/capabilities", url.Values{"name": {"godot"}})
	id, _ := h.worker("w1")
	if w := h.post("/workers/"+itoa(id)+"/access", url.Values{"capability": {"gpu"}}); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("capability off the list accepted: %d", w.Code)
	}
	h.mustPost("/capabilities", url.Values{"name": {"gpu"}})
	h.mustPost("/workers/"+itoa(id)+"/access", url.Values{"capability": {"gpu"}})
	if w := h.post("/capabilities/delete", url.Values{"name": {"gpu"}}); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("removed a capability in use: %d", w.Code)
	}
}
