package store

import (
	"database/sql"
	"fmt"
	"strings"
)

// Test results (RQ-14 to RQ-16).
const (
	ResultPass    = "pass"
	ResultFail    = "fail"
	ResultBlocked = "blocked"
)

// TestResult is one kept result of a test.
type TestResult struct {
	ID         int64
	TestNumber int64
	Version    int // the requirement version it was given for
	Commit     string
	Result     string
	Note       string
	At         string
	Who        string
}

// RecordHumanResult keeps the human's result for a test they perform
// (RQ-15): pass, or fail with a note, for the approved version, at the
// last merge commit the hub knows of (RQ-16). Workers have no way to call
// it. It is refused before the requirement's epics are all done, as such
// a result could never be current.
func (s *Store) RecordHumanResult(projectID, reqNumber, testNumber int64, result, note, who string) error {
	note = strings.TrimSpace(note)
	switch {
	case result != ResultPass && result != ResultFail:
		return &ValidationError{Problems: []string{"a result is pass or fail"}}
	case result == ResultFail && note == "":
		return &ValidationError{Problems: []string{"say what failed in the note"}}
	}
	return s.write(func(tx *sql.Tx) error {
		rs, err := loadRequirements(tx, projectID, reqNumber)
		if err != nil {
			return err
		}
		if len(rs) == 0 {
			return ErrNotFound
		}
		r := rs[0]
		if r.Approved == nil {
			return conflict(fmt.Sprintf("R%d has no approved version to test", r.Number))
		}
		var test *Test
		for i := range r.Approved.Tests {
			if r.Approved.Tests[i].Number == testNumber {
				test = &r.Approved.Tests[i]
			}
		}
		switch {
		case test == nil:
			return conflict(fmt.Sprintf("T%d is not a test of R%d's approved version", testNumber, r.Number))
		case test.Automatic:
			return conflict(fmt.Sprintf("T%d is automatic; only a test run gives its result", testNumber))
		case r.Progress == ProgressUncovered || r.Progress == ProgressInWork:
			return conflict(fmt.Sprintf("R%d is %s: results count once its epics are done", r.Number, r.Progress))
		}
		commit, err := lastMergeCommit(tx, projectID)
		if err != nil {
			return err
		}
		_, err = tx.Exec(`INSERT INTO test_results(test_id, version_id, commit_sha, result, note, at, who) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			test.ID, r.Approved.ID, commit, result, note, ts(s.Now()), who)
		return err
	})
}

// lastMergeCommit is the newest base branch commit the hub knows of in
// the project: from a merge, a fix or a test run. "" if none.
func lastMergeCommit(q querier, projectID int64) (string, error) {
	var c string
	err := q.QueryRow(`SELECT r.commit_sha FROM runs r JOIN tasks t ON t.id = r.task_id
		WHERE t.project_id = ? AND t.kind IN ('merge', 'fix', 'test') AND r.outcome = 'success' AND r.commit_sha <> '' AND r.review = ''
		ORDER BY r.ended_at DESC, r.id DESC LIMIT 1`, projectID).Scan(&c)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return c, err
}

// TestResults returns every result kept for a requirement's tests, newest
// first (RQ-16).
func (s *Store) TestResults(requirementID int64) ([]TestResult, error) {
	rows, err := s.db.Query(`SELECT r.id, t.number, v.version, r.commit_sha, r.result, r.note, r.at, r.who
		FROM test_results r JOIN tests t ON t.id = r.test_id JOIN requirement_versions v ON v.id = r.version_id
		WHERE t.requirement_id = ? ORDER BY r.at DESC, r.id DESC`, requirementID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TestResult
	for rows.Next() {
		var r TestResult
		if err := rows.Scan(&r.ID, &r.TestNumber, &r.Version, &r.Commit, &r.Result, &r.Note, &r.At, &r.Who); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// loadCurrentResults sets each approved test's current result: its newest
// result for the approved version, given after the requirement's last
// live epic became done.
func loadCurrentResults(q querier, reqs []Requirement) error {
	for i := range reqs {
		r := &reqs[i]
		if r.Approved == nil || len(r.Approved.Tests) == 0 {
			continue
		}
		since := ""
		for _, e := range r.Epics {
			if e.VersionID == r.Approved.ID && e.State == EpicDone && e.DoneAt > since {
				since = e.DoneAt
			}
		}
		if since == "" {
			continue
		}
		rows, err := q.Query(`SELECT r.id, t.number, r.commit_sha, r.result, r.note, r.at, r.who
			FROM test_results r JOIN tests t ON t.id = r.test_id
			WHERE t.requirement_id = ? AND r.version_id = ? AND r.at >= ? ORDER BY r.at, r.id`, r.ID, r.Approved.ID, since)
		if err != nil {
			return err
		}
		newest := map[int64]TestResult{}
		for rows.Next() {
			res := TestResult{Version: r.Approved.Version}
			if err := rows.Scan(&res.ID, &res.TestNumber, &res.Commit, &res.Result, &res.Note, &res.At, &res.Who); err != nil {
				rows.Close()
				return err
			}
			newest[res.TestNumber] = res
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for j := range r.Approved.Tests {
			if res, ok := newest[r.Approved.Tests[j].Number]; ok {
				r.Approved.Tests[j].Current = &res
			}
		}
	}
	return nil
}

// HumanTestNeed is a human test without a current result on a built
// requirement (RQ-19).
type HumanTestNeed struct {
	ProjectID   int64
	ProjectName string
	Requirement int64
	Title       string
	Test        Test
}

// HumanTestsNeedingYou lists them across all projects.
func (s *Store) HumanTestsNeedingYou() ([]HumanTestNeed, error) {
	projects, err := s.Projects()
	if err != nil {
		return nil, err
	}
	var out []HumanTestNeed
	for _, p := range projects {
		reqs, err := s.Requirements(p.ID)
		if err != nil {
			return nil, err
		}
		for _, r := range reqs {
			if r.Progress != ProgressBuilt {
				continue
			}
			for _, t := range r.Approved.Tests {
				if !t.Automatic && t.Current == nil {
					out = append(out, HumanTestNeed{ProjectID: p.ID, ProjectName: p.Name, Requirement: r.Number, Title: r.Approved.Title, Test: t})
				}
			}
		}
	}
	return out, nil
}
