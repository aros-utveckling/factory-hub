package web

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/aros-utveckling/factory-hub/internal/store"
)

// releaseData is the Release page (RL-1, RL-26, RL-27).
type releaseData struct {
	baseData
	Project store.Project
	Page    *store.ReleasePage
	Problem string
	Names   map[string]string
}

func (s *Server) handleReleasePage(w http.ResponseWriter, r *http.Request) {
	p, ok := s.projectFromPath(w, r)
	if !ok {
		return
	}
	s.renderRelease(w, r, p, "")
}

func (s *Server) renderRelease(w http.ResponseWriter, r *http.Request, p store.Project, problem string) {
	page, err := s.store.Release(p.ID)
	if err != nil {
		serverError(w, err)
		return
	}
	s.follow(w, r, p.ID)
	data := releaseData{baseData: s.baseData(r), Project: p, Page: page, Problem: problem}
	if data.Names, err = s.store.ActorNames(); err != nil {
		serverError(w, err)
		return
	}
	data.Active = "projects"
	if problem != "" {
		w.WriteHeader(http.StatusConflict)
	}
	render(w, s.releaseTmpl, "layout", data)
}

// handleReleaseStart is the "Tag and deploy" button (RL-3, RL-4). The
// warnings are worked out again, so the kept ones are what was true.
func (s *Server) handleReleaseStart(w http.ResponseWriter, r *http.Request) {
	p, ok := s.projectFromPath(w, r)
	if !ok {
		return
	}
	page, err := s.store.Release(p.ID)
	if err != nil {
		serverError(w, err)
		return
	}
	commit := strings.TrimSpace(r.PostFormValue("commit"))
	if commit != page.Head {
		s.renderRelease(w, r, p, "The page was out of date: look at the newest commit again before you release.")
		return
	}
	who := store.UserActor(sessionFromContext(r.Context()).UserID)
	if _, err := s.store.StartRelease(p.ID, r.PostFormValue("version"), commit, page.Warnings, who); err != nil {
		s.releaseError(w, r, p, err)
		return
	}
	s.waiters.wakeAll()
	redirect(w, r, fmt.Sprintf("/projects/%d/release", p.ID))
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
	if _, err := s.store.GoBack(p.ID, id, store.UserActor(sessionFromContext(r.Context()).UserID)); err != nil {
		s.releaseError(w, r, p, err)
		return
	}
	s.waiters.wakeAll()
	redirect(w, r, fmt.Sprintf("/projects/%d/release", p.ID))
}

func (s *Server) releaseError(w http.ResponseWriter, r *http.Request, p store.Project, err error) {
	var verr *store.ValidationError
	var cerr *store.ConflictError
	switch {
	case errors.As(err, &verr):
		s.renderRelease(w, r, p, strings.Join(verr.Problems, "; "))
	case errors.As(err, &cerr):
		s.renderRelease(w, r, p, cerr.Reason)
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
