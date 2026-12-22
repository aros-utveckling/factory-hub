package web

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"

	"github.com/aros-utveckling/factory-hub/internal/store"
)

type projectsData struct {
	baseData
	Projects []store.Project
}

func (s *Server) handleProjects(w http.ResponseWriter, r *http.Request) {
	projects, err := s.store.Projects()
	if err != nil {
		serverError(w, err)
		return
	}
	data := projectsData{baseData: s.baseData(r), Projects: projects}
	data.Active = "projects"
	render(w, s.projectsTmpl, "layout", data)
}

type projectFormData struct {
	baseData
	Project  store.Project
	Problems []string
	// The test command card (RQ-30) shows what is stored, also when a save
	// of the form above was refused.
	Stored       store.Project
	TestCommands []store.TestCommandEvent
	Names        map[string]string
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

type projectData struct {
	baseData
	Project      store.Project
	Requirements []store.Requirement
	Sessions     []store.Session
	OpenSession  *store.Session
	Workers      []store.Worker // the project's workers
	Tasks        []store.Task
	Names        map[string]string
	Epics        []store.Epic
	Stuck        map[int64]bool
	// Planning (RQ-7): the requirements that may be picked, and a plan
	// task that is not done or cancelled, if any.
	Plannable []store.Requirement
	OpenPlan  *store.Task
	Problems  []string
}

func (s *Server) handleProject(w http.ResponseWriter, r *http.Request) {
	p, ok := s.projectFromPath(w, r)
	if !ok {
		return
	}
	s.renderProject(w, r, p, nil, http.StatusOK)
}

// renderProject shows a project. It opens on its requirements (RQ-18).
func (s *Server) renderProject(w http.ResponseWriter, r *http.Request, p store.Project, problems []string, status int) {
	reqs, err := s.store.Requirements(p.ID)
	if err != nil {
		serverError(w, err)
		return
	}
	s.follow(w, r, p.ID)
	data := projectData{baseData: s.baseData(r), Project: p, Requirements: reqs, Problems: problems}
	if data.Sessions, err = s.store.Sessions(p.ID); err == nil {
		if data.Tasks, err = s.store.Tasks(p.ID); err == nil {
			if data.Epics, err = s.store.Epics(p.ID); err == nil {
				if data.Stuck, err = s.store.StuckTasks(p.ID); err == nil {
					data.Names, err = s.store.ActorNames()
				}
			}
		}
	}
	for _, q := range reqs {
		if q.Progress == store.ProgressUncovered || q.Progress == store.ProgressFailing {
			data.Plannable = append(data.Plannable, q)
		}
	}
	for i, t := range data.Tasks {
		if t.Kind == store.KindPlan && t.State != store.TaskDone && t.State != store.TaskCancelled {
			data.OpenPlan = &data.Tasks[i]
		}
	}
	if err != nil {
		serverError(w, err)
		return
	}
	for i := range data.Sessions {
		if data.Sessions[i].Open() {
			data.OpenSession = &data.Sessions[i]
		}
	}
	all, err := s.store.Workers()
	if err != nil {
		serverError(w, err)
		return
	}
	for _, wk := range all {
		if slices.Contains(wk.ProjectIDs, p.ID) {
			data.Workers = append(data.Workers, wk)
		}
	}
	data.Active = "projects"
	if status != http.StatusOK {
		w.WriteHeader(status)
	}
	render(w, s.projectTmpl, "layout", data)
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
