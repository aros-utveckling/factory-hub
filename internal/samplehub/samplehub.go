// Package samplehub runs the real web handlers on fixed sample data with a
// stand-in sign-in, for tests and reviews only. A headless browser can open
// any page by its URL alone. It is never imported by the released hub.
package samplehub

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/clock"
	"github.com/aros-utveckling/factory-hub/internal/images"
	"github.com/aros-utveckling/factory-hub/internal/store"
	"github.com/aros-utveckling/factory-hub/internal/web"
)

// DefaultAddr is where the sample hub listens unless told otherwise.
const DefaultAddr = "127.0.0.1:8400"

const (
	serviceKey    = "sample-hub"
	serviceSecret = "sample-hub-secret"
	cookieName    = "factory_hub_session"
	// The hub keeps a session 12 hours; sign in again well before that.
	signInEvery = 10 * time.Hour
)

// CheckAddr refuses an address that is not on the loopback interface.
func CheckAddr(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("address %q: %v (use host:port, for example %s)", addr, err, DefaultAddr)
	}
	if host == "localhost" {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return nil
	}
	return fmt.Errorf("address %q is not a loopback address: the sample hub signs everyone in, so it only listens on 127.0.0.1, ::1 or localhost", addr)
}

// Hub is a running sample hub.
type Hub struct {
	// Addr is the address it listens on, with the real port.
	Addr string
	// Paths are the main pages, the reviewed epic first.
	Paths []string

	dir      string
	store    *store.Store
	srv      *web.Server
	imgs     *images.Folder
	ln       net.Listener
	httpSrv  *http.Server
	homeauth *httptest.Server

	mu       sync.Mutex // guards cookie, signedAt, closed
	tokMu    sync.Mutex // guards token; verify runs while mu is held
	cookie   *http.Cookie
	signedAt time.Time
	token    string
	closed   bool
}

// Start seeds the sample data and starts serving on addr.
func Start(addr string) (h *Hub, err error) {
	if err := CheckAddr(addr); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "sample-hub-")
	if err != nil {
		return nil, err
	}
	h = &Hub{dir: dir}
	defer func() {
		if err != nil {
			h.Close()
			h = nil
		}
	}()
	dataDir := filepath.Join(dir, "data")
	imgDir := filepath.Join(dir, "images")
	if err = os.MkdirAll(imgDir, 0o755); err != nil {
		return
	}
	if err = os.WriteFile(filepath.Join(imgDir, images.MarkerName), []byte("sample\n"), 0o644); err != nil {
		return
	}
	clk := clock.NewFake(time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC))
	if h.store, err = store.Open(dataDir, clk); err != nil {
		return
	}
	h.homeauth = httptest.NewServer(http.HandlerFunc(h.verify))
	h.imgs = images.New(imgDir)
	h.srv = web.New(web.Config{
		Addr:            addr,
		AuthURL:         h.homeauth.URL,
		ServiceKey:      serviceKey,
		ServiceSecret:   serviceSecret,
		RedirectURI:     "http://" + addr + "/oidc/callback",
		InsecureCookies: true,
		Images:          h.imgs,
	}, h.store)

	if h.ln, err = net.Listen("tcp", addr); err != nil {
		return
	}
	h.Addr = h.ln.Addr().String()
	h.httpSrv = &http.Server{Handler: h, ReadHeaderTimeout: 30 * time.Second}
	go h.httpSrv.Serve(h.ln)

	if h.Paths, err = seed(h, "http://"+h.Addr); err != nil {
		err = fmt.Errorf("sample data: %w", err)
	}
	return
}

// ReadyLine is the one line printed when the hub is ready.
func (h *Hub) ReadyLine() string {
	return "sample-hub ready on http://" + h.Addr + " pages: " + strings.Join(h.Paths, " ")
}

// Close stops the hub and removes its temporary folders.
func (h *Hub) Close() error {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil
	}
	h.closed = true
	h.mu.Unlock()
	var errs []error
	if h.httpSrv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		errs = append(errs, h.httpSrv.Shutdown(ctx))
		cancel()
	} else if h.ln != nil {
		h.ln.Close()
	}
	if h.homeauth != nil {
		h.homeauth.Close()
	}
	if h.store != nil {
		errs = append(errs, h.store.Close())
	}
	errs = append(errs, os.RemoveAll(h.dir))
	return errors.Join(errs...)
}

// ServeHTTP adds the sign-in cookie, then runs the real handler. The worker
// API takes its own token and passes through as it is.
func (h *Hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.URL.Path, "/api/worker") {
		if c := h.session(); c != nil {
			cookies := r.Cookies()
			r.Header.Del("Cookie")
			for _, o := range cookies {
				if o.Name != cookieName {
					r.AddCookie(o)
				}
			}
			r.AddCookie(c)
		}
	}
	h.srv.Handler().ServeHTTP(w, r)
}

// session returns the signed-in session cookie, signing in again when the
// last sign-in is old.
func (h *Hub) session() *http.Cookie {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.cookie != nil && time.Since(h.signedAt) < signInEvery {
		return h.cookie
	}
	var b [16]byte
	rand.Read(b[:])
	h.tokMu.Lock()
	h.token = hex.EncodeToString(b[:])
	h.tokMu.Unlock()
	rec := httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/?homeauth_token="+h.token, nil))
	h.tokMu.Lock()
	h.token = ""
	h.tokMu.Unlock()
	h.cookie = nil
	for _, c := range rec.Result().Cookies() {
		if c.Name == cookieName && c.Value != "" {
			h.cookie, h.signedAt = c, time.Now()
		}
	}
	return h.cookie
}

// verify is the stand-in homeauth: POST /services/verify for one made-up
// user with the user role, and for one single-use token that only this
// process makes.
func (h *Hub) verify(w http.ResponseWriter, r *http.Request) {
	deny := func() {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"error":"invalid or expired token"}`)
	}
	if r.Method != http.MethodPost || r.URL.Path != "/services/verify" ||
		r.Header.Get("X-Service-Key") != serviceKey || r.Header.Get("Authorization") != "Bearer "+serviceSecret {
		deny()
		return
	}
	var body struct{ Token string }
	json.NewDecoder(r.Body).Decode(&body)
	h.tokMu.Lock()
	ok := h.token != "" && body.Token == h.token
	h.token = ""
	h.tokMu.Unlock()
	if !ok {
		deny()
		return
	}
	json.NewEncoder(w).Encode(map[string]any{"user_id": 1, "email": "sample@example.com", "roles": []string{"user"}})
}
