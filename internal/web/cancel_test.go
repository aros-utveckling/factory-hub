package web

import (
	"testing"

	"github.com/aros-utveckling/factory-hub/internal/store"
)

func TestRQ21_CancelRunningWriteTaskCreatesTheNext(t *testing.T) {
	s := newWriteSetup(t)
	c := s.mustClaim(s.wk)
	s.send(s.sid, "Not yet received.")
	s.mustPost("/tasks/"+itoa(c.TaskID)+"/cancel", nil)
	next, _ := s.st.OpenWriteTask(s.sid)
	if next == nil || next.ID == c.TaskID || next.State != store.TaskReady {
		t.Fatalf("no new task after cancelling a running one: %+v", next)
	}
	c2 := s.mustClaim(s.wk)
	if last := c2.Write.Messages[len(c2.Write.Messages)-1]; last.Text != "Not yet received." {
		t.Fatalf("new task's last message %q", last.Text)
	}
}

func TestRQ21_CancelRunningWriteTaskWithNothingNewCreatesNone(t *testing.T) {
	s := newWriteSetup(t)
	c := s.mustClaim(s.wk)
	s.mustPost("/tasks/"+itoa(c.TaskID)+"/cancel", nil)
	if next, _ := s.st.OpenWriteTask(s.sid); next != nil {
		t.Fatalf("new task although every message was received: %+v", next)
	}
}

func TestRQ21_CancelReadyWriteTaskCreatesNone(t *testing.T) {
	s := newWriteSetup(t)
	task, _ := s.st.OpenWriteTask(s.sid)
	s.send(s.sid, "Another one.")
	s.mustPost("/tasks/"+itoa(task.ID)+"/cancel", nil)
	if next, _ := s.st.OpenWriteTask(s.sid); next != nil {
		t.Fatalf("cancelling a ready task created %+v", next)
	}
}
