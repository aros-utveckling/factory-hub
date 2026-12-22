package web

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/aros-utveckling/factory-hub/internal/store"
)

// handleTestWorker chooses the project's test worker (RQ-13).
func (s *Server) handleTestWorker(w http.ResponseWriter, r *http.Request) {
	p, ok := s.projectFromPath(w, r)
	if !ok {
		return
	}
	id, _ := strconv.ParseInt(r.FormValue("worker"), 10, 64)
	if err := s.store.SetTestWorker(p.ID, id); err != nil {
		actionError(w, r, err)
		return
	}
	redirect(w, r, fmt.Sprintf("/projects/%d/tests", p.ID))
}

// handleStartTestRun is the human starting a test run (RQ-12).
func (s *Server) handleStartTestRun(w http.ResponseWriter, r *http.Request) {
	p, ok := s.projectFromPath(w, r)
	if !ok {
		return
	}
	if _, err := s.store.StartTestRun(p.ID, store.UserActor(sessionFromContext(r.Context()).UserID)); err != nil {
		actionError(w, r, err)
		return
	}
	s.waiters.wakeAll()
	redirect(w, r, fmt.Sprintf("/projects/%d/tests", p.ID))
}

// handleAllowFixes allows more fix tasks for a held test (RQ-31, RQ-34).
func (s *Server) handleAllowFixes(w http.ResponseWriter, r *http.Request) {
	p, ok := s.projectFromPath(w, r)
	if !ok {
		return
	}
	n, err := strconv.ParseInt(r.PathValue("number"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := s.store.AllowFixes(p.ID, n, store.UserActor(sessionFromContext(r.Context()).UserID)); err != nil {
		actionError(w, r, err)
		return
	}
	redirect(w, r, returnTo(r, fmt.Sprintf("/projects/%d/tests", p.ID)))
}

type testRunView struct {
	store.TestRun
	Results []store.RunResult
}

type testPageData struct {
	baseData
	Project    store.Project
	Workers    []store.Worker
	TestWorker int64
	TestTime   string
	Latest     *testRunView
	Earlier    []store.TestRun
	Open       []store.Task // test and triage tasks not done or cancelled
	Queue      []store.FixSummary
	Held       []store.HeldTest
	Why        string // why a run can't start now, or ""
}

// handleTestPage shows the project's latest test run, earlier runs and
// the bugfix queue (RQ-37).
func (s *Server) handleTestPage(w http.ResponseWriter, r *http.Request) {
	p, ok := s.projectFromPath(w, r)
	if !ok {
		return
	}
	s.follow(w, r, p.ID)
	data := testPageData{baseData: s.baseData(r), Project: p}
	var err error
	if data.TestWorker, err = s.store.TestWorker(p.ID); err != nil {
		serverError(w, err)
		return
	}
	if data.TestTime, err = s.store.TestTime(); err != nil {
		serverError(w, err)
		return
	}
	all, err := s.store.Workers()
	if err != nil {
		serverError(w, err)
		return
	}
	for _, wk := range all {
		for _, id := range wk.ProjectIDs {
			if id == p.ID {
				data.Workers = append(data.Workers, wk)
			}
		}
	}
	runs, err := s.store.TestRuns(p.ID)
	if err != nil {
		serverError(w, err)
		return
	}
	if len(runs) > 0 {
		v := &testRunView{TestRun: runs[0]}
		if v.Results, err = s.store.RunResults(runs[0].RunID); err != nil {
			serverError(w, err)
			return
		}
		data.Latest, data.Earlier = v, runs[1:]
	}
	tasks, err := s.store.Tasks(p.ID)
	if err != nil {
		serverError(w, err)
		return
	}
	for _, t := range tasks {
		if (t.Kind == store.KindTest || t.Kind == store.KindTriage) && t.State != store.TaskDone && t.State != store.TaskCancelled {
			data.Open = append(data.Open, t)
		}
	}
	if data.Queue, err = s.store.BugfixQueue(p.ID); err != nil {
		serverError(w, err)
		return
	}
	if data.Held, err = s.store.HeldTests(p.ID); err != nil {
		serverError(w, err)
		return
	}
	switch {
	case p.TestCommand == "":
		data.Why = "Set a test command on the project page first."
	case data.TestWorker == 0:
		data.Why = "Choose a test worker first."
	}
	for _, t := range data.Open {
		if t.Kind == store.KindTest {
			data.Why = "A test run is open."
		}
	}
	data.Active = "projects"
	render(w, s.testsTmpl, "layout", data)
}
