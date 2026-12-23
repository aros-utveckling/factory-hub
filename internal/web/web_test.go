package web

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/clock"
	"github.com/aros-utveckling/factory-hub/internal/images"
	"github.com/aros-utveckling/factory-hub/internal/roles"
	"github.com/aros-utveckling/factory-hub/internal/store"
	"github.com/aros-utveckling/house-style"
)

const (
	testServiceKey    = "factory-hub"
	testServiceSecret = "test-secret"
)

// newStubHomeauth implements just enough of homeauth for the web layer:
// the OIDC token + JWKS endpoints (codes seeded via stub.issueCode) and
// POST /services/verify (tokens seeded via stub.mintToken). Which user IDs
// hold roles.User is flipped with stub.grant.
func newStubHomeauth(t *testing.T) (string, *stubRoles) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	stub := &stubRoles{granted: map[string]bool{}, codes: map[string][3]string{}}
	var issuer string

	mux := http.NewServeMux()
	mux.HandleFunc("GET /oidc/jwks", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{
			"kty": "RSA", "kid": "k1",
			"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
		}}})
	})
	mux.HandleFunc("POST /oidc/token", func(w http.ResponseWriter, r *http.Request) {
		id, secret, _ := r.BasicAuth()
		if id != testServiceKey || secret != testServiceSecret {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"error":"invalid_client"}`)
			return
		}
		c, ok := stub.redeemCode(r.FormValue("code"))
		if !ok {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":"invalid_grant"}`)
			return
		}
		userRoles := []string{}
		if stub.has(c[0], roles.User) {
			userRoles = append(userRoles, roles.User)
		}
		seg := func(v any) string {
			b, _ := json.Marshal(v)
			return base64.RawURLEncoding.EncodeToString(b)
		}
		signing := seg(map[string]string{"alg": "RS256", "kid": "k1"}) + "." + seg(map[string]any{
			"iss": issuer, "sub": c[0], "aud": testServiceKey, "exp": time.Now().Add(time.Minute).Unix(),
			"nonce": c[2], "email": c[1], "roles": userRoles,
		})
		sum := sha256.Sum256([]byte(signing))
		sig, _ := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
		json.NewEncoder(w).Encode(map[string]string{"id_token": signing + "." + base64.RawURLEncoding.EncodeToString(sig)})
	})
	mux.HandleFunc("POST /services/verify", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Service-Key") != testServiceKey || r.Header.Get("Authorization") != "Bearer "+testServiceSecret {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"error":"bad service credentials"}`)
			return
		}
		var body struct{ Token string }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		userID, email, ok := stub.redeem(body.Token)
		if !ok {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"error":"invalid or expired token"}`)
			return
		}
		userRoles := []string{}
		if stub.has(userID, roles.User) {
			userRoles = append(userRoles, roles.User)
		}
		body2, _ := json.Marshal(map[string]any{"user_id": mustAtoi(userID), "email": email, "roles": userRoles})
		w.Write(body2)
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	issuer = srv.URL
	return srv.URL, stub
}

type stubRoles struct {
	mu      sync.Mutex
	next    int
	tokens  map[string][2]string // token -> [userID, email]
	codes   map[string][3]string // code -> [userID, email, nonce]
	granted map[string]bool
}

func (r *stubRoles) mintToken(userID, email string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.tokens == nil {
		r.tokens = map[string][2]string{}
	}
	r.next++
	tok := fmt.Sprintf("tok-%d", r.next)
	r.tokens[tok] = [2]string{userID, email}
	return tok
}

func (r *stubRoles) redeem(token string) (userID, email string, ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	pair, found := r.tokens[token]
	if !found {
		return "", "", false
	}
	delete(r.tokens, token)
	return pair[0], pair[1], true
}

func (r *stubRoles) issueCode(userID, email, nonce string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.next++
	code := fmt.Sprintf("code-%d", r.next)
	r.codes[code] = [3]string{userID, email, nonce}
	return code
}

func (r *stubRoles) redeemCode(code string) ([3]string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.codes[code]
	delete(r.codes, code)
	return c, ok
}

func (r *stubRoles) grant(userID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.granted[userID] = true
}

func (r *stubRoles) has(userID, role string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return role == roles.User && r.granted[userID]
}

func mustAtoi(s string) int64 {
	var n int64
	fmt.Sscanf(s, "%d", &n)
	return n
}

// newTestServer wires a Server to a temp store and the stub homeauth above.
func newTestServer(t *testing.T) (*Server, *store.Store, *stubRoles) {
	t.Helper()
	return newTestServerAt(t, t.TempDir(), nil)
}

// newTestServerAt is newTestServer with a chosen data dir and clock.
func newTestServerAt(t *testing.T, dir string, clk clock.Clock) (*Server, *store.Store, *stubRoles) {
	t.Helper()
	st, err := store.Open(dir, clk)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })

	authURL, stub := newStubHomeauth(t)

	imgDir := t.TempDir()
	os.WriteFile(filepath.Join(imgDir, images.MarkerName), []byte("test\n"), 0o644)
	srv := New(Config{
		Addr:            ":0",
		AuthURL:         authURL,
		ServiceKey:      testServiceKey,
		ServiceSecret:   testServiceSecret,
		RedirectURI:     "https://app.test/oidc/callback",
		InsecureCookies: true,
		Images:          images.New(imgDir),
	}, st)
	return srv, st, stub
}

// oidcLogin drives /login/oidc, plays homeauth's part by issuing a code for
// userID, and returns the response to the callback.
func oidcLogin(t *testing.T, srv *Server, stub *stubRoles, userID string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/login/oidc", nil))
	if w.Code != http.StatusFound {
		t.Fatalf("GET /login/oidc = %d", w.Code)
	}
	loc, err := url.Parse(w.Header().Get("Location"))
	if err != nil || loc.Path != "/oidc/authorize" {
		t.Fatalf("authorize redirect %q", w.Header().Get("Location"))
	}
	q := loc.Query()
	if q.Get("client_id") != testServiceKey || q.Get("redirect_uri") != "https://app.test/oidc/callback" {
		t.Fatalf("authorize query %v", q)
	}
	code := stub.issueCode(userID, "alice@example.com", q.Get("nonce"))
	req := httptest.NewRequest(http.MethodGet, "/oidc/callback?"+url.Values{"code": {code}, "state": {q.Get("state")}}.Encode(), nil)
	for _, c := range w.Result().Cookies() {
		req.AddCookie(c)
	}
	w = httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	return w
}

func TestLoginFlow(t *testing.T) {
	srv, st, stub := newTestServer(t)

	// Unauthenticated root redirects to the login page.
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
		t.Fatalf("GET / = %d -> %q, want 303 -> /login", w.Code, w.Header().Get("Location"))
	}

	w = oidcLogin(t, srv, stub, "42")
	if !strings.Contains(w.Body.String(), "Account not permitted") {
		t.Fatalf("no-role login body: %q", w.Body.String())
	}
	if _, ok, _ := st.FindUser(42); ok {
		t.Fatalf("user row created before role was granted")
	}

	stub.grant("42")
	w = oidcLogin(t, srv, stub, "42")
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" {
		t.Fatalf("granted login = %d -> %q, body %q", w.Code, w.Header().Get("Location"), w.Body.String())
	}
	if u, ok, err := st.FindUser(42); err != nil || !ok || u.Email != "alice@example.com" {
		t.Fatalf("user row after granted login: %+v ok=%v err=%v", u, ok, err)
	}
	var sessionCookie *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == sessionCookieName && c.Value != "" {
			sessionCookie = c
		}
	}
	if sessionCookie == nil || !sessionCookie.HttpOnly || sessionCookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("session cookie after login: %+v", w.Result().Cookies())
	}
	cookies := []*http.Cookie{sessionCookie}
	// The session cookie unlocks the landing page.
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(cookies[0])
	w = httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "alice@example.com") {
		t.Fatalf("GET / with session = %d, body %q", w.Code, w.Body.String())
	}

	// Logout kills the session; the root redirects again.
	req = httptest.NewRequest(http.MethodPost, "/logout", nil)
	req.AddCookie(cookies[0])
	w = httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
		t.Fatalf("POST /logout = %d -> %q", w.Code, w.Header().Get("Location"))
	}
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(cookies[0])
	w = httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("GET / after logout = %d, want 303", w.Code)
	}
}

func TestOIDCCallbackRejectsStaleState(t *testing.T) {
	srv, _, stub := newTestServer(t)
	stub.grant("42")

	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/oidc/callback?code=x&state=y", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "cancelled or expired") {
		t.Fatalf("callback without flow cookie = %d, body %q", w.Code, w.Body.String())
	}
}

func TestDashboardLaunch(t *testing.T) {
	srv, st, stub := newTestServer(t)
	stub.grant("42")
	token := stub.mintToken("42", "alice@example.com")

	req := httptest.NewRequest(http.MethodGet, "/?homeauth_token="+token, nil)
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" {
		t.Fatalf("dashboard launch = %d -> %q, want 303 -> /", w.Code, w.Header().Get("Location"))
	}
	if _, ok, _ := st.FindUser(42); !ok {
		t.Fatal("user row not created by dashboard launch")
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != sessionCookieName || cookies[0].Value == "" {
		t.Fatalf("cookies after dashboard launch: %+v", cookies)
	}

	// The token is single-use: replaying it must fail.
	req = httptest.NewRequest(http.MethodGet, "/?homeauth_token="+token, nil)
	w = httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "expired or invalid") {
		t.Fatalf("replayed dashboard token = %d, body %q", w.Code, w.Body.String())
	}
}

func TestHealthzAndStatic(t *testing.T) {
	srv, _, _ := newTestServer(t)

	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.HasPrefix(w.Body.String(), "ok ") {
		t.Fatalf("GET /healthz = %d %q", w.Code, w.Body.String())
	}

	for _, path := range []string{"/static/app.css", housestyle.Href("components.css"), housestyle.Href("htmx.min.js")} {
		req = httptest.NewRequest(http.MethodGet, path, nil)
		w = httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, req)
		if w.Code != http.StatusOK || w.Body.Len() == 0 {
			t.Fatalf("GET %s = %d, %d bytes", path, w.Code, w.Body.Len())
		}
	}
}

func TestLoginPageRenders(t *testing.T) {
	srv, _, _ := newTestServer(t)

	req := httptest.NewRequest(http.MethodGet, "/login", nil)
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Sign in") {
		t.Fatalf("GET /login = %d, body %q", w.Code, w.Body.String())
	}
}
