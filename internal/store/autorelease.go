package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// AutoRelease is what the project's tag and deploy step knows now (R51):
// whether it is on, and every reason no release starts now. An empty list
// of reasons means the next event starts one.
type AutoRelease struct {
	On      bool
	Reasons []string
	// StoppedBy is the release after which automatic release is stopped,
	// until the human makes a successful one with the button.
	StoppedBy *Release
	// Blocked says the newest run on the newest commit has blocked tests.
	Blocked bool

	version string
	commit  string
}

// AutoRelease works out the step for a project, for the Release page.
func (s *Store) AutoRelease(projectID int64) (*AutoRelease, error) {
	return autoReleaseOf(s.db, projectID)
}

// autoReleaseOf lists every reason not to release now. The Release page
// and the decision both use it, so they can't disagree. It does not look
// at the project's tick.
func autoReleaseOf(q querier, projectID int64) (*AutoRelease, error) {
	page, err := releasePage(q, projectID)
	if err != nil {
		return nil, err
	}
	on, err := stepOn(q, projectID, StepRelease)
	if err != nil {
		return nil, err
	}
	a := &AutoRelease{On: on, version: page.Suggested, commit: page.Head}
	add := func(f string, args ...any) { a.Reasons = append(a.Reasons, fmt.Sprintf(f, args...)) }

	if page.Open != nil {
		add("A release is not finished yet: %s.", releaseName(page.Open))
	}
	var first *Release
	for i := range page.Releases {
		if r := &page.Releases[i]; !r.GoingBack && r.Outcome == OutcomeSuccess {
			first = r
			break
		}
	}
	if first == nil {
		add("The project has no successful release from the hub yet: you must make the first release with the button.")
	}
	if a.StoppedBy = stoppedBy(page.Releases); a.StoppedBy != nil {
		how := "failed"
		if a.StoppedBy.GoingBack {
			how = "was a going back"
		}
		add("Automatic release is stopped because %s %s. A successful release started with the button starts it again.", releaseName(a.StoppedBy), how)
	}
	switch {
	case len(page.Merged) == 0:
		add("No epic or fix has been merged since the last release.")
	case page.Last != nil && page.Head == page.Last.Commit:
		add("The newest commit is the one of the last release.")
	}
	// A merge or fix that is not finished may have pushed already: a run can
	// push before its lease runs out, before it is given back or before it
	// fails. A test run can then pass on that commit while the hub does not
	// know the merge, and the version would be worked out without it (RL-2).
	// Tags are never moved, so wait. The state counts, not how the run ended.
	// Done and cancelled are finished. So is skipped: a fix can end skipped
	// (nothing to fix), and such a task can never be cancelled or retried, so
	// counting it would hold the project for good.
	rows, err := q.Query(`SELECT kind, id, state FROM tasks WHERE project_id = ? AND kind IN ('merge', 'fix')
		AND state IN `+openFixStates+` ORDER BY id`, projectID)
	if err != nil {
		return nil, err
	}
	var unfinished []string
	failed := false
	for rows.Next() {
		var kind, state string
		var id int64
		if err := rows.Scan(&kind, &id, &state); err != nil {
			rows.Close()
			return nil, err
		}
		unfinished = append(unfinished, fmt.Sprintf("%s task #%d (%s)", kind, id, state))
		failed = failed || state == TaskFailed
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	if len(unfinished) > 0 {
		msg := "A merge or fix is not finished: " + strings.Join(unfinished, ", ") + ". The version is worked out when it is done or cancelled."
		if failed {
			msg += " A failed one holds automatic release until it is retried and done, or cancelled; a failed merge is cancelled by sending its epic back."
		}
		add("%s", msg)
	}
	run := page.TestRun
	switch {
	case run == nil:
		add("There is no test run yet.")
	case run.Commit != page.Head:
		add("The newest commit has no passed test run yet: the newest test run is on %s, not on %s.", short(run.Commit), short(page.Head))
	default:
		if run.Fail > 0 || run.Blocked > 0 {
			add("The test run on the newest commit has %d failed and %d blocked tests.", run.Fail, run.Blocked)
		}
		if run.Pass == 0 {
			add("The test run on the newest commit has no passed test.")
		}
		a.Blocked = run.Blocked > 0
	}
	if page.Head != "" {
		var had bool
		err := q.QueryRow(`SELECT EXISTS (SELECT 1 FROM releases WHERE project_id = ? AND commit_sha = ? AND going_back = 0)`,
			projectID, page.Head).Scan(&had)
		if err != nil {
			return nil, err
		}
		if had {
			add("The newest commit already had a release task: use the button to release it again.")
		}
	}
	if !shaRe.MatchString(page.Head) {
		add("The newest commit is not a full commit ID.")
	}
	if first != nil && page.Suggested == "" {
		add("There is no valid version to suggest.")
	}
	return a, nil
}

func releaseName(r *Release) string {
	if r.GoingBack {
		return fmt.Sprintf("going back to %s (task #%d)", r.Version, r.TaskID)
	}
	return fmt.Sprintf("release %s (task #%d)", r.Version, r.TaskID)
}

// stoppedBy returns the newest release that failed or went back, unless a
// later new release that the human started has succeeded and is done. It
// is worked out from the stored releases each time, so a restart or
// unticking the step can't clear it. releases is newest first.
func stoppedBy(releases []Release) *Release {
	for i := range releases {
		r := &releases[i]
		bad := r.TaskState == TaskFailed || r.Outcome == OutcomeFailure || (r.GoingBack && r.TaskState != TaskCancelled)
		if !bad {
			continue
		}
		for _, later := range releases[:i] {
			if !later.GoingBack && later.CreatedBy != SettingActor && later.Outcome == OutcomeSuccess && later.TaskState == TaskDone {
				return nil
			}
		}
		return r
	}
	return nil
}

// autoRelease creates the release task with the suggested version when the
// project's tag and deploy step is on and nothing is in the way. It is made
// as the button would make it, by the project's setting (R51). It is safe
// to repeat: a commit gets one automatic release task.
func autoRelease(tx *sql.Tx, projectID int64, now string) error {
	a, err := autoReleaseOf(tx, projectID)
	if err != nil || !a.On || len(a.Reasons) > 0 {
		return err
	}
	_, err = addReleaseTx(tx, now, projectID, a.version, a.commit, false, "", SettingActor)
	var cerr *ConflictError
	if errors.As(err, &cerr) {
		return nil
	}
	return err
}
