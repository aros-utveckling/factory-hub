package web

import (
	"net/http"
	"strings"
	"testing"

	"github.com/aros-utveckling/factory-hub/internal/fakeworker"
	"github.com/aros-utveckling/factory-hub/internal/store"
)

func TestA57_GiveBack(t *testing.T) {
	s := newWriteSetup(t)
	c := s.mustClaim(s.wk)
	if r, _ := s.wk.GiveBack(c.RunID, fakeworker.GiveBack{}); r.Status != http.StatusBadRequest {
		t.Fatalf("give back without a reason: %v", r)
	}
	if r, _ := s.wk.GiveBack(c.RunID, fakeworker.GiveBack{Reason: "x", AvailableAt: "tomorrow"}); r.Status != http.StatusBadRequest {
		t.Fatalf("give back with a bad time: %v", r)
	}
	g := fakeworker.GiveBack{Reason: "Claude usage limit reached", AvailableAt: "2026-12-01T14:00:00Z"}
	r1, _ := s.wk.GiveBack(c.RunID, g)
	if r1.Status != http.StatusOK {
		t.Fatalf("give back: %v", r1)
	}
	// A repeat after a lost reply gets the same answer.
	if r2, _ := s.wk.GiveBack(c.RunID, g); r2.Status != http.StatusOK || string(r2.Body) != string(r1.Body) {
		t.Fatalf("repeat: %v, first %v", r2, r1)
	}
	task := s.task(c.TaskID)
	if task.State != store.TaskReady || task.FailedAttempts != 0 {
		t.Fatalf("task after give back: %+v", task)
	}
	if st, _ := s.st.WorkerStatus(s.wid); st.CurrentTaskID != 0 {
		t.Fatal("worker still holds a lease")
	}
	page := s.get("/sessions/" + itoa(s.sid)).Body.String()
	if !strings.Contains(page, "Claude usage limit reached") || !strings.Contains(page, "2026-12-01 15:00 CET") {
		t.Fatal("session does not show the reason and time")
	}
	if r, _ := s.wk.GiveBack(c.RunID, fakeworker.GiveBack{Reason: "other"}); r.Status != http.StatusConflict || r.Err().Error != "already_reported" {
		t.Fatalf("different give back on an ended run: %v", r)
	}
	if r, _ := s.wk.Renew(c.RunID); r.Status != http.StatusConflict {
		t.Fatalf("renew after give back: %v", r)
	}
}
