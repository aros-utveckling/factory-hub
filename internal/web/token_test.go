package web

import (
	"net/http"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/fakeworker"
)

// TestA7_WaitingClaimRefusedAfterTokenChange: a claim that is already
// waiting when its token is replaced or revoked ends with 401 and never
// returns a task (TQ-7).
func TestA7_WaitingClaimRefusedAfterTokenChange(t *testing.T) {
	for _, action := range []string{"token", "revoke"} {
		t.Run(action, func(t *testing.T) {
			h := newHarness(t)
			pid := h.project("p")
			wid, wk := h.worker("W", pid)
			sid := h.openSession(pid, wid)
			type result struct {
				c   *fakeworker.Claim
				r   fakeworker.Response
				at  time.Time
				err error
			}
			got := make(chan result, 1)
			go func() {
				c, r, err := wk.Claim(20)
				got <- result{c, r, time.Now(), err}
			}()
			time.Sleep(300 * time.Millisecond)
			changed := time.Now()
			h.mustPost("/workers/"+itoa(wid)+"/"+action, nil)
			h.send(sid, "work for nobody") // would give the waiting claim a task
			select {
			case res := <-got:
				if res.err != nil || res.c != nil || res.r.Status != http.StatusUnauthorized || res.r.Err().Error != "bad_token" {
					t.Fatalf("waiting claim after %s: %v %v", action, res.r, res.err)
				}
				if d := res.at.Sub(changed); d > 2*time.Second {
					t.Fatalf("took %s to end", d)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("waiting claim did not end")
			}
			if task, _ := h.st.OpenWriteTask(sid); task == nil || task.State != "ready" {
				t.Fatalf("task was claimed: %+v", task)
			}
		})
	}
}
