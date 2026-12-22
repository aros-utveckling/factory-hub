package web

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/aros-utveckling/factory-hub/internal/store"
)

type requirementFormData struct {
	baseData
	Project  store.Project
	Input    store.RequirementInput
	Problems []string
	Return   string
}

// blankTestRows is how many empty test rows the form offers for new tests.
const blankTestRows = 2

func (s *Server) handleRequirementNew(w http.ResponseWriter, r *http.Request) {
	p, ok := s.projectFromPath(w, r)
	if !ok {
		return
	}
	s.renderRequirementForm(w, r, p, store.RequirementInput{Priority: 3}, nil)
}

func (s *Server) handleRequirementEdit(w http.ResponseWriter, r *http.Request) {
	p, req, ok := s.requirementFromPath(w, r)
	if !ok {
		return
	}
	cur := req.Current()
	in := store.RequirementInput{Number: req.Number, Title: cur.Title, Text: cur.Text, Priority: cur.Priority}
	for _, t := range cur.Tests {
		in.Tests = append(in.Tests, store.TestInput{Number: t.Number, Title: t.Title, How: t.How, Expected: t.Expected, Kind: t.Kind()})
	}
	s.renderRequirementForm(w, r, p, in, nil)
}

func (s *Server) renderRequirementForm(w http.ResponseWriter, r *http.Request, p store.Project, in store.RequirementInput, problems []string) {
	for range blankTestRows {
		in.Tests = append(in.Tests, store.TestInput{})
	}
	s.follow(w, r, p.ID)
	data := requirementFormData{baseData: s.baseData(r), Project: p, Input: in, Problems: problems, Return: returnTo(r, "")}
	data.Active = "requirements"
	if problems != nil {
		w.WriteHeader(http.StatusUnprocessableEntity)
	}
	render(w, s.requirementFormTmpl, "layout", data)
}

// requirementFromForm reads the requirement form. Test rows whose fields
// are all empty are left out, which is how a test is removed.
func requirementFromForm(r *http.Request) store.RequirementInput {
	r.ParseForm()
	prio, _ := strconv.Atoi(r.PostFormValue("priority"))
	in := store.RequirementInput{Title: r.PostFormValue("title"), Text: r.PostFormValue("text"), Priority: prio}
	f := r.PostForm
	for i := range f["test_title"] {
		at := func(key string) string {
			if i < len(f[key]) {
				return f[key][i]
			}
			return ""
		}
		t := store.TestInput{Title: at("test_title"), How: at("test_how"), Expected: at("test_expected"), Kind: at("test_kind")}
		if strings.TrimSpace(t.Title+t.How+t.Expected+t.Kind) == "" {
			continue
		}
		t.Number, _ = strconv.ParseInt(at("test_number"), 10, 64)
		in.Tests = append(in.Tests, t)
	}
	return in
}

func (s *Server) handleRequirementCreate(w http.ResponseWriter, r *http.Request) {
	p, ok := s.projectFromPath(w, r)
	if !ok {
		return
	}
	s.saveRequirement(w, r, p, requirementFromForm(r))
}

func (s *Server) handleRequirementUpdate(w http.ResponseWriter, r *http.Request) {
	p, req, ok := s.requirementFromPath(w, r)
	if !ok {
		return
	}
	in := requirementFromForm(r)
	in.Number = req.Number
	s.saveRequirement(w, r, p, in)
}

