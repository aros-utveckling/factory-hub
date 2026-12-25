package store

import (
	"database/sql"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// KindRelease tags a commit and deploys it by the worker's local recipe,
// without AI (req-release.md).
const KindRelease = "release"

// versionRe is a release version: X.Y.Z with whole numbers (RL-9).
var versionRe = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

// shaRe is a full commit ID.
var shaRe = regexp.MustCompile(`^[0-9a-f]{40}$`)

// Release is one release of a project (RL-25).
type Release struct {
	ID         int64
	ProjectID  int64
	TaskID     int64
	Version    string
	Commit     string
	GoingBack  bool
	Warnings   string
	CreatedBy  string
	CreatedAt  string
	Outcome    string // success, failure or empty until reported
	Summary    string
	Rescue     string // the failed step's rescue command (RL-27)
	ReportedAt string
	// Previous and PreviousCommit are the release that ran before, as the
	// worker reported it (RL-17).
	Previous       string
	PreviousCommit string
	TaskState      string
	Steps          []ReleaseStep
}

// ReleaseStep is one step's result (RL-25).
type ReleaseStep struct {
	Name      string `json:"name"`
	Outcome   string `json:"outcome"` // pass, fail or skipped
	Log       string `json:"log,omitempty"`
	Rescue    string `json:"rescue,omitempty"`
	StartedAt string `json:"started_at,omitempty"`
	EndedAt   string `json:"ended_at,omitempty"`
}

// ReleaseContext is a release claim's content (RL-8): nothing else from
// the hub reaches a step.
type ReleaseContext struct {
	Version   string
	Commit    string
	GoingBack bool
}

// ReleasePage is what the Release page shows (RL-1).
type ReleasePage struct {
	Last      *Release // the release that runs: the newest successful one
	Suggested string   // RL-2; empty without a last release
	Head      string   // the newest base branch commit the hub knows
	HeadAt    string
	Merged    []MergedCommit // epics and fixes since the last release
	TestRun   *TestRun       // the newest test run
	Warnings  []string       // RL-3
	Open      *Release       // an unfinished release, if any (RL-4)
	Releases  []Release      // all, newest first
	GoBackTo  *Release       // RL-17, RL-26: the release before Last, with Last's ID
}

// ReleaseOf returns the release of a release task.
func (s *Store) ReleaseOf(taskID int64) (*Release, error) {
	rs, err := s.releases(`WHERE r.task_id = ?`, taskID)
	if err != nil || len(rs) == 0 {
		return nil, err
	}
	return &rs[0], nil
}

func (s *Store) releases(where string, args ...any) ([]Release, error) {
	return releasesOf(s.db, where, args...)
}

func releasesOf(q querier, where string, args ...any) ([]Release, error) {
	rows, err := q.Query(`SELECT r.id, r.project_id, r.task_id, r.version, r.commit_sha, r.going_back, r.warnings,
		r.created_by, r.created_at, r.outcome, r.summary, r.rescue, r.reported_at, r.previous, r.previous_commit, t.state
		FROM releases r JOIN tasks t ON t.id = r.task_id `+where+` ORDER BY r.id DESC`, args...)
	if err != nil {
		return nil, err
	}
	var out []Release
	for rows.Next() {
		var r Release
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.TaskID, &r.Version, &r.Commit, &r.GoingBack, &r.Warnings,
			&r.CreatedBy, &r.CreatedAt, &r.Outcome, &r.Summary, &r.Rescue, &r.ReportedAt, &r.Previous, &r.PreviousCommit, &r.TaskState); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if out[i].Steps, err = releaseSteps(q, out[i].ID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func releaseSteps(q querier, releaseID int64) ([]ReleaseStep, error) {
	rows, err := q.Query(`SELECT name, outcome, log, rescue, started_at, ended_at FROM release_steps WHERE release_id = ? ORDER BY position`, releaseID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ReleaseStep
	for rows.Next() {
		var st ReleaseStep
		if err := rows.Scan(&st.Name, &st.Outcome, &st.Log, &st.Rescue, &st.StartedAt, &st.EndedAt); err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

// Release returns the Release page's content for a project.
func (s *Store) Release(projectID int64) (*ReleasePage, error) {
	return releasePage(s.db, projectID)
}

// releasePage works out the Release page on a database or a transaction.
func releasePage(q querier, projectID int64) (*ReleasePage, error) {
	all, err := releasesOf(q, `WHERE r.project_id = ?`, projectID)
	if err != nil {
		return nil, err
	}
	p := &ReleasePage{Releases: all}
	// since and newest are the newest successful new release: what was
	// merged after it is new, and the next version follows it. Going back
	// changes what runs, not that.
	var since string
	var newest *Release
	for i := range all {
		r := &all[i]
		if p.Open == nil && (r.TaskState == TaskReady || r.TaskState == TaskRunning || r.TaskState == TaskWaiting) {
			p.Open = r
		}
		if p.Last == nil && r.Outcome == OutcomeSuccess {
			p.Last = r
		}
		if newest == nil && r.Outcome == OutcomeSuccess && !r.GoingBack {
			newest = r
			since = r.CreatedAt
		}
	}
	if l := p.Last; l != nil && !l.GoingBack && l.Previous != "" && l.PreviousCommit != "" {
		p.GoBackTo = &Release{ID: l.ID, ProjectID: projectID, Version: l.Previous, Commit: l.PreviousCommit}
	}
	// RL-1: what reached the base branch since the last release, by time.
	rows, err := q.Query(`SELECT t.id, t.kind, r.commit_sha, r.summary, r.ended_at FROM runs r JOIN tasks t ON t.id = r.task_id
		WHERE t.project_id = ? AND t.kind IN ('merge', 'fix') AND r.outcome = 'success' AND r.commit_sha <> '' AND r.review = '' AND r.ended_at > ?
		ORDER BY r.ended_at DESC, r.id DESC`, projectID, since)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var m MergedCommit
		if err := rows.Scan(&m.TaskID, &m.Kind, &m.Commit, &m.Summary, &m.At); err != nil {
			rows.Close()
			return nil, err
		}
		p.Merged = append(p.Merged, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	runs, err := testRuns(q, projectID)
	if err != nil {
		return nil, err
	}
	if len(runs) > 0 {
		p.TestRun = &runs[0]
	}
	if p.Head, p.HeadAt, err = newestCommit(q, projectID); err != nil {
		return nil, err
	}
	if newest != nil {
		epic := false
		for _, m := range p.Merged {
			epic = epic || m.Kind == KindMerge
		}
		// A failed release may have made its tag already (RL-13), so the
		// suggestion comes after every version tried.
		high := newest.Version
		for _, r := range all {
			if !r.GoingBack && lessVersion(high, r.Version) {
				high = r.Version
			}
		}
		p.Suggested = nextVersion(high, epic)
	}
	switch {
	case p.TestRun == nil:
		p.Warnings = append(p.Warnings, "There is no test run yet.")
	case p.TestRun.Commit != p.Head:
		p.Warnings = append(p.Warnings, fmt.Sprintf("The newest test run is on %s, an older commit than %s, or the hub cannot confirm that it is newer.", short(p.TestRun.Commit), short(p.Head)))
	}
	if p.TestRun != nil && (p.TestRun.Fail > 0 || p.TestRun.Blocked > 0) {
		p.Warnings = append(p.Warnings, fmt.Sprintf("The newest test run has %d failed and %d blocked tests.", p.TestRun.Fail, p.TestRun.Blocked))
	}
	return p, nil
}

// newestCommit walks the project's successful runs that have a commit, by
// end time, and returns the newest base branch commit the hub knows and when
// it was recorded.
//
// A merge or fix that reached the base branch is always the newest. A test
// run on another commit counts only if the hub never saw that commit before
// and the run was claimed after the newest commit was recorded: the worker
// fetches the base branch after the claim and pushes a merge before it
// reports it, so such a run saw everything the hub knew, and its commit was
// pushed by hand. Any other test run tested an older commit, or one the hub
// cannot confirm, and is ignored. A commit whose only runs were ignored
// because they were claimed too early is not marked as seen, so a later run
// claimed after the newest record can make it the newest. A commit that was
// seen stays seen: a run on a commit the hub knows is older never counts.
func newestCommit(q querier, projectID int64) (head, headAt string, err error) {
	rows, err := q.Query(`SELECT t.kind, r.commit_sha, r.started_at, r.ended_at FROM runs r JOIN tasks t ON t.id = r.task_id
		WHERE t.project_id = ? AND r.outcome = 'success' AND r.commit_sha <> ''
		AND (t.kind = 'test' OR (t.kind IN ('merge', 'fix') AND r.review = ''))
		ORDER BY r.ended_at, r.id`, projectID)
	if err != nil {
		return "", "", err
	}
	defer rows.Close()
	seen := map[string]bool{}
	for rows.Next() {
		var kind, sha, started, ended string
		if err := rows.Scan(&kind, &sha, &started, &ended); err != nil {
			return "", "", err
		}
		switch {
		case kind != KindTest:
			head, headAt = sha, ended
		case sha == head:
		case !seen[sha] && head != "" && started <= headAt:
			// Ignored only because it was claimed too early: not seen, so a
			// later run on it, claimed after the newest record, can count.
			continue
		case !seen[sha]:
			head, headAt = sha, ended
		}
		seen[sha] = true
	}
	return head, headAt, rows.Err()
}

func short(sha string) string {
	if len(sha) > 10 {
		return sha[:10]
	}
	return sha
}

// nextVersion raises the patch number, or the minor number after an epic
// (RL-2).
func nextVersion(v string, epic bool) string {
	m := versionRe.FindStringSubmatch(v)
	if m == nil {
		return ""
	}
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	patch, _ := strconv.Atoi(m[3])
	if epic {
		return fmt.Sprintf("%d.%d.0", major, minor+1)
	}
	return fmt.Sprintf("%d.%d.%d", major, minor, patch+1)
}

// lessVersion compares two X.Y.Z versions.
func lessVersion(a, b string) bool {
	ma, mb := versionRe.FindStringSubmatch(a), versionRe.FindStringSubmatch(b)
	if ma == nil || mb == nil {
		return false
	}
	for i := 1; i <= 3; i++ {
		x, _ := strconv.Atoi(ma[i])
		y, _ := strconv.Atoi(mb[i])
		if x != y {
			return x < y
		}
	}
	return false
}

// StartRelease creates the one release task for a commit and version
// (RL-3, RL-4). The warnings the page showed are kept with it.
func (s *Store) StartRelease(projectID int64, version, commit string, warnings []string, who string) (int64, error) {
	version, commit = strings.TrimSpace(version), strings.TrimSpace(commit)
	var p []string
	if !versionRe.MatchString(version) {
		p = append(p, "the version must be X.Y.Z with whole numbers, like 0.6.0")
	}
	if !shaRe.MatchString(commit) {
		p = append(p, "the commit must be a full commit ID")
	}
	if len(p) > 0 {
		return 0, &ValidationError{Problems: p}
	}
	return s.addRelease(projectID, version, commit, false, strings.Join(warnings, " "), who)
}

// GoBack creates a release task that deploys the release just before the
// one that runs, without a new tag (RL-17, RL-26). releaseID is the
// release that runs.
func (s *Store) GoBack(projectID, releaseID int64, who string) (int64, error) {
	page, err := s.Release(projectID)
	if err != nil {
		return 0, err
	}
	if page.GoBackTo == nil || page.GoBackTo.ID != releaseID {
		return 0, conflict("only the release just before the one that runs can be deployed again from here, and only once in a row; use the terminal for anything further")
	}
	return s.addRelease(projectID, page.GoBackTo.Version, page.GoBackTo.Commit, true, "", who)
}

func (s *Store) addRelease(projectID int64, version, commit string, goingBack bool, warnings, who string) (int64, error) {
	var id int64
	err := s.write(func(tx *sql.Tx) error {
		var err error
		id, err = addReleaseTx(tx, ts(s.Now()), projectID, version, commit, goingBack, warnings, who)
		return err
	})
	return id, err
}

// addReleaseTx creates the release task and its release inside a write
// transaction.
func addReleaseTx(tx *sql.Tx, now string, projectID int64, version, commit string, goingBack bool, warnings, who string) (int64, error) {
	if !goingBack {
		var taken bool
		if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM releases WHERE project_id = ? AND version = ? AND going_back = 0 AND outcome = 'success')`, projectID, version).Scan(&taken); err != nil {
			return 0, err
		}
		if taken {
			return 0, conflict(fmt.Sprintf("%s was already released; pick a new version", version))
		}
	}
	title := "Release " + version
	if goingBack {
		title = "Go back to " + version
	}
	id, err := insertTask(tx, Task{Kind: KindRelease, ProjectID: projectID, Title: title, Priority: 3}, TaskReady, who, now)
	if isUniqueViolation(err) {
		return 0, conflict("this project already has a release that is not finished")
	}
	if err != nil {
		return 0, err
	}
	_, err = tx.Exec(`INSERT INTO releases(project_id, task_id, version, commit_sha, going_back, warnings, created_by, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		projectID, id, version, commit, goingBack, warnings, who, now)
	return id, err
}

func (s *Store) releaseContext(task Task) (*ReleaseContext, error) {
	r, err := s.ReleaseOf(task.ID)
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, fmt.Errorf("release task %d has no release", task.ID)
	}
	return &ReleaseContext{Version: r.Version, Commit: r.Commit, GoingBack: r.GoingBack}, nil
}

// checkReleaseFields lists what is wrong with a release report's steps.
func checkReleaseFields(rep *Report) []string {
	var p []string
	if len(rep.Steps) > 50 {
		p = append(p, "a release report has at most 50 steps")
	}
	for i := range rep.Steps {
		st := &rep.Steps[i]
		st.Name = strings.TrimSpace(st.Name)
		if st.Name == "" {
			p = append(p, fmt.Sprintf("step %d needs a name", i+1))
		}
		if st.Outcome != "pass" && st.Outcome != "fail" && st.Outcome != "skipped" {
			p = append(p, fmt.Sprintf("step %q: outcome must be pass, fail or skipped", st.Name))
		}
		st.Log = clipText(st.Log, 64<<10)
		st.Rescue = clipText(st.Rescue, 1000)
	}
	rep.Rescue = clipText(strings.TrimSpace(rep.Rescue), 1000)
	if rep.Previous != "" && (!versionRe.MatchString(rep.Previous) || !shaRe.MatchString(rep.PreviousCommit)) {
		p = append(p, "previous must be X.Y.Z with its full commit ID")
	}
	return p
}

func clipText(s string, n int) string {
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

// saveReleaseResult keeps a release report's outcome and steps (RL-25).
// A late report fills a release that has none yet.
func saveReleaseResult(tx *sql.Tx, taskID int64, rep *Report, now string) error {
	var id int64
	var reported string
	if err := tx.QueryRow(`SELECT id, reported_at FROM releases WHERE task_id = ?`, taskID).Scan(&id, &reported); err != nil {
		return err
	}
	if reported != "" {
		return nil
	}
	if _, err := tx.Exec(`UPDATE releases SET outcome = ?, summary = ?, rescue = ?, reported_at = ?, previous = ?, previous_commit = ? WHERE id = ?`,
		rep.Outcome, rep.Summary, rep.Rescue, now, rep.Previous, rep.PreviousCommit, id); err != nil {
		return err
	}
	for i, st := range rep.Steps {
		if _, err := tx.Exec(`INSERT INTO release_steps(release_id, position, name, outcome, log, rescue, started_at, ended_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			id, i+1, st.Name, st.Outcome, st.Log, st.Rescue, st.StartedAt, st.EndedAt); err != nil {
			return err
		}
	}
	return nil
}

// acceptRelease applies a release report, success or failure. A release
// is never tried again by itself: a failure makes the task failed.
func acceptRelease(tx *sql.Tx, task Task, runID int64, rep *Report, who, now string) error {
	if err := saveReleaseResult(tx, task.ID, rep, now); err != nil {
		return err
	}
	to := TaskDone
	if rep.Outcome != OutcomeSuccess {
		to = TaskFailed
	}
	return setTaskState(tx, task.ID, TaskRunning, to, who, fmt.Sprintf("run %d: %s", runID, rep.Outcome), now)
}
