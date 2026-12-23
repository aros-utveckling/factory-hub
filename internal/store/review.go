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
	Downgraded   bool   // it said blocking but gave no full proof
	Note         string // the later review's verdict note, for Fixed and Left
}

// maxReviewRounds is how many reviews an epic gets in a cycle (R6): a
// blocking finding in a round below it becomes a fix task.
const maxReviewRounds = 2

// FixAnswer is a fix task's answer to an earlier finding: the finding is
// wrong, and why (R6).
type FixAnswer struct {
	Finding int    `json:"finding"`
	Answer  string `json:"answer"`
}

// ReviewVerdict is a round 2 review's judgement of one blocking finding
// of the round before.
type ReviewVerdict struct {
	Finding int    `json:"finding"`
	Solved  bool   `json:"solved"`
	Note    string `json:"note"`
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
	// Round, EarlierFindings and FixAnswers: from round 2 on, the findings
	// of the round before and the fix task's answers to them.
	Round           int
	EarlierFindings []ReviewFinding
	FixAnswers      []FixAnswer
}

func (s *Store) reviewContext(task Task) (*ReviewContext, error) {
	e, err := s.Epic(task.EpicID)
	if err != nil {
		return nil, err
	}
	rc := &ReviewContext{Epic: e, Commit: task.ReviewCommit, Round: reviewRound(task), EarlierFindings: []ReviewFinding{}, FixAnswers: []FixAnswer{}}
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
	if rc.Round > 1 {
		earlier, err := earlierReviewRun(s.db, task)
		if err != nil {
			return nil, err
		}
		if earlier != 0 {
			if rc.EarlierFindings, err = reviewFindingsOf(s.db, earlier, false); err != nil {
				return nil, err
			}
			if rc.FixAnswers, err = fixAnswersFor(s.db, earlier); err != nil {
				return nil, err
			}
		}
	}
	return rc, nil
}

// reviewRound is the round a review task is for; tasks from before rounds
// existed count as round 1.
func reviewRound(task Task) int {
	if task.Round < 1 {
		return 1
	}
	return task.Round
}

// earlierReviewRun is the newest review run with a stored report in the
// task's epic and cycle, other than the task's own, or 0.
func earlierReviewRun(q querier, task Task) (int64, error) {
	var id sql.NullInt64
	err := q.QueryRow(`SELECT MAX(r.id) FROM runs r JOIN tasks t ON t.id = r.task_id
		WHERE t.epic_id = ? AND t.cycle = ? AND t.kind = 'review' AND t.id <> ?
		AND EXISTS (SELECT 1 FROM review_tried x WHERE x.run_id = r.id)`, task.EpicID, task.Cycle, task.ID).Scan(&id)
	return id.Int64, err
}

