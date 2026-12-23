package web

import (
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
	s.choose(w, r, p.ID)
	id, _ := strconv.ParseInt(r.FormValue("worker"), 10, 64)
	if err := s.store.SetTestWorker(p.ID, id); err != nil {
		actionError(w, r, err)
		return
	}
	redirect(w, r, "/tests")
}

// handleStartTestRun is the human starting a test run (RQ-12).
func (s *Server) handleStartTestRun(w http.ResponseWriter, r *http.Request) {
	p, ok := s.projectFromPath(w, r)
	if !ok {
		return
	}
	s.choose(w, r, p.ID)
	if _, err := s.store.StartTestRun(p.ID, store.UserActor(sessionFromContext(r.Context()).UserID)); err != nil {
		actionError(w, r, err)
		return
	}
	s.waiters.wakeAll()
	redirect(w, r, "/tests")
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
	s.follow(w, r, p.ID)
	if err := s.store.AllowFixes(p.ID, n, store.UserActor(sessionFromContext(r.Context()).UserID)); err != nil {
		actionError(w, r, err)
		return
	}
	redirect(w, r, returnTo(r, "/tests"))
}

type testRunView struct {
	store.TestRun
	Results []store.RunResult
}

// testSection is one project's part of the Tests page.
type testSection struct {
	Project    store.Project
	Workers    []store.Worker
	TestWorker int64
	Latest     *testRunView
	Earlier    []store.TestRun
	Open       []store.Task // test and triage tasks not done or cancelled
	Queue      []store.FixSummary
	Held       []store.HeldTest
	Why        string // why a run can't start now, or ""
	NoCommand  bool   // Why is that there is no test command
}

type testPageData struct {
	baseData
	One      *store.Project
	TestTime string
	Sections []testSection
	Choose   chooseNote
}

// handleTestPage shows the latest test run, earlier runs and the bugfix
// queue of the chosen project, or of every project (RQ-37).
func (s *Server) handleTestPage(w http.ResponseWriter, r *http.Request) {
	data := testPageData{baseData: s.baseData(r)}
	projects, one := s.scope(r)
	data.One = one
	var err error
	if data.TestTime, err = s.store.TestTime(); err != nil {
		serverError(w, err)
		return
	}
	all, err := s.store.Workers()
	if err != nil {
		serverError(w, err)
		return
	}
	for _, p := range projects {
		sec, err := s.testSection(p, all)
		if err != nil {
			serverError(w, err)
			return
		}
		data.Sections = append(data.Sections, sec)
	}
	data.Choose = chooseNote{For: "run tests now or choose a test worker", NoProjects: len(data.ChoiceProjects) == 0}
	data.Active = "tests"
	render(w, s.testsTmpl, "layout", data)
}

func (s *Server) testSection(p store.Project, all []store.Worker) (testSection, error) {
	sec := testSection{Project: p}
	var err error
	if sec.TestWorker, err = s.store.TestWorker(p.ID); err != nil {
		return sec, err
	}
	for _, wk := range all {
		for _, id := range wk.ProjectIDs {
			if id == p.ID {
				sec.Workers = append(sec.Workers, wk)
			}
		}
	}
	runs, err := s.store.TestRuns(p.ID)
	if err != nil {
		return sec, err
	}
	if len(runs) > 0 {
		v := &testRunView{TestRun: runs[0]}
		if v.Results, err = s.store.RunResults(runs[0].RunID); err != nil {
			return sec, err
		}
		sec.Latest, sec.Earlier = v, runs[1:]
	}
	tasks, err := s.store.Tasks(p.ID)
	if err != nil {
		return sec, err
	}
	for _, t := range tasks {
		if (t.Kind == store.KindTest || t.Kind == store.KindTriage) && t.State != store.TaskDone && t.State != store.TaskCancelled {
			sec.Open = append(sec.Open, t)
		}
	}
	if sec.Queue, err = s.store.BugfixQueue(p.ID); err != nil {
		return sec, err
	}
	if sec.Held, err = s.store.HeldTests(p.ID); err != nil {
		return sec, err
	}
	switch {
	case p.TestCommand == "":
		sec.Why, sec.NoCommand = "Set a test command on Edit project first.", true
	case sec.TestWorker == 0:
		sec.Why = "Choose a test worker first."
	}
	for _, t := range sec.Open {
		if t.Kind == store.KindTest {
			sec.Why, sec.NoCommand = "A test run is open.", false
		}
	}
	return sec, nil
}

// handleTestsOld: GET /projects/{id}/tests chooses that project and leads to
// the Tests page. 303, so a cached redirect never skips the choice.
func (s *Server) handleTestsOld(w http.ResponseWriter, r *http.Request) {
	p, ok := s.projectFromPath(w, r)
	if !ok {
		return
	}
	s.choose(w, r, p.ID)
	http.Redirect(w, r, "/tests", http.StatusSeeOther)
}
