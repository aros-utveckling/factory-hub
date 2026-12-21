package store

import (
	"database/sql"
	"fmt"
	"strings"
)

// ReviewArea is one of the six areas a review tries to break the work in
// (R5). Key is the field of the report's `tried`; Words says it for people.
type ReviewArea struct {
	Key   string
	Words string
}

// ReviewAreas lists the six areas in report order.
var ReviewAreas = []ReviewArea{
	{"untested_cases", "cases the tests don't cover"},
	{"false_passes", "results that say pass when they shouldn't"},
	{"weakened_tests", "weakened tests"},
	{"broken_rules", "broken rules from reqs/"},
	{"outside_changes", "changes outside the epic"},
	{"upgrade", "upgrading from the previous version"},
}

// ReviewPart is one of the six parts of the reviewer's summary (R7). Key
// is the field of the report; Words says it for people.
type ReviewPart struct {
	Key   string
	Words string
}

// ReviewParts lists the six parts in page order. "tried" is the six areas.
var ReviewParts = []ReviewPart{
	{"changes", "what this epic changes for you"},
	{"tried", "what the reviewer tried"},
	{"found", "what it found"},
	{"fixed", "what was fixed in earlier rounds"},
	{"left", "what is left"},
	{"check_yourself", "what to check yourself"},
}

// ReviewAskNote is the explanation of one changed ask file.
type ReviewAskNote struct {
	Path        string `json:"path"`
	Explanation string `json:"explanation"`
}

// ReviewTried is what a review report says it tried in each area.
type ReviewTried struct {
	UntestedCases  string `json:"untested_cases"`
	FalsePasses    string `json:"false_passes"`
	WeakenedTests  string `json:"weakened_tests"`
	BrokenRules    string `json:"broken_rules"`
	OutsideChanges string `json:"outside_changes"`
	Upgrade        string `json:"upgrade"`
}

func (t *ReviewTried) fields() []*string {
	return []*string{&t.UntestedCases, &t.FalsePasses, &t.WeakenedTests, &t.BrokenRules, &t.OutsideChanges, &t.Upgrade}
}

// ReviewProof is what a finding's author ran and what happened.
type ReviewProof struct {
	Command string `json:"command"`
	Result  string `json:"result"`
}

// ReviewFindingInput is one finding of a review report.
type ReviewFindingInput struct {
	Severity string       `json:"severity"` // blocking or minor
	Text     string       `json:"text"`
	Proof    *ReviewProof `json:"proof,omitempty"`
}

// Finding severities.
const (
	SeverityBlocking = "blocking"
	SeverityMinor    = "minor"
)

// ReviewTask is a build task as a review claim shows it: its text, with no
// word of what the builders said about their own work.
type ReviewTask struct {
	ID       int64
	Title    string
	Brief    string
	Criteria string
	Tests    string
	State    string
}

// ReviewFinding is a stored finding.
type ReviewFinding struct {
	RunID        int64
	Number       int
	Severity     string
	Text         string
	ProofCommand string
	ProofResult  string
	Downgraded   bool // it said blocking but gave no full proof
}

// FixAnswer is a fix task's answer to an earlier finding (filled by E5).
type FixAnswer struct {
	Finding int
	Answer  string
}

// ReviewContext is the extra content of a review claim (R3).
type ReviewContext struct {
	Epic         Epic
	Requirements []Requirement
	Tasks        []ReviewTask
	Commit       string
	BaseBranch   string
	TestCommand  string
	AskFiles     []string // the ask files the reviewed commit changes
	// EarlierFindings and FixAnswers are empty until a review follows a fix.
	EarlierFindings []ReviewFinding
	FixAnswers      []FixAnswer
}