// reviewFindingsOf loads a review run's findings, or only its blocking ones.
func reviewFindingsOf(q querier, runID int64, blockingOnly bool) ([]ReviewFinding, error) {
	query := `SELECT run_id, number, severity, text, proof_command, proof_result, downgraded FROM review_findings WHERE run_id = ?`
	if blockingOnly {
		query += ` AND severity = 'blocking'`
	}
	rows, err := q.Query(query+` ORDER BY number`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ReviewFinding{}
	for rows.Next() {
		var f ReviewFinding
		if err := rows.Scan(&f.RunID, &f.Number, &f.Severity, &f.Text, &f.ProofCommand, &f.ProofResult, &f.Downgraded); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// fixAnswersFor lists the answers of the fix task that holds the findings
// of a review run.
func fixAnswersFor(q querier, reviewRunID int64) ([]FixAnswer, error) {
	rows, err := q.Query(`SELECT a.finding, a.answer FROM fix_answers a JOIN tasks t ON t.id = a.task_id
		WHERE t.fixes_run = ? ORDER BY a.finding`, reviewRunID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []FixAnswer{}
	for rows.Next() {
		var a FixAnswer
		if err := rows.Scan(&a.Finding, &a.Answer); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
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
	p = append(p, checkScreenshotFields(rep)...)
	for i := range rep.ReviewVerdicts {
		rep.ReviewVerdicts[i].Note = strings.TrimSpace(rep.ReviewVerdicts[i].Note)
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
	problems := checkAskNotes(paths, rep.AskFileNotes)
	earlier, err := earlierReviewRun(tx, task)
	if err != nil {
		return nil, err
	}
	vp, err := checkVerdicts(tx, task, earlier, rep.ReviewVerdicts)
	if err != nil {
		return nil, err
	}
	sp, err := checkScreenshotImages(tx, runID, rep.Screenshots)
	if err != nil {
		return nil, err
	}
	problems = append(problems, sp...)
	if problems = append(problems, vp...); len(problems) > 0 {
		return problems, nil
	}
	return nil, storeReview(tx, task, runID, rep, who, now)
}

// checkVerdicts wants, in round 2, one verdict for each blocking finding
// of the round before, and in round 1 none.
func checkVerdicts(q querier, task Task, earlier int64, verdicts []ReviewVerdict) ([]string, error) {
	var p []string
	if reviewRound(task) < 2 || earlier == 0 {
		if len(verdicts) > 0 {
			p = append(p, "review_verdicts: a round 1 review has no earlier findings to judge")
		}
		return p, nil
	}
	blocking, err := reviewFindingsOf(q, earlier, true)
	if err != nil {
		return nil, err
	}
	want := map[int]bool{}
	for _, f := range blocking {
		want[f.Number] = true
	}
	have := map[int]bool{}
	for _, v := range verdicts {
		switch {
		case !want[v.Finding]:
			p = append(p, fmt.Sprintf("review_verdicts: finding %d is not a blocking finding of the round before", v.Finding))
		case have[v.Finding]:
			p = append(p, fmt.Sprintf("review_verdicts: finding %d is judged twice", v.Finding))
		}
		have[v.Finding] = true
	}
	for _, f := range blocking {
		if !have[f.Number] {
			p = append(p, fmt.Sprintf("review_verdicts: no verdict for blocking finding %d of the round before", f.Number))
		}
	}
	return p, nil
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
	if err := storeScreenshots(tx, runID, rep); err != nil {
		return err
	}
	for _, v := range rep.ReviewVerdicts {
		if _, err := tx.Exec(`INSERT INTO review_verdicts(run_id, finding, solved, note) VALUES (?, ?, ?, ?)`, runID, v.Finding, v.Solved, clipText(v.Note, 20000)); err != nil {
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
	if reviewRound(task) < maxReviewRounds {
		blocking, err := reviewFindingsOf(tx, runID, true)
		if err != nil {
			return err
		}
		if len(blocking) > 0 {
			return createFixTask(tx, e, task, runID, blocking, now)
		}
	}
	if err := setEpicState(tx, e, EpicReview, ServerActor, fmt.Sprintf("reviewed by run %d", runID), now, EpicActive, EpicPaused); err != nil {
		return err
	}
	_, err = tx.Exec(`UPDATE epics SET not_reviewed = '' WHERE id = ?`, e.ID)
	return err
}

// createFixTask makes the one build task that holds a review's blocking
// findings (R6). The epic stays active, or paused if it was.
func createFixTask(tx *sql.Tx, e Epic, review Task, runID int64, blocking []ReviewFinding, now string) error {
	if e.State != EpicActive && e.State != EpicPaused {
		return conflict(fmt.Sprintf("epic E%d is %s and cannot get a fix task", e.Number, e.State))
	}
	round := reviewRound(review)
	var b strings.Builder
	b.WriteString("The review of this epic found these blocking problems. Fix each one, or answer in finding_answers that it is wrong, and why.\n")
	for _, f := range blocking {
		fmt.Fprintf(&b, "\nFinding %d: %s\nProof command: %s\nProof result: %s\n", f.Number, f.Text, f.ProofCommand, f.ProofResult)
	}
	id, err := insertTask(tx, Task{Kind: KindBuild, ProjectID: e.ProjectID, EpicID: e.ID, Cycle: e.Cycle, Priority: 4,
		Title:    fmt.Sprintf("Fix review findings (round %d)", round),
		Brief:    strings.TrimSpace(b.String()),
		Criteria: "Each finding listed in the brief is fixed, or answered in finding_answers as wrong, with a reason."}, TaskReady, ServerActor, now)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE tasks SET fixes_run = ? WHERE id = ?`, runID, id); err != nil {
		return err
	}
	_, err = tx.Exec(`UPDATE epics SET not_reviewed = '' WHERE id = ?`, e.ID)
	return err
}

// fixFindings returns the blocking findings a fix task holds, or none for
// any other task.
func fixFindings(q querier, taskID int64) ([]ReviewFinding, error) {
	var run sql.NullInt64
	if err := q.QueryRow(`SELECT fixes_run FROM tasks WHERE id = ?`, taskID).Scan(&run); err != nil {
		return nil, err
	}
	if !run.Valid {
		return nil, nil
	}
	return reviewFindingsOf(q, run.Int64, true)
}

// checkFindingAnswers lists what is wrong with a build report's answers to
// findings: only a fix task may send them, each naming one of its findings.
func checkFindingAnswers(tx *sql.Tx, task Task, answers []FixAnswer) ([]string, error) {
	if len(answers) == 0 {
		return nil, nil
	}
	var fixes sql.NullInt64
	if err := tx.QueryRow(`SELECT fixes_run FROM tasks WHERE id = ?`, task.ID).Scan(&fixes); err != nil {
		return nil, err
	}
	if !fixes.Valid {
		return []string{"finding_answers: this task holds no review findings"}, nil
	}
	findings, err := fixFindings(tx, task.ID)
	if err != nil {
		return nil, err
	}
	known := map[int]bool{}
	for _, f := range findings {
		known[f.Number] = true
	}
	var p []string
	seen := map[int]bool{}
	for _, a := range answers {
		switch {
		case !known[a.Finding]:
			p = append(p, fmt.Sprintf("finding_answers: finding %d is not one of this task's findings", a.Finding))
		case seen[a.Finding]:
			p = append(p, fmt.Sprintf("finding_answers: finding %d is answered twice", a.Finding))
		case strings.TrimSpace(a.Answer) == "":
			p = append(p, fmt.Sprintf("finding_answers: the answer to finding %d is empty", a.Finding))
		}
		seen[a.Finding] = true
	}
	return p, nil
}

// ReviewReport is the newest review of an epic, for its page.
type ReviewReport struct {
	RunID int64
	Round int
	// Fixed is the earlier blocking findings judged solved; Left those
	// judged not solved plus this round's blocking findings. Note is the
	// verdict's note.
	Fixed       []ReviewFinding
	Left        []ReviewFinding
	Commit      string // the commit that was reviewed
	Parts       []ReviewPartText
	AskNotes    map[string]string // ask file path -> explanation
	Tried       []ReviewTriedArea
	Findings    []ReviewFinding
	NotReviewed string // why the epic skipped the review, or ""
	// Screenshots are the review's pictures in order; NoScreenshots is the
	// reason there are none. Both are empty for a review from before E16.
	Screenshots   []ReviewShot
	NoScreenshots string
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
	if err := s.db.QueryRow(`SELECT t.review_commit, t.round FROM runs r JOIN tasks t ON t.id = r.task_id WHERE r.id = ?`, rr.RunID).Scan(&rr.Commit, &rr.Round); err != nil {
		return rr, err
	}
	if rr.Round < 1 {
		rr.Round = 1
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
	if err := frows.Err(); err != nil {
		return rr, err
	}
	frows.Close()
	if rr.Screenshots, rr.NoScreenshots, err = s.reviewScreenshots(rr.RunID); err != nil {
		return rr, err
	}
	return rr, s.fixedAndLeft(&rr)
}

// fixedAndLeft fills Fixed and Left from the verdicts on the round before.
func (s *Store) fixedAndLeft(rr *ReviewReport) error {
	rr.Fixed, rr.Left = []ReviewFinding{}, []ReviewFinding{}
	var earlier sql.NullInt64
	if err := s.db.QueryRow(`SELECT MAX(r.id) FROM runs r JOIN tasks t ON t.id = r.task_id
		JOIN tasks me ON me.id = (SELECT task_id FROM runs WHERE id = ?)
		WHERE t.epic_id = me.epic_id AND t.cycle = me.cycle AND t.kind = 'review' AND r.id < ?
		AND EXISTS (SELECT 1 FROM review_tried x WHERE x.run_id = r.id)`, rr.RunID, rr.RunID).Scan(&earlier); err != nil {
		return err
	}
	if earlier.Valid && rr.Round > 1 {
		blocking, err := reviewFindingsOf(s.db, earlier.Int64, true)
		if err != nil {
			return err
		}
		for _, f := range blocking {
			var solved bool
			err := s.db.QueryRow(`SELECT solved, note FROM review_verdicts WHERE run_id = ? AND finding = ?`, rr.RunID, f.Number).Scan(&solved, &f.Note)
			if err != nil && err != sql.ErrNoRows {
				return err
			}
			if err == nil && solved {
				rr.Fixed = append(rr.Fixed, f)
			} else {
				rr.Left = append(rr.Left, f)
			}
		}
	}
	for _, f := range rr.Findings {
		if f.Severity == SeverityBlocking {
			rr.Left = append(rr.Left, f)
		}
	}
	return nil
}
