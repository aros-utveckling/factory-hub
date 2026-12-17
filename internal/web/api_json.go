package web

import (
	"time"

	"github.com/aros-utveckling/factory-hub/internal/store"
)

// The claim reply as JSON (TQ-34, RQ-23). docs/doc-worker-api.md
// describes it for worker authors; keep the two in step.

type claimReply struct {
	Kind        string         `json:"kind"`
	TaskID      int64          `json:"task_id"`
	RunID       int64          `json:"run_id"`
	LeaseEnd    string         `json:"lease_end"`
	Project     projectJSON    `json:"project"`
	EarlierRuns []runJSON      `json:"earlier_runs"`
	Write       *writeTaskJSON `json:"write,omitempty"`
}

type projectJSON struct {
	ID           int64  `json:"id"`
	Name         string `json:"name"`
	RepoURL      string `json:"repo_url"`
	BaseBranch   string `json:"base_branch"`
	TestApproach string `json:"test_approach"`
}

type runJSON struct {
	RunID     int64  `json:"run_id"`
	WorkerID  int64  `json:"worker_id"`
	StartedAt string `json:"started_at"`
	EndedAt   string `json:"ended_at"`
	Outcome   string `json:"outcome"`
	Summary   string `json:"summary"`
	Commit    string `json:"commit"`
}

type writeTaskJSON struct {
	SessionID    int64             `json:"session_id"`
	Messages     []messageJSON     `json:"messages"`
	Requirements []requirementJSON `json:"requirements"`
}

type messageJSON struct {
	ID     int64  `json:"id"`
	Author string `json:"author"`
	Text   string `json:"text"`
	At     string `json:"at"`
}

type requirementJSON struct {
	Number   int64         `json:"number"`
	Progress string        `json:"progress"`
	Retired  bool          `json:"retired"`
	Versions []versionJSON `json:"versions"`
}

type versionJSON struct {
	Version  int        `json:"version"`
	State    string     `json:"state"`
	Title    string     `json:"title"`
	Text     string     `json:"text"`
	Priority int        `json:"priority"`
	Tests    []testJSON `json:"tests"`
}

type testJSON struct {
	Number   int64  `json:"number"`
	Title    string `json:"title"`
	How      string `json:"how"`
	Expected string `json:"expected"`
	Kind     string `json:"kind"`
}

// apiTime turns a stored time into RFC 3339 for the API.
func apiTime(v string) string {
	if v == "" {
		return ""
	}
	return store.ParseTime(v).Format(time.RFC3339)
}

func claimJSON(c *store.Claim) claimReply {
	out := claimReply{
		Kind:     c.Task.Kind,
		TaskID:   c.Task.ID,
		RunID:    c.Run.ID,
		LeaseEnd: apiTime(c.Run.LeaseEnd),
		Project: projectJSON{ID: c.Project.ID, Name: c.Project.Name, RepoURL: c.Project.RepoURL,
			BaseBranch: c.Project.BaseBranch, TestApproach: c.Project.TestApproach},
		EarlierRuns: []runJSON{},
	}
	for _, r := range c.EarlierRuns {
		out.EarlierRuns = append(out.EarlierRuns, runJSON{RunID: r.ID, WorkerID: r.WorkerID, StartedAt: apiTime(r.StartedAt),
			EndedAt: apiTime(r.EndedAt), Outcome: r.Outcome, Summary: r.Summary, Commit: r.Commit})
	}
	if c.Write != nil {
		wj := &writeTaskJSON{SessionID: c.Write.SessionID, Messages: []messageJSON{}, Requirements: []requirementJSON{}}
		for _, m := range c.Write.Messages {
			wj.Messages = append(wj.Messages, messageJSON{ID: m.ID, Author: m.Author, Text: m.Text, At: apiTime(m.At)})
		}
		for _, r := range c.Write.Requirements {
			rj := requirementJSON{Number: r.Number, Progress: r.Progress, Retired: r.Retired, Versions: []versionJSON{}}
			for _, v := range r.Versions {
				vj := versionJSON{Version: v.Version, State: v.State, Title: v.Title, Text: v.Text, Priority: v.Priority, Tests: []testJSON{}}
				for _, t := range v.Tests {
					vj.Tests = append(vj.Tests, testJSON{Number: t.Number, Title: t.Title, How: t.How, Expected: t.Expected, Kind: t.Kind()})
				}
				rj.Versions = append(rj.Versions, vj)
			}
			wj.Requirements = append(wj.Requirements, rj)
		}
		out.Write = wj
	}
	return out
}
