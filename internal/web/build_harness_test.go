package web

import (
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
