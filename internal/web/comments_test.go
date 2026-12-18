package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/aros-utveckling/factory-hub/internal/store"
)

// A45: comments are taken on waiting, ready, running and failed build
// tasks only, and a task without one is not held up.
func TestA45_CommentsOnOpenTasksOnly(t *testing.T) {
	s := newPlanSetup(t, 0)
	e, tasks := s.activeEpic("Snake")
	var alone store.Task // D1, ready: left without a comment
	for _, t := range tasks {
		if t.State == store.TaskReady {
			alone = t
		}
	}
	var others []store.Task
	for i := 0; i < 7; i++ {
		others = append(others, s.addBuildTask(e, "Extra"))
	}
	states := []string{store.TaskWaiting, store.TaskReady, store.TaskRunning, store.TaskFailed, store.TaskDone, store.TaskSkipped, store.TaskCancelled}
	for i, st := range states {
		s.setState(others[i].ID, st)
		w := s.post("/tasks/"+itoa(others[i].ID)+"/comments", url.Values{"body": {"Use plain scripts."}})
		open := i < 4
		if open && w.Code != http.StatusSeeOther {
			t.Errorf("%s: comment refused: %d %s", st, w.Code, w.Body.String())
		}
		if !open && w.Code != http.StatusConflict {
			t.Errorf("%s: comment accepted (%d), want refused", st, w.Code)
		}
		cs, _ := s.st.Comments(others[i].ID)
		if (len(cs) == 1) != open {
			t.Errorf("%s: %d comments stored", st, len(cs))
		}
		if got := s.task(others[i].ID).State; got != st {
			t.Errorf("a comment moved the task from %s to %s", st, got)
		}
	}
	body := s.get("/tasks/" + itoa(others[0].ID)).Body.String()
	if !strings.Contains(body, "Use plain scripts.") || !strings.Contains(body, `action="/tasks/`+itoa(others[0].ID)+`/comments"`) {
		t.Error("the waiting task's page lacks the comment or the comment box")
	}
	if strings.Contains(s.get("/tasks/"+itoa(others[4].ID)).Body.String(), "/comments\"") {
		t.Error("a done task shows a comment box")
	}
	if got := s.task(alone.ID).State; got != store.TaskReady {
		t.Errorf("the task without a comment is %s, want ready", got)
	}
}
