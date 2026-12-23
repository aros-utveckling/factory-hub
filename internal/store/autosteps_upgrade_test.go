package store

import (
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/clock"
)

// Upgraded databases have all six steps off.
func TestAutoStepsOffAfterUpgrade(t *testing.T) {
	for _, dump := range []string{"hub-0.1.0.sql", "hub-0.2.0.sql", "hub-0.3.0.sql", "hub-0.4.0.sql"} {
		t.Run(dump, func(t *testing.T) {
			dir := loadDump(t, dump)
			s, err := Open(dir, clock.NewFake(time.Date(2026, 12, 1, 9, 10, 0, 0, time.UTC)))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			ps, err := s.Projects()
			if err != nil || len(ps) == 0 {
				t.Fatalf("projects: %v %v", ps, err)
			}
			for _, p := range ps {
				steps, err := s.AutoSteps(p.ID)
				if err != nil || len(steps) != 6 {
					t.Fatalf("steps: %v %v", steps, err)
				}
				for _, st := range steps {
					if st.On {
						t.Errorf("%s is on", st.Key)
					}
				}
			}
		})
	}
}

// A plan task from before the upgrade holds its requirement's version, so
// ending it with the step on does not plan that version again.
func TestAutoPlanningUpgradeKeepsHeldVersions(t *testing.T) {
	dir := loadDump(t, "hub-0.4.0.sql")
	s, err := Open(dir, clock.NewFake(time.Date(2026, 12, 1, 9, 10, 0, 0, time.UTC)))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ps, _ := s.Projects()
	var plan Task
	var pid int64
	for _, p := range ps {
		ts, _ := s.Tasks(p.ID)
		for _, tk := range ts {
			if tk.Kind == KindPlan && tk.State == TaskRunning {
				plan, pid = tk, p.ID
			}
		}
	}
	if plan.ID == 0 {
		t.Fatal("no running plan task in the dump")
	}
	before := map[int64]bool{}
	all, _ := s.Tasks(pid)
	for _, tk := range all {
		before[tk.ID] = true
	}
	if err := s.SetAutoSteps(pid, []string{StepStartPlanning}, "user:1"); err != nil {
		t.Fatal(err)
	}
	if err := s.Cancel(plan.ID, "user:1"); err != nil {
		t.Fatal(err)
	}
	after, _ := s.Tasks(pid)
	held, _ := s.PlanRequirements(plan.ID)
	for _, tk := range after {
		if tk.Kind != KindPlan || before[tk.ID] {
			continue
		}
		n, _ := s.PlanRequirements(tk.ID)
		for _, a := range n {
			for _, h := range held {
				if a == h {
					t.Errorf("new plan task %d plans R%d again", tk.ID, a)
				}
			}
		}
	}
}
