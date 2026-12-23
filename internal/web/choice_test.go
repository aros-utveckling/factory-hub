package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

func headerOf(t *testing.T, body string) string {
	t.Helper()
	a, b := strings.Index(body, "<header"), strings.Index(body, "</header>")
	if a < 0 || b < a {
		t.Fatalf("no header in page: %.200s", body)
	}
	return body[a:b]
}

var navLinkRE = regexp.MustCompile(`<a href="([^"]+)"(?: aria-current="page")?>[^<]+</a>`)

// menuLinks returns the paths in the main nav of a page.
func menuLinks(t *testing.T, body string) []string {
	t.Helper()
	a := strings.Index(body, `<nav class="topnav"`)
	b := strings.Index(body, "</nav>")
	if a < 0 || b < a {
		t.Fatal("no nav in page")
	}
	var out []string
	for _, m := range navLinkRE.FindAllStringSubmatch(body[a:b], -1) {
		out = append(out, m[1])
	}
	return out
}

func choiceCookie(w *httptest.ResponseRecorder) *http.Cookie {
	for _, c := range w.Result().Cookies() {
		if c.Name == choiceCookieName {
			return c
		}
	}
	return nil
}

func TestChoice(t *testing.T) {
	t.Run("T81: the dropdown replaces the name", func(t *testing.T) {
		h := newHarness(t)
		h.project("alpha")
		h.project("beta")
		body := h.get("/").Body.String()
		head := headerOf(t, body)
		if strings.Contains(head, "factory-hub") {
			t.Fatalf("header still says factory-hub: %s", head)
		}
		for _, want := range []string{"<select", ">All projects</option>", ">alpha</option>", ">beta</option>", `autocomplete="off"`, "<noscript>", `href="/projects/new"`, `aria-label="New project"`} {
			if !strings.Contains(head, want) {
				t.Errorf("header lacks %q", want)
			}
		}
		if !strings.Contains(body, "<title>factory-hub</title>") || !strings.Contains(body[strings.Index(body, "<footer"):], "factory-hub") {
			t.Error("title or footer lost the name")
		}
		if l := h.srv.loginTmpl; l == nil || !strings.Contains(httptest.NewRecorder().Body.String()+get(t, h, "/login"), "factory-hub") {
			t.Error("sign-in page lost the name")
		}
		// The + button is there with no project too.
		h2 := newHarness(t)
		if !strings.Contains(headerOf(t, h2.get("/").Body.String()), `href="/projects/new"`) {
			t.Error("no + button without projects")
		}
	})

	t.Run("T88: the new project becomes the chosen one", func(t *testing.T) {
		for _, before := range []string{"other", "all"} {
			h := newHarness(t)
			other := h.project("other")
			h.choose(map[string]string{"other": itoa(other), "all": "all"}[before], "home")
			w := h.mustPost("/projects", url.Values{"name": {"Game"}, "repo_url": {"git@x:game"}, "base_branch": {"main"}, "test_approach": {"unit tests"}})
			ps, _ := h.st.Projects()
			var id int64
			for _, p := range ps {
				if p.Name == "Game" {
					id = p.ID
				}
			}
			if c := choiceCookie(w); c == nil || c.Value != itoa(id) {
				t.Fatalf("after %s: cookie %+v", before, c)
			}
			if got := chosen(t, h.get("/").Body.String()); got != itoa(id) {
				t.Fatalf("after %s: chosen %q, want %d", before, got, id)
			}
		}
	})

	t.Run("T98: the choice is remembered", func(t *testing.T) {
		h := newHarness(t)
		h.project("alpha")
		b := h.project("beta")
		if got := chosen(t, h.get("/").Body.String()); got != "all" {
			t.Fatalf("first time: %q", got)
		}
		w := h.choose(itoa(b), "home")
		c := choiceCookie(w)
		if c == nil || c.MaxAge != 400*24*3600 || c.Path != "/" || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Secure == h.srv.cfg.InsecureCookies {
			t.Fatalf("choice cookie: %+v", c)
		}
		links := menuLinks(t, h.get("/").Body.String())
		if len(links) == 0 {
			t.Fatal("no menu links")
		}
		for _, l := range links {
			page := h.get(l)
			if page.Code != http.StatusOK {
				t.Fatalf("GET %s = %d", l, page.Code)
			}
			if got := chosen(t, page.Body.String()); got != itoa(b) {
				t.Fatalf("on %s chosen %q, want %d", l, got, b)
			}
		}
		h.closeBrowser()
		if w := h.get("/"); w.Code != http.StatusSeeOther {
			t.Fatalf("closed browser is still signed in: %d", w.Code)
		}
		h.signIn()
		if got := chosen(t, h.get("/").Body.String()); got != itoa(b) {
			t.Fatalf("after closing the browser: %q", got)
		}
	})

	t.Run("T99: an item from another project", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		q := s.project("second")
		e := s.approvedEpic("Goal")
		s.choose(itoa(q), "home")
		page := s.get("/epics/" + itoa(e.ID))
		if got := chosen(t, page.Body.String()); got != itoa(s.pid) {
			t.Fatalf("single project chosen: dropdown %q, want %d", got, s.pid)
		}
		if got := chosen(t, s.get("/").Body.String()); got != itoa(s.pid) {
			t.Fatalf("choice not kept: %q", got)
		}
		s.choose("all", "home")
		page = s.get("/epics/" + itoa(e.ID))
		if got := chosen(t, page.Body.String()); got != "all" {
			t.Fatalf("All projects chosen: dropdown %q", got)
		}
	})
}