func (s *Server) saveRequirement(w http.ResponseWriter, r *http.Request, p store.Project, in store.RequirementInput) {
	who := store.UserActor(sessionFromContext(r.Context()).UserID)
	number, err := s.store.SaveDraft(p.ID, in, who)
	var verr *store.ValidationError
	if errors.As(err, &verr) {
		s.renderRequirementForm(w, r, p, in, verr.Problems)
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	redirect(w, r, returnTo(r, fmt.Sprintf("/projects/%d/requirements/%d", p.ID, number)))
}

type requirementData struct {
	baseData
	Project     store.Project
	Requirement store.Requirement
	Events      []store.RequirementEvent
	Results     []store.TestResult // RQ-16
	// CanRecord: human results may be recorded now (RQ-15).
	CanRecord bool
	Names     map[string]string
	Problems  []string
}

func (s *Server) handleRequirement(w http.ResponseWriter, r *http.Request) {
	p, req, ok := s.requirementFromPath(w, r)
	if !ok {
		return
	}
	s.renderRequirement(w, r, p, req, nil)
}

func (s *Server) renderRequirement(w http.ResponseWriter, r *http.Request, p store.Project, req store.Requirement, problems []string) {
	events, err := s.store.RequirementEvents(req.ID)
	if err != nil {
		serverError(w, err)
		return
	}
	names, err := s.store.ActorNames()
	if err != nil {
		serverError(w, err)
		return
	}
	results, err := s.store.TestResults(req.ID)
	if err != nil {
		serverError(w, err)
		return
	}
	s.follow(w, r, p.ID)
	data := requirementData{baseData: s.baseData(r), Project: p, Requirement: req, Events: events, Results: results, Names: names, Problems: problems,
		CanRecord: req.Progress == store.ProgressBuilt || req.Progress == store.ProgressFailing || req.Progress == store.ProgressVerified}
	data.Active = "requirements"
	if problems != nil {
		w.WriteHeader(http.StatusUnprocessableEntity)
	}
	render(w, s.requirementTmpl, "layout", data)
}

// handleRequirementAction approves, discards or retires. Only the human can
// reach these routes (RQ-1); the worker API has no such action.
func (s *Server) handleRequirementAction(action func(st *store.Store, projectID, number int64, who string, r *http.Request) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, req, ok := s.requirementFromPath(w, r)
		if !ok {
			return
		}
		who := store.UserActor(sessionFromContext(r.Context()).UserID)
		err := action(s.store, p.ID, req.Number, who, r)
		var verr *store.ValidationError
		var cerr *store.ConflictError
		switch {
		case errors.As(err, &verr):
			s.renderRequirement(w, r, p, req, verr.Problems)
			return
		case errors.As(err, &cerr):
			s.renderRequirement(w, r, p, req, []string{cerr.Reason})
			return
		case err != nil:
			serverError(w, err)
			return
		}
		redirect(w, r, returnTo(r, fmt.Sprintf("/projects/%d/requirements/%d", p.ID, req.Number)))
	}
}

// formAction adapts a store action that needs no form values.
func formAction(f func(st *store.Store, projectID, number int64, who string) error) func(*store.Store, int64, int64, string, *http.Request) error {
	return func(st *store.Store, projectID, number int64, who string, _ *http.Request) error {
		return f(st, projectID, number, who)
	}
}

// recordResult keeps the human's result for a test they perform (RQ-15).
func recordResult(st *store.Store, projectID, number int64, who string, r *http.Request) error {
	test, _ := strconv.ParseInt(strings.TrimPrefix(r.PostFormValue("test"), "T"), 10, 64)
	return st.RecordHumanResult(projectID, number, test, r.PostFormValue("result"), r.PostFormValue("note"), who)
}

// returnTo is the form's "return" path if it is a local one, else def.
func returnTo(r *http.Request, def string) string {
	if v := r.FormValue("return"); strings.HasPrefix(v, "/") && !strings.HasPrefix(v, "//") {
		return v
	}
	return def
}

func (s *Server) requirementFromPath(w http.ResponseWriter, r *http.Request) (store.Project, store.Requirement, bool) {
	p, ok := s.projectFromPath(w, r)
	if !ok {
		return p, store.Requirement{}, false
	}
	n, err := strconv.ParseInt(r.PathValue("number"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return p, store.Requirement{}, false
	}
	req, err := s.store.Requirement(p.ID, n)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return p, req, false
	}
	if err != nil {
		serverError(w, err)
		return p, req, false
	}
	return p, req, true
}

// chooseNote is what the "choose-project" partial says: what needs a chosen
// project, and whether there is no project at all.
type chooseNote struct {
	For        string
	NoProjects bool
}

type reqGroup struct {
	Project      store.Project
	Requirements []store.Requirement
}

type requirementsData struct {
	baseData
	Groups []reqGroup
	One    *store.Project // the chosen project, nil for All projects
	Choose chooseNote
}

// handleRequirements is the Requirements page: the requirements of the
// chosen project, or of every project (RQ-18).
func (s *Server) handleRequirements(w http.ResponseWriter, r *http.Request) {
	data := requirementsData{baseData: s.baseData(r)}
	for _, p := range choiceFromContext(r.Context()).Projects {
		if data.Chosen != 0 && p.ID != data.Chosen {
			continue
		}
		reqs, err := s.store.Requirements(p.ID)
		if err != nil {
			serverError(w, err)
			return
		}
		data.Groups = append(data.Groups, reqGroup{Project: p, Requirements: reqs})
		if data.Chosen != 0 {
			pp := p
			data.One = &pp
		}
	}
	data.Choose = chooseNote{For: "write a new requirement", NoProjects: len(data.ChoiceProjects) == 0}
	data.Active = "requirements"
	render(w, s.requirementsTmpl, "layout", data)
}

// HasRequirements: some shown project has a requirement.
func (d requirementsData) HasRequirements() bool {
	for _, g := range d.Groups {
		if len(g.Requirements) > 0 {
			return true
		}
	}
	return false
}