func (s *Store) reviewContext(task Task) (*ReviewContext, error) {
	e, err := s.Epic(task.EpicID)
	if err != nil {
		return nil, err
	}
	rc := &ReviewContext{Epic: e, Commit: task.ReviewCommit, EarlierFindings: []ReviewFinding{}, FixAnswers: []FixAnswer{}}
	if rc.Requirements, err = epicRequirementVersions(s.db, e); err != nil {
		return nil, err
	}
	builds, err := queryTasks(s.db, `SELECT `+taskCols+` FROM tasks WHERE epic_id = ? AND kind = 'build' AND state <> 'cancelled' ORDER BY id`, e.ID)
	if err != nil {
		return nil, err
	}
	for _, b := range builds {
		rc.Tasks = append(rc.Tasks, ReviewTask{ID: b.ID, Title: b.Title, Brief: b.Brief, Criteria: b.Criteria, Tests: b.Tests, State: b.State})
	}
	p, err := s.Project(task.ProjectID)
	if err != nil {
		return nil, err
	}
	rc.BaseBranch, rc.TestCommand = p.BaseBranch, p.TestCommand
	if rc.AskFiles, err = reviewAskPaths(s.db, task); err != nil {
		return nil, err
	}
	return rc, nil
}

// reviewAskPaths lists the ask files of the build run whose commit the
// review task is for, in path order.
func reviewAskPaths(q querier, task Task) ([]string, error) {
	out := []string{}
	var id int64
	err := q.QueryRow(`SELECT r.id FROM runs r JOIN tasks t ON t.id = r.task_id
		WHERE t.epic_id = ? AND r.outcome = 'success' AND r.commit_sha = ?
		AND (t.kind = 'build' OR (t.kind = 'merge' AND r.review <> ''))
		ORDER BY r.ended_at DESC, r.id DESC LIMIT 1`, task.EpicID, task.ReviewCommit).Scan(&id)
	if err == sql.ErrNoRows {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	files, err := askFilesOf(q, id)
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		out = append(out, f.Path)
	}
	return out, nil
}

// checkReviewFields lists what is wrong with a review report's own fields
// (R5): every area must say what was tried.
func checkReviewFields(rep *Report) []string {
	var p []string
	if rep.Outcome != OutcomeSuccess {
		return nil // a failure carries none; checkReport's has-map says so
	}
	if rep.Tried == nil {
		p = append(p, "tried: a review report says what it tried in each of the six areas")
	} else {
		for i, f := range rep.Tried.fields() {
			*f = strings.TrimSpace(*f)
			if *f == "" {
				a := ReviewAreas[i]
				p = append(p, fmt.Sprintf("tried: nothing said for %s (%s)", a.Words, a.Key))
			}
		}
	}
	for _, t := range []struct {
		key, words string
		v          *string
	}{{"changes", ReviewParts[0].Words, &rep.Changes}, {"found", ReviewParts[2].Words, &rep.Found}, {"fixed", ReviewParts[3].Words, &rep.Fixed},
		{"left", ReviewParts[4].Words, &rep.Left}, {"check_yourself", ReviewParts[5].Words, &rep.CheckYourself}} {
		*t.v = strings.TrimSpace(*t.v)
		if *t.v == "" {
			p = append(p, fmt.Sprintf("%s: nothing said for %s", t.key, t.words))
		}
	}
	for i := range rep.ReviewFindings {
		f := &rep.ReviewFindings[i]
		f.Severity, f.Text = strings.TrimSpace(f.Severity), strings.TrimSpace(f.Text)
		if f.Severity != SeverityBlocking && f.Severity != SeverityMinor {
			p = append(p, fmt.Sprintf("review_findings %d: severity must be \"blocking\" or \"minor\"", i+1))
		}
		if f.Text == "" {
			p = append(p, fmt.Sprintf("review_findings %d: text is empty", i+1))
		}
		if f.Proof != nil {
			f.Proof.Command, f.Proof.Result = strings.TrimSpace(f.Proof.Command), strings.TrimSpace(f.Proof.Result)
		}
	}
	return p
}

