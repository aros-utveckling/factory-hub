package web

import (
	"encoding/json"
	"github.com/aros-utveckling/factory-hub/internal/fakeworker"
	"github.com/aros-utveckling/factory-hub/internal/store"
)

// buildKinds is what a worker with a working box asks for.
var buildKinds = []string{"write", "plan", "split", "check", "build"}

// activeEpic takes a new epic through split and a passing check, so it is
// active with the three build tasks of threeDrafts: D1 ready, D2 and D3
// waiting on D1.
func (s planSetup) activeEpic(goal string) (store.Epic, []store.Task) {
	s.t.Helper()
	e := s.approvedEpic(goal)
	s.accepted(s.claim("split"), splitReport())
	s.accepted(s.claim("check"), passReport())
	e = s.epic(e.ID)
	if e.State != store.EpicActive {
		s.t.Fatalf("epic is %s, want active", e.State)
	}
	return e, s.tasksOf(e.ID, store.KindBuild)
}

// setState puts a task in a state directly, to set up a test.
func (s planSetup) setState(taskID int64, state string) {
	s.t.Helper()
	if _, err := s.st.DB().Exec(`UPDATE tasks SET state = ? WHERE id = ?`, state, taskID); err != nil {
		s.t.Fatal(err)
	}
}

// addBuildTask adds a ready build task to an epic directly, to set up a
// test.
func (s planSetup) addBuildTask(e store.Epic, title string) store.Task {
	s.t.Helper()
	res, err := s.st.DB().Exec(`INSERT INTO tasks(kind, project_id, epic_id, title, brief, criteria, state, priority, created_at)
		VALUES ('build', ?, ?, ?, ?, 'it works', 'ready', 3, ?)`, e.ProjectID, e.ID, title, title+" brief", store.Stamp(s.clk.Now()))
	if err != nil {
		s.t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return s.task(id)
}

// states2id finds a task's ID by its title.
func states2id(tasks []store.Task, title string) int64 {
	for _, t := range tasks {
		if t.Title == title {
			return t.ID
		}
	}
	return 0
}

// fullReview is a review report that tried every area and found nothing.
func fullReview() fakeworker.Report {
	return fakeworker.Report{Outcome: "success", Summary: "reviewed", Tried: fakeworker.FullTried()}.FullParts()
}

// claimReview claims with review among the kinds and wants a review task.
func (s planSetup) claimReview() *fakeworker.Claim {
	s.t.Helper()
	c, r, err := s.wk.ClaimKinds(0, append([]string{"review"}, buildKinds...), "", "")
	if err != nil || c == nil || c.Kind != "review" {
		s.t.Fatalf("review claim: %+v %v %v", c, r, err)
	}
	return c
}

// finishReview claims the epic's review task and reports a full review, so
// the epic goes to the human's review.
func (s planSetup) finishReview(e store.Epic) {
	s.t.Helper()
	c := s.claimReview()
	var rv struct {
		AskFiles []string `json:"ask_files"`
	}
	if err := json.Unmarshal(c.Review, &rv); err != nil {
		s.t.Fatal(err)
	}
	s.accepted(c, fullReview().FullParts(rv.AskFiles...))
	if st := s.epic(e.ID).State; st != store.EpicReview {
		s.t.Fatalf("epic is %s after its review, want review", st)
	}
}
