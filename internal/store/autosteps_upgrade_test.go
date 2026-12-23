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
