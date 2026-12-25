package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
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
	cookie *http.Cookie            // the sign-in cookie, nil when signed out
	jar    map[string]*http.Cookie // the browser's other cookies
	mu     sync.Mutex              // guards cookie and jar: tests may browse in parallel
	stub   *stubRoles
	http   *httptest.Server // started by url()
}

var testStart = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{t: t, dir: t.TempDir(), clk: clock.NewFake(testStart)}
	srv, st, stub := newTestServerAt(t, h.dir, h.clk)
	h.srv, h.st = srv, st
	h.stub = stub
	stub.grant("42")
	h.signIn()
	return h
}

// signIn signs the browser in through the login flow.
func (h *harness) signIn() {
	h.t.Helper()
	w := oidcLogin(h.t, h.srv, h.stub, "42")
	h.absorb(w)
	if h.cookie == nil {
		h.t.Fatalf("no session cookie after login: %d %s", w.Code, w.Body.String())
	}
}

// absorb keeps the cookies a response sets, as a browser does: a cookie with
// a negative Max-Age or an empty value is deleted.
func (h *harness) absorb(w *httptest.ResponseRecorder) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, c := range w.Result().Cookies() {
		gone := c.MaxAge < 0 || c.Value == ""
		switch {
		case c.Name == sessionCookieName && gone:
			h.cookie = nil
		case c.Name == sessionCookieName:
			h.cookie = c
		case gone:
			delete(h.jar, c.Name)
		default:
			if h.jar == nil {
				h.jar = map[string]*http.Cookie{}
			}
			h.jar[c.Name] = c
		}
	}
}

// closeBrowser ends the browser session: cookies without Max-Age or Expires
// go, and so does the hub's sign-in. Persistent cookies stay.
func (h *harness) closeBrowser() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.cookie = nil
	for name, c := range h.jar {
		if c.MaxAge <= 0 && c.Expires.IsZero() {
			delete(h.jar, name)
		}
	}
}

// send runs a request with the browser's cookies and keeps what comes back.
func (h *harness) roundTrip(req *http.Request) *httptest.ResponseRecorder {
	h.mu.Lock()
	if h.cookie != nil {
		req.AddCookie(h.cookie)
	}
	for _, c := range h.jar {
		req.AddCookie(c)
	}
	h.mu.Unlock()
	w := httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(w, req)
	h.absorb(w)
	return w
}

// choose picks a project through POST /choice ("all" for All projects) on
// the page with this key.
func (h *harness) choose(project, page string) *httptest.ResponseRecorder {
	h.t.Helper()
	return h.mustPost("/choice", url.Values{"project": {project}, "page": {page}})
}

// chosen reads the selected option of the header dropdown from a page: the
// project id as text, or "all".
func chosen(t *testing.T, body string) string {
	t.Helper()
	m := regexp.MustCompile(`<option value="([^"]*)" selected`).FindAllStringSubmatch(body, -1)
	if len(m) != 1 {
		t.Fatalf("want one selected option in the header, got %v", m)
	}
	return m[0][1]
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
	return h.roundTrip(httptest.NewRequest(http.MethodGet, path, nil))
}

func (h *harness) post(path string, form url.Values) *httptest.ResponseRecorder {
	h.t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return h.roundTrip(req)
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
