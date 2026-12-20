// upgradecheck opens a hub database with this version's store code and
// reads every kind of row, as the hub's pages do (RL-19). upgrade-check.sh
// builds it in the new version, which migrates a copy of the database,
// then in the previous version, which must still read it.
//
// It uses only store functions that 0.5.1 has, so it builds in both.
package main

import (
	"fmt"
	"os"

	"github.com/aros-utveckling/factory-hub/internal/store"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: upgradecheck <data dir>")
		os.Exit(2)
	}
	if err := check(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, "upgradecheck:", err)
		os.Exit(1)
	}
}

func check(dir string) error {
	st, err := store.Open(dir, nil)
	if err != nil {
		return fmt.Errorf("open: %w", err)
	}
	defer st.Close()
	if err := st.ResumeLeases(); err != nil {
		return fmt.Errorf("resume leases: %w", err)
	}
	var version int
	if err := st.DB().QueryRow(`SELECT MAX(version) FROM schema_version`).Scan(&version); err != nil {
		return fmt.Errorf("schema version: %w", err)
	}
	if _, err := st.Workers(); err != nil {
		return fmt.Errorf("workers: %w", err)
	}
	projects, err := st.Projects()
	if err != nil {
		return fmt.Errorf("projects: %w", err)
	}
	rows := 0
	for _, p := range projects {
		reqs, err := st.Requirements(p.ID)
		if err != nil {
			return fmt.Errorf("project %d requirements: %w", p.ID, err)
		}
		epics, err := st.Epics(p.ID)
		if err != nil {
			return fmt.Errorf("project %d epics: %w", p.ID, err)
		}
		tasks, err := st.Tasks(p.ID)
		if err != nil {
			return fmt.Errorf("project %d tasks: %w", p.ID, err)
		}
		for _, t := range tasks {
			if _, err := st.Runs(t.ID); err != nil {
				return fmt.Errorf("task %d runs: %w", t.ID, err)
			}
			if _, err := st.TaskEvents(t.ID); err != nil {
				return fmt.Errorf("task %d events: %w", t.ID, err)
			}
		}
		if _, err := st.TestRuns(p.ID); err != nil {
			return fmt.Errorf("project %d test runs: %w", p.ID, err)
		}
		rows += len(reqs) + len(epics) + len(tasks)
	}
	fmt.Printf("ok: schema version %d, %d projects, %d requirements, epics and tasks read\n", version, len(projects), rows)
	return nil
}
