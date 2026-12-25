package web

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/aros-utveckling/factory-hub/internal/store"
)

// releaseSection is one project's part of the Release page (RL-1, RL-26).
type releaseSection struct {
	Project store.Project
	Page    *store.ReleasePage
	Auto    *store.AutoRelease
}

// releaseData is the Release page (RL-1, RL-26, RL-27).
type releaseData struct {
	baseData
	One      *store.Project
	Sections []releaseSection
	Problem  string
	Names    map[string]string
	Choose   chooseNote
	TestTime string
}

func (s *Server) handleReleasePage(w http.ResponseWriter, r *http.Request) {
	s.renderRelease(w, r, "")
}

// renderRelease shows the Release page; a reason makes it a 409.
func (s *Server) renderRelease(w http.ResponseWriter, r *http.Request, problem string) {
	data := releaseData{baseData: s.baseData(r), Problem: problem}
	projects, one := s.scope(r)
	data.One = one
	for _, p := range projects {
		page, err := s.store.Release(p.ID)
		if err != nil {
			serverError(w, err)
			return
		}
		auto, err := s.store.AutoRelease(p.ID)
		if err != nil {
			serverError(w, err)
			return
		}
		data.Sections = append(data.Sections, releaseSection{Project: p, Page: page, Auto: auto})
	}
	var err error
	if data.TestTime, err = s.store.TestTime(); err != nil {
		serverError(w, err)
		return
	}
	if data.Names, err = s.store.ActorNames(); err != nil {
		serverError(w, err)
		return
	}
	data.Choose = chooseNote{For: "start a release", NoProjects: len(data.ChoiceProjects) == 0}
	data.Active = "release"
	if problem != "" {
		w.WriteHeader(http.StatusConflict)
	}
	render(w, s.releaseTmpl, "layout", data)
}

// handleReleaseOld: GET /projects/{id}/release chooses that project and
// leads to the Release page (303).
func (s *Server) handleReleaseOld(w http.ResponseWriter, r *http.Request) {
	p, ok := s.projectFromPath(w, r)
	if !ok {
		return
	}
	s.choose(w, r, p.ID)
	http.Redirect(w, r, "/release", http.StatusSeeOther)
}

// handleReleaseStart is the "Tag and deploy" button (RL-3, RL-4). The
// warnings are worked out again, so the kept ones are what was true.
func (s *Server) handleReleaseStart(w http.ResponseWriter, r *http.Request) {
	p, ok := s.projectFromPath(w, r)
	if !ok {
		return
	}
	s.choose(w, r, p.ID)
	page, err := s.store.Release(p.ID)
	if err != nil {
		serverError(w, err)
		return
	}
	commit := strings.TrimSpace(r.PostFormValue("commit"))
	if commit != page.Head {
		s.renderRelease(w, r, "The page was out of date: look at the newest commit again before you release.")
		return
	}
	who := store.UserActor(sessionFromContext(r.Context()).UserID)
	if _, err := s.store.StartRelease(p.ID, r.PostFormValue("version"), commit, page.Warnings, who); err != nil {
		s.releaseError(w, r, err)
		return
	}
	s.waiters.wakeAll()
	redirect(w, r, "/release")
}

// handleReleaseGoBack is "Go back to this version" (RL-17, RL-26).
func (s *Server) handleReleaseGoBack(w http.ResponseWriter, r *http.Request) {
	p, ok := s.projectFromPath(w, r)
	if !ok {
		return
	}
	id, ok := pathID(w, r, "release")
	if !ok {
		return
	}
	s.choose(w, r, p.ID)
	if _, err := s.store.GoBack(p.ID, id, store.UserActor(sessionFromContext(r.Context()).UserID)); err != nil {
		s.releaseError(w, r, err)
		return
	}
	s.waiters.wakeAll()
	redirect(w, r, "/release")
}

func (s *Server) releaseError(w http.ResponseWriter, r *http.Request, err error) {
	var verr *store.ValidationError
	var cerr *store.ConflictError
	switch {
	case errors.As(err, &verr):
		s.renderRelease(w, r, strings.Join(verr.Problems, "; "))
	case errors.As(err, &cerr):
		s.renderRelease(w, r, cerr.Reason)
	default:
		actionError(w, r, err)
	}
}

// handlePlanFromFix starts planning from a fix that needs protected files
// (RL-32).
func (s *Server) handlePlanFromFix(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "task")
	if !ok {
		return
	}
	taskID, err := s.store.StartPlanningFromFix(id, store.UserActor(sessionFromContext(r.Context()).UserID))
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
	s.waiters.wakeAll()
	redirect(w, r, fmt.Sprintf("/tasks/%d", taskID))
}
