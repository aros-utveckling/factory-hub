package web

import (
	"net/http"

	"github.com/aros-utveckling/factory-hub/internal/store"
)

// needsYouData is the "Needs you" list across all projects (RQ-19). It
// holds proposed epics, epics at the round limit, requirement drafts and
// failed tasks; the other items arrive with epic review and test runs.
type needsYouData struct {
	baseData
	Epics    []store.EpicNeed
	Drafts   []store.DraftRef
	Failed   []store.Task
	Projects map[int64]string
}

func (s *Server) handleHome(w http.ResponseWriter, r *http.Request) {
	data := needsYouData{baseData: s.baseData(r), Projects: map[int64]string{}}
	var err error
	if data.Drafts, err = s.store.Drafts(); err == nil {
		if data.Failed, err = s.store.FailedTasks(); err == nil {
			data.Epics, err = s.store.EpicsNeedingYou()
		}
	}
	if err != nil {
		serverError(w, err)
		return
	}
	projects, err := s.store.Projects()
	if err != nil {
		serverError(w, err)
		return
	}
	for _, p := range projects {
		data.Projects[p.ID] = p.Name
	}
	data.Active = "home"
	render(w, s.homeTmpl, "layout", data)
}
