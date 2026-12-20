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
	Epics  []store.EpicNeed
	Drafts []store.DraftRef
	Failed []store.Task
	// HumanTests are human tests without a current result on built
	// requirements (RQ-19).
	HumanTests []store.HumanTestNeed
	// HeldTests failed and get no fix: a reason why not, or no more
	// fixes (RQ-33, RQ-34). TestRuns are projects whose latest run had no
	// results or whose run did not finish within 24 hours.
	HeldTests []store.HeldTest
	TestRuns  []store.TestRunNeed
	Projects  map[int64]string
	// NeedsPlanning is what a failed fix said it needs, by task (RL-32).
	NeedsPlanning map[int64]string
}

func (s *Server) handleHome(w http.ResponseWriter, r *http.Request) {
	data := needsYouData{baseData: s.baseData(r), Projects: map[int64]string{}}
	var err error
	if data.Drafts, err = s.store.Drafts(); err == nil {
		if data.Failed, err = s.store.FailedTasks(); err == nil {
			if data.Epics, err = s.store.EpicsNeedingYou(); err == nil {
				if data.HumanTests, err = s.store.HumanTestsNeedingYou(); err == nil {
					if data.HeldTests, err = s.store.HeldTestsNeedingYou(); err == nil {
						data.TestRuns, err = s.store.TestRunsNeedingYou()
					}
				}
			}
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
	data.NeedsPlanning = map[int64]string{}
	for _, t := range data.Failed {
		if t.Kind != store.KindFix {
			continue
		}
		note, err := s.store.FixNeedsPlanning(t.ID)
		if err != nil {
			serverError(w, err)
			return
		}
		if note != "" {
			data.NeedsPlanning[t.ID] = note
		}
	}
	data.Active = "home"
	render(w, s.homeTmpl, "layout", data)
}
