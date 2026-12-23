package web

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/aros-utveckling/factory-hub/internal/store"
)

type projectFormData struct {
	baseData
	Project  store.Project
	Problems []string
	// The test command card (RQ-30) shows what is stored, also when a save
	// of the form above was refused.
	Stored       store.Project
	TestCommands []store.TestCommandEvent
	Names        map[string]string
	Steps        []store.AutoStep
	StepEvents   []store.AutoStepEvent
}

// loadTestCommand fills the test command card of Edit project.
func (s *Server) loadTestCommand(d *projectFormData, id int64) error {
	var err error
	if d.Stored, err = s.store.Project(id); err != nil {
		return err
	}
	if d.TestCommands, err = s.store.TestCommandEvents(id); err != nil {
		return err
	}
	if d.Steps, err = s.store.AutoSteps(id); err != nil {
		return err
	}
	if d.StepEvents, err = s.store.AutoStepEvents(id); err != nil {
		return err
	}
	d.Names, err = s.store.ActorNames()
	return err
}

func (s *Server) handleProjectNew(w http.ResponseWriter, r *http.Request) {
	data := projectFormData{baseData: s.baseData(r)}
	data.Active = "requirements"
	render(w, s.projectFormTmpl, "layout", data)
}

func projectFromForm(r *http.Request) store.Project {
	return store.Project{
		Name:         r.PostFormValue("name"),
		RepoURL:      r.PostFormValue("repo_url"),
		BaseBranch:   r.PostFormValue("base_branch"),
		TestApproach: r.PostFormValue("test_approach"),

		BreakdownChecklist: r.PostFormValue("breakdown_checklist"),
	}
}

func (s *Server) handleProjectCreate(w http.ResponseWriter, r *http.Request) {
	p := projectFromForm(r)
	id, err := s.store.CreateProject(p)
	if err != nil {
		s.projectFormError(w, r, p, err)
		return
	}
	s.choose(w, r, id)
	redirect(w, r, "/requirements")
}

func (s *Server) handleProjectEdit(w http.ResponseWriter, r *http.Request) {
	p, ok := s.projectFromPath(w, r)
	if !ok {
		return
	}
	s.follow(w, r, p.ID)
	data := projectFormData{baseData: s.baseData(r), Project: p}
	if err := s.loadTestCommand(&data, p.ID); err != nil {
		serverError(w, err)
		return
	}
	data.Active = "requirements"
	render(w, s.projectFormTmpl, "layout", data)
}

func (s *Server) handleProjectUpdate(w http.ResponseWriter, r *http.Request) {
	old, ok := s.projectFromPath(w, r)
	if !ok {
		return
	}
	p := projectFromForm(r)
	p.ID = old.ID
	if err := s.store.UpdateProject(p); err != nil {
		s.projectFormError(w, r, p, err)
		return
	}
	redirect(w, r, "/requirements")
}

func (s *Server) projectFormError(w http.ResponseWriter, r *http.Request, p store.Project, err error) {
	var verr *store.ValidationError
	if !errors.As(err, &verr) {
		serverError(w, err)
		return
	}
	data := projectFormData{baseData: s.baseData(r), Project: p, Problems: verr.Problems}
	if p.ID != 0 {
		if err := s.loadTestCommand(&data, p.ID); err != nil {
			serverError(w, err)
			return
		}
	}
	data.Active = "requirements"
	w.WriteHeader(http.StatusUnprocessableEntity)
	render(w, s.projectFormTmpl, "layout", data)
}

// projectFromPath loads the project named by {project}, writing a 404 when
// there is none.
func (s *Server) projectFromPath(w http.ResponseWriter, r *http.Request) (store.Project, bool) {
	id, err := strconv.ParseInt(r.PathValue("project"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return store.Project{}, false
	}
	p, err := s.store.Project(id)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return store.Project{}, false
	}
	if err != nil {
		serverError(w, err)
		return store.Project{}, false
	}
	return p, true
}

// handleTestCommand sets the project's test command (RQ-30).
func (s *Server) handleTestCommand(w http.ResponseWriter, r *http.Request) {
	p, ok := s.projectFromPath(w, r)
	if !ok {
		return
	}
	who := store.UserActor(sessionFromContext(r.Context()).UserID)
	if err := s.store.SetTestCommand(p.ID, r.FormValue("command"), who); err != nil {
		actionError(w, r, err)
		return
	}
	redirect(w, r, fmt.Sprintf("/projects/%d/edit", p.ID))
}

// handleAutoSteps saves the ticks of the automatic steps (R45). Only a
// signed-in human reaches it.
func (s *Server) handleAutoSteps(w http.ResponseWriter, r *http.Request) {
	p, ok := s.projectFromPath(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	who := store.UserActor(sessionFromContext(r.Context()).UserID)
	if err := s.store.SetAutoSteps(p.ID, r.PostForm["step"], who); err != nil {
		var verr *store.ValidationError
		if !errors.As(err, &verr) {
			actionError(w, r, err)
			return
		}
		data := projectFormData{baseData: s.baseData(r), Project: p, Problems: verr.Problems}
		if err := s.loadTestCommand(&data, p.ID); err != nil {
			serverError(w, err)
			return
		}
		data.Active = "requirements"
		w.WriteHeader(http.StatusUnprocessableEntity)
		render(w, s.projectFormTmpl, "layout", data)
		return
	}
	s.waiters.wakeAll() // a saved tick may have made new work
	redirect(w, r, fmt.Sprintf("/projects/%d/edit", p.ID))
}