// acceptReview keeps a review's tried areas and findings, marks the task
// done and sends the epic to the human's review (R3, R5). A blocking
// finding without both parts of its proof is kept as minor.
func acceptReview(tx *sql.Tx, task Task, runID int64, rep *Report, who, now string) ([]string, error) {
	paths, err := reviewAskPaths(tx, task)
	if err != nil {
		return nil, err
	}
	if problems := checkAskNotes(paths, rep.AskFileNotes); len(problems) > 0 {
		return problems, nil
	}
	return nil, storeReview(tx, task, runID, rep, who, now)
}

// checkAskNotes wants one non-empty explanation for each changed ask file
// and none for any other path.
func checkAskNotes(paths []string, notes []ReviewAskNote) []string {
	var p []string
	want := map[string]bool{}
	for _, path := range paths {
		want[path] = true
	}
	have := map[string]bool{}
	for i := range notes {
		n := &notes[i]
		n.Path, n.Explanation = strings.TrimSpace(n.Path), strings.TrimSpace(n.Explanation)
		switch {
		case !want[n.Path]:
			p = append(p, fmt.Sprintf("ask_file_notes: %s is not an ask file this epic changed", n.Path))
		case have[n.Path]:
			p = append(p, fmt.Sprintf("ask_file_notes: %s is explained twice", n.Path))
		case n.Explanation == "":
			p = append(p, fmt.Sprintf("ask_file_notes: the explanation for %s is empty", n.Path))
		}
		have[n.Path] = true
	}
	for _, path := range paths {
		if !have[path] {
			p = append(p, fmt.Sprintf("ask_file_notes: no explanation for %s", path))
		}
	}
	return p
}

