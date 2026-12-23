package web

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/aros-utveckling/factory-hub/internal/store"
)

type taskData struct {
	baseData
	Task     store.Task
	Project  store.Project
	Runs     []store.Run
	Events   []store.TaskEvent
	Names    map[string]string
	Problems []string
	Epic     *store.Epic
	Detail   store.TaskDetail
	Plan     []int64 // a plan task's requirement numbers
	Comments []store.Comment
	Changes  []store.TaskChange
	// CanComment is set for a build or fix task that takes comments (TQ-47).
	CanComment bool
	// Tests are the tests a triage or fix task covers (RQ-31, TQ-59);
	// ChangedTests the tests a fix changed (WK-56); Results a test run's
	// results by run (RQ-14).
	Tests        []int64
	ChangedTests []store.FixTestChange
	Results      map[int64][]store.RunResult
	// NeedsPlanning is what a fix said it needs protected files for
	// (RL-32); Release is a release task's release (RL-25).
	NeedsPlanning string
	Release       *store.Release
}

// handleTask shows a task with its runs and history (TQ-1, TQ-23).
func (s *Server) handleTask(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "task")
	if !ok {
		return
	}
	s.renderTask(w, r, id, nil)
}

func (s *Server) renderTask(w http.ResponseWriter, r *http.Request, id int64, problems []string) {
	t, err := s.store.Task(id)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	s.follow(w, r, t.ProjectID)
	data := taskData{baseData: s.baseData(r), Task: t, Problems: problems}
	if data.Project, err = s.store.Project(t.ProjectID); err == nil {
		if data.Runs, err = s.store.Runs(id); err == nil {
			if data.Events, err = s.store.TaskEvents(id); err == nil {
				if data.Names, err = s.store.ActorNames(); err == nil {
					data.Detail, err = s.store.TaskDetail(id)
				}
			}
		}
	}
	if err == nil && t.EpicID != 0 {
		var e store.Epic
		if e, err = s.store.Epic(t.EpicID); err == nil {
			data.Epic = &e
		}
	}
	if err == nil && (t.Kind == store.KindTriage || t.Kind == store.KindFix) {
		data.Tests, err = s.store.TaskTests(id)
	}
	if err == nil && t.Kind == store.KindFix {
		if data.ChangedTests, err = s.store.FixTestChanges(id); err == nil {
			data.NeedsPlanning, err = s.store.FixNeedsPlanning(id)
		}
	}
	if err == nil && t.Kind == store.KindRelease {
		data.Release, err = s.store.ReleaseOf(id)
	}
	if err == nil && t.Kind == store.KindTest {
		data.Results = map[int64][]store.RunResult{}
		for _, run := range data.Runs {
			if run.Outcome == store.OutcomeSuccess {
				if data.Results[run.ID], err = s.store.RunResults(run.ID); err != nil {
					break
				}
			}
		}
	}
	if err == nil && (t.Kind == store.KindBuild || t.Kind == store.KindFix) {
		if data.Comments, err = s.store.Comments(id); err == nil {
			data.Changes, err = s.store.TaskChanges(id)
		}
		switch t.State {
		case store.TaskWaiting, store.TaskReady, store.TaskRunning, store.TaskFailed:
			data.CanComment = true
		}
	}
	if err == nil && t.Kind == store.KindPlan {
		data.Plan, err = s.store.PlanRequirements(id)
	}
	if err != nil {
		serverError(w, err)
		return
	}
	data.Active = "tasks"
	if problems != nil {
		w.WriteHeader(http.StatusConflict)
	}
	render(w, s.taskTmpl, "layout", data)
}

func (s *Server) taskAction(do func(st *store.Store, id int64, who string) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r, "task")
		if !ok {
			return
		}
		who := store.UserActor(sessionFromContext(r.Context()).UserID)
		err := do(s.store, id, who)
		var cerr *store.ConflictError
		if errors.As(err, &cerr) {
			s.renderTask(w, r, id, []string{cerr.Reason})
			return
		}
		if err != nil {
			actionError(w, r, err)
			return
		}
		s.waiters.wakeAll() // a cancelled plan task may start the next one
		if t, err := s.store.Task(id); err == nil && t.SessionID != 0 {
			if ss, err := s.store.Session(t.SessionID); err == nil {
				s.waiters.wake(ss.WorkerID)
			}
		}
		redirect(w, r, returnTo(r, fmt.Sprintf("/tasks/%d", id)))
	}
}

// handleComment adds the human's comment to a build or fix task (TQ-47).
func (s *Server) handleComment(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "task")
	if !ok {
		return
	}
	who := store.UserActor(sessionFromContext(r.Context()).UserID)
	_, err := s.store.AddComment(id, r.FormValue("body"), who)
	var cerr *store.ConflictError
	var verr *store.ValidationError
	switch {
	case errors.As(err, &cerr):
		s.renderTask(w, r, id, []string{cerr.Reason})
		return
	case errors.As(err, &verr):
		s.renderTask(w, r, id, verr.Problems)
		return
	case err != nil:
		actionError(w, r, err)
		return
	}
	redirect(w, r, fmt.Sprintf("/tasks/%d#comments", id))
}
