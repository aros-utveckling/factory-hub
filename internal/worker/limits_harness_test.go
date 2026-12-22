package worker_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

const (
	stubKey    = "factory-hub"
	stubSecret = "test-secret"
)

// newStubHomeauth answers POST /services/verify for any token with user 1,
// me@example.com and the role user, so tests can sign in to the hub.
func newStubHomeauth(t *testing.T) string {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /services/verify", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Service-Key") != stubKey || r.Header.Get("Authorization") != "Bearer "+stubSecret {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"user_id": 1, "email": "me@example.com", "roles": []string{"user"}})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL
}

// human is a browser signed in to the hub.
func (e *env) human() *http.Client {
	e.t.Helper()
	if e.browser != nil {
		return e.browser
	}
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	resp, err := c.Get(e.url() + "/?homeauth_token=any")
	if err != nil {
		e.t.Fatal(err)
	}
	resp.Body.Close()
	e.browser = c
	return c
}

// setLimits posts the limits form of this env's worker; an empty string
// clears a field. It returns the status and the page it got back.
func (e *env) setLimits(pace, capWeek, cap5h string) (int, string) {
	e.t.Helper()
	form := url.Values{"pace_ahead": {pace}, "cap_week": {capWeek}, "cap_5h": {cap5h}}
	resp, err := e.human().PostForm(fmt.Sprintf("%s/workers/%d/limits", e.url(), e.wid), form)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// mustSetLimits is setLimits that fails unless the hub accepted the values.
func (e *env) mustSetLimits(pace, capWeek, cap5h string) {
	e.t.Helper()
	if code, body := e.setLimits(pace, capWeek, cap5h); code != http.StatusOK || strings.Contains(body, "problem") {
		e.t.Fatalf("limits %q %q %q refused: %d\n%s", pace, capWeek, cap5h, code, body)
	}
}

// workerPage is the worker's page as the human sees it.
func (e *env) workerPage() string {
	e.t.Helper()
	resp, err := e.human().Get(fmt.Sprintf("%s/workers/%d", e.url(), e.wid))
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		e.t.Fatalf("worker page: %d", resp.StatusCode)
	}
	return string(b)
}
