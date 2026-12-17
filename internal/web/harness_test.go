package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/clock"
	"github.com/aros-utveckling/factory-hub/internal/store"
)

// harness is a server on a fake clock with a signed-in browser.
type harness struct {
	t      *testing.T
	dir    string
	srv    *Server
	st     *store.Store
	clk    *clock.Fake
	cookie *http.Cookie
	http   *httptest.Server // started by url()
}

var testStart = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{t: t, dir: t.TempDir(), clk: clock.NewFake(testStart)}
	srv, st, stub := newTestServerAt(t, h.dir, h.clk)
	h.srv, h.st = srv, st
	stub.grant("42")
	w := oidcLogin(t, srv, stub, "42")
	for _, c := range w.Result().Cookies() {
		if c.Name == sessionCookieName && c.Value != "" {
			h.cookie = c
		}
	}
	if h.cookie == nil {
		t.Fatalf("no session cookie after login: %d %s", w.Code, w.Body.String())
	}
	return h
}

// url starts a real HTTP server for the worker side and returns its URL.
func (h *harness) url() string {
	if h.http == nil {
		h.http = httptest.NewServer(h.srv.Handler())
		h.t.Cleanup(h.http.Close)
	}
	return h.http.URL
}

func (h *harness) get(path string) *httptest.ResponseRecorder {
	h.t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.AddCookie(h.cookie)
	w := httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(w, req)
	return w
}

func (h *harness) post(path string, form url.Values) *httptest.ResponseRecorder {
	h.t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(h.cookie)
	w := httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(w, req)
	return w
}

// mustPost posts and fails the test unless the answer is a redirect or OK.
func (h *harness) mustPost(path string, form url.Values) *httptest.ResponseRecorder {
	h.t.Helper()
	w := h.post(path, form)
	if w.Code != http.StatusSeeOther && w.Code != http.StatusOK && w.Code != http.StatusNoContent {
		h.t.Fatalf("POST %s = %d: %s", path, w.Code, w.Body.String())
	}
	return w
}

func (h *harness) project(name string) int64 {
	h.t.Helper()
	id, err := h.st.CreateProject(store.Project{Name: name, RepoURL: "git@example.com:" + name, BaseBranch: "main", TestApproach: "unit tests"})
	if err != nil {
		h.t.Fatal(err)
	}
	return id
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