func storeReview(tx *sql.Tx, task Task, runID int64, rep *Report, who, now string) error {
	for _, pt := range []struct{ k, v string }{{"changes", rep.Changes}, {"found", rep.Found}, {"fixed", rep.Fixed}, {"left", rep.Left}, {"check_yourself", rep.CheckYourself}} {
		if _, err := tx.Exec(`INSERT INTO review_parts(run_id, part, text) VALUES (?, ?, ?)`, runID, pt.k, clipText(pt.v, 20000)); err != nil {
			return err
		}
	}
	for _, n := range rep.AskFileNotes {
		if _, err := tx.Exec(`INSERT INTO review_ask_notes(run_id, path, explanation) VALUES (?, ?, ?)`, runID, n.Path, clipText(n.Explanation, 20000)); err != nil {
			return err
		}
	}
	for i, f := range rep.Tried.fields() {
		if _, err := tx.Exec(`INSERT INTO review_tried(run_id, area, text) VALUES (?, ?, ?)`, runID, ReviewAreas[i].Key, *f); err != nil {
			return err
		}
	}
	for i, f := range rep.ReviewFindings {
		var cmd, res string
		if f.Proof != nil {
			cmd, res = clipText(f.Proof.Command, 4000), clipText(f.Proof.Result, 20000)
		}
		sev, down := f.Severity, false
		if sev == SeverityBlocking && (cmd == "" || res == "") {
			sev, down = SeverityMinor, true
		}
		if _, err := tx.Exec(`INSERT INTO review_findings(run_id, number, severity, text, proof_command, proof_result, downgraded) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			runID, i+1, sev, f.Text, cmd, res, down); err != nil {
			return err
		}
	}
	if err := setTaskState(tx, task.ID, TaskRunning, TaskDone, who, fmt.Sprintf("run %d succeeded", runID), now); err != nil {
		return err
	}
	e, err := epicByID(tx, task.EpicID)
	if err != nil {
		return err
	}
	// E5 changes this: blocking findings will send the epic to a fix.
	if err := setEpicState(tx, e, EpicReview, ServerActor, fmt.Sprintf("reviewed by run %d", runID), now, EpicActive, EpicPaused); err != nil {
		return err
	}
	_, err = tx.Exec(`UPDATE epics SET not_reviewed = '' WHERE id = ?`, e.ID)
	return err
}

// ReviewReport is the newest review of an epic, for its page.
type ReviewReport struct {
	RunID       int64
	Commit      string // the commit that was reviewed
	Parts       []ReviewPartText
	AskNotes    map[string]string // ask file path -> explanation
	Tried       []ReviewTriedArea
	Findings    []ReviewFinding
	NotReviewed string // why the epic skipped the review, or ""
}

// ReviewPartText is one part of the summary with its text. For "tried"
// the text is empty: the page shows Tried.
type ReviewPartText struct {
	Key, Words, Text string
}

// ReviewTriedArea is one area with what was tried.
type ReviewTriedArea struct {
	Key, Words, Text string
}

// EpicReview returns the epic's newest review run's areas and findings,
// and why it was not reviewed, if so.
func (s *Store) EpicReview(epicID int64) (ReviewReport, error) {
	var rr ReviewReport
	if err := s.db.QueryRow(`SELECT not_reviewed FROM epics WHERE id = ?`, epicID).Scan(&rr.NotReviewed); err != nil {
		if err == sql.ErrNoRows {
			return rr, ErrNotFound
		}
		return rr, err
	}
	var id sql.NullInt64
	if err := s.db.QueryRow(`SELECT MAX(r.id) FROM runs r JOIN tasks t ON t.id = r.task_id
		WHERE t.epic_id = ? AND t.kind = 'review' AND EXISTS (SELECT 1 FROM review_tried x WHERE x.run_id = r.id)`, epicID).Scan(&id); err != nil {
		return rr, err
	}
	if !id.Valid {
		return rr, nil
	}
	rr.RunID = id.Int64
	if err := s.db.QueryRow(`SELECT t.review_commit FROM runs r JOIN tasks t ON t.id = r.task_id WHERE r.id = ?`, rr.RunID).Scan(&rr.Commit); err != nil {
		return rr, err
	}
	parts := map[string]string{}
	prows, err := s.db.Query(`SELECT part, text FROM review_parts WHERE run_id = ?`, rr.RunID)
	if err != nil {
		return rr, err
	}
	for prows.Next() {
		var k, t string
		if err := prows.Scan(&k, &t); err != nil {
			prows.Close()
			return rr, err
		}
		parts[k] = t
	}
	prows.Close()
	for _, p := range ReviewParts {
		rr.Parts = append(rr.Parts, ReviewPartText{Key: p.Key, Words: p.Words, Text: parts[p.Key]})
	}
	rr.AskNotes = map[string]string{}
	nrows, err := s.db.Query(`SELECT path, explanation FROM review_ask_notes WHERE run_id = ?`, rr.RunID)
	if err != nil {
		return rr, err
	}
	for nrows.Next() {
		var k, t string
		if err := nrows.Scan(&k, &t); err != nil {
			nrows.Close()
			return rr, err
		}
		rr.AskNotes[k] = t
	}
	nrows.Close()
	texts := map[string]string{}
	rows, err := s.db.Query(`SELECT area, text FROM review_tried WHERE run_id = ?`, rr.RunID)
	if err != nil {
		return rr, err
	}
	for rows.Next() {
		var a, t string
		if err := rows.Scan(&a, &t); err != nil {
			rows.Close()
			return rr, err
		}
		texts[a] = t
	}
	rows.Close()
	for _, a := range ReviewAreas {
		rr.Tried = append(rr.Tried, ReviewTriedArea{Key: a.Key, Words: a.Words, Text: texts[a.Key]})
	}
	frows, err := s.db.Query(`SELECT run_id, number, severity, text, proof_command, proof_result, downgraded FROM review_findings WHERE run_id = ? ORDER BY number`, rr.RunID)
	if err != nil {
		return rr, err
	}
	defer frows.Close()
	for frows.Next() {
		var f ReviewFinding
		if err := frows.Scan(&f.RunID, &f.Number, &f.Severity, &f.Text, &f.ProofCommand, &f.ProofResult, &f.Downgraded); err != nil {
			return rr, err
		}
		rr.Findings = append(rr.Findings, f)
	}
	return rr, frows.Err()
}
