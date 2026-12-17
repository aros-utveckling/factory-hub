package web

import (
	"context"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/fakeworker"
)

// TestShutdownEndsWaitingClaims: on shutdown a waiting claim ends at once
// with 204, so the server stops within a second and without an error.
func TestShutdownEndsWaitingClaims(t *testing.T) {
	h := newHarness(t)
	pid := h.project("p")
	wid, wk := h.worker("W", pid)
	h.openSession(pid, wid) // no message: the claim has to wait
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 1)
	go func() { served <- h.srv.http.Serve(ln) }()
	w := fakeworker.New("http://"+ln.Addr().String(), wk.Token)

	got := make(chan fakeworker.Response, 1)
	go func() {
		_, r, err := w.Claim(20)
		if err != nil {
			t.Errorf("claim: %v", err)
		}
		got <- r
	}()
	time.Sleep(300 * time.Millisecond)

	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := h.srv.Shutdown(ctx); err != nil {
		t.Fatalf("shutdown: %v after %s", err, time.Since(start))
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("shutdown took %s", d)
	}
	select {
	case r := <-got:
		if r.Status != http.StatusNoContent {
			t.Fatalf("waiting claim ended with %v", r)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("waiting claim did not end")
	}
	if err := <-served; err != http.ErrServerClosed {
		t.Fatalf("serve returned %v", err)
	}
}