func get(t *testing.T, h *harness, path string) string {
	t.Helper()
	w := httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	return w.Body.String()
}

func TestChoiceEdges(t *testing.T) {
	t.Run("a remembered project that does not exist gives All projects", func(t *testing.T) {
		h := newHarness(t)
		h.project("alpha")
		h.jar = map[string]*http.Cookie{choiceCookieName: {Name: choiceCookieName, Value: "999", MaxAge: 100}}
		if got := chosen(t, h.get("/").Body.String()); got != "all" {
			t.Fatalf("unknown id: %q", got)
		}
		h.jar[choiceCookieName].Value = "x1"
		if got := chosen(t, h.get("/").Body.String()); got != "all" {
			t.Fatalf("malformed id: %q", got)
		}
	})

	t.Run("POST /choice is limited", func(t *testing.T) {
		h := newHarness(t)
		p := h.project("alpha")
		w := h.post("/choice", url.Values{"project": {itoa(p)}, "page": {"nonsense"}})
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" {
			t.Fatalf("unknown key: %d %q", w.Code, w.Header().Get("Location"))
		}
		w = h.post("/choice", url.Values{"project": {itoa(p)}, "page": {"//evil.example"}})
		if w.Header().Get("Location") != "/" {
			t.Fatalf("form path used: %q", w.Header().Get("Location"))
		}
		w = h.post("/choice", url.Values{"project": {"999"}, "page": {"home"}})
		if w.Code != http.StatusNotFound || choiceCookie(w) != nil {
			t.Fatalf("unknown project: %d", w.Code)
		}
		w = h.post("/choice", url.Values{"project": {"all"}, "page": {"workers"}})
		if w.Header().Get("Location") != "/workers" {
			t.Fatalf("workers: %q", w.Header().Get("Location"))
		}
		h.closeBrowser()
		w = h.post("/choice", url.Values{"project": {"all"}, "page": {"home"}})
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" || choiceCookie(w) != nil {
			t.Fatalf("not signed in: %d %q", w.Code, w.Header().Get("Location"))
		}
	})

	t.Run("the choice survives logout and a new sign-in", func(t *testing.T) {
		h := newHarness(t)
		p := h.project("alpha")
		h.choose(itoa(p), "home")
		w := h.post("/logout", nil)
		if c := choiceCookie(w); c != nil {
			t.Fatalf("logout touched the choice: %+v", c)
		}
		h.signIn()
		if got := chosen(t, h.get("/").Body.String()); got != itoa(p) {
			t.Fatalf("after sign-in: %q", got)
		}
	})

	t.Run("the live refresh of a session leaves the choice", func(t *testing.T) {
		s := newWriteSetup(t)
		q := s.project("second")
		live := "/sessions/" + itoa(s.sid) + "/live"
		stamp := stampRE.FindStringSubmatch(s.get("/sessions/" + itoa(s.sid)).Body.String())[1]
		s.choose(itoa(q), "home")
		for _, path := range []string{live + "?since=none", live + "?since=" + stamp} {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.Header.Set("HX-Request", "true")
			w := s.roundTrip(req)
			if w.Code != http.StatusOK && w.Code != http.StatusNoContent {
				t.Fatalf("%s = %d", path, w.Code)
			}
			if c := choiceCookie(w); c != nil {
				t.Fatalf("%s set the choice cookie: %+v", path, c)
			}
			if got := chosen(t, s.get("/").Body.String()); got != itoa(q) {
				t.Fatalf("choice changed to %q", got)
			}
		}
	})
}
