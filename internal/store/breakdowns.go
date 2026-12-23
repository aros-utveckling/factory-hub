package store

import (
	"database/sql"
	"fmt"
	"sort"
	"strings"
)

// Breakdown is one version of an epic's breakdown (TQ-42, TQ-54), with the
// findings its check raised, the answers its split gave to earlier
// findings, and its check's verdicts on earlier blocking findings.
type Breakdown struct {
	ID          int64
	EpicID      int64
	Version     int
	Cycle       int // the epic's cycle its split ran in (TQ-64)
	Round       int
	SplitTaskID int64
	Approach    string
	CreatedAt   string
	Drafts      []BreakdownDraft
	Answers     []FindingAnswer // answers this version's split gave
	Findings    []Finding       // findings the check of this version raised
	Verdicts    []FindingVerdict
	Checked     bool // its check is done
	Blocked     bool // its check had a blocking finding or an unsolved one
}

// BreakdownDraft is a drafted build task.
type BreakdownDraft struct {
	ID           int64
	Key          string
	Title        string
	Brief        string
	Criteria     string
	Tests        string
	Priority     int
	DependsOn    []string
	Capabilities []string
	TaskID       int64 // set once the build task exists
}

// Finding is a problem a check found (TQ-55). Draft is a draft key, or
// empty for the whole breakdown.
type Finding struct {
	ID       int64
	Number   int64
	Version  int // the breakdown version it is about
	Blocking bool
	Draft    string
	Text     string
}

// FindingAnswer is a split's answer to a finding (TQ-42).
type FindingAnswer struct {
	Finding int64 // finding number
	Answer  string
}

// FindingVerdict is a check's verdict on a blocking finding from the round
// before (TQ-55).
type FindingVerdict struct {
	Finding int64
	Solved  bool
	Note    string
}

// DraftInput is a drafted build task in a split report (TQ-2).
type DraftInput struct {
	Key          string   `json:"key"`
	Title        string   `json:"title"`
	Brief        string   `json:"brief"`
	Criteria     string   `json:"criteria"`
	Tests        string   `json:"tests,omitempty"`
	Priority     int      `json:"priority"`
	DependsOn    []string `json:"depends_on,omitempty"`
	Capabilities []string `json:"capabilities,omitempty"`
}

// AnswerInput answers one finding in a split report.
type AnswerInput struct {
	Finding int64  `json:"finding"`
	Answer  string `json:"answer"`
}

// FindingInput is one finding in a check report.
type FindingInput struct {
	Severity string `json:"severity"` // blocking or minor
	About    string `json:"about"`    // a draft key, or "breakdown"
	Text     string `json:"text"`
}

// VerdictInput says if a blocking finding from the round before is solved.
type VerdictInput struct {
	Finding int64  `json:"finding"`
	Solved  *bool  `json:"solved"`
	Note    string `json:"note,omitempty"`
}

// BreakdownContext is what a split or check claim adds (TQ-34).
type BreakdownContext struct {
	Epic         Epic
	Requirements []Requirement // each with only the version the epic links to
	Capabilities []string
	Feedback     []string   // from being sent back
	SendBacks    []SendBack // the same send backs with their images, oldest first
	EarlierTasks []EpicTaskOutcome
	Breakdowns   []Breakdown // oldest first
	Round        int
	// StartFrom is the branch to read: the epic branch once build work is
	// on it, as after a send back (TQ-64), else the base branch.
	StartFrom string
	// ToAnswer are the findings a split must answer. ToJudge are the
	// blocking findings from the round before that a check must judge.
	ToAnswer []Finding
	ToJudge  []Finding
	// Check only: the version to review and the project's checklist.
	Version   int
	Checklist string
}

// EpicTaskOutcome is an earlier split or check task and how it went.
type EpicTaskOutcome struct {
	TaskID    int64
	Kind      string
	Cycle     int
	Round     int
	State     string
	Summaries []string
}

// createEpicTask adds a split or check task to an epic, in the epic's
// current cycle.
func createEpicTask(tx *sql.Tx, kind string, e Epic, round int, breakdownID int64, who, now string) (int64, error) {
	state := TaskReady
	if kind == KindSplit {
		state = TaskWaiting // refreshReadiness frees it once its epics are done
	}
	t := Task{Kind: kind, ProjectID: e.ProjectID, EpicID: e.ID, Round: round, Cycle: e.Cycle, BreakdownID: breakdownID, Priority: 3}
	id, err := insertTask(tx, t, state, who, now)
	if isUniqueViolation(err) {
		return 0, conflict(fmt.Sprintf("epic E%d already has an open split or check task", e.Number))
	}
	return id, err
}

// Breakdowns returns an epic's breakdown versions, oldest first.
func (s *Store) Breakdowns(epicID int64) ([]Breakdown, error) { return loadBreakdowns(s.db, epicID) }

func loadBreakdowns(q querier, epicID int64) ([]Breakdown, error) {
	rows, err := q.Query(`SELECT b.id, b.epic_id, b.version, t.cycle, t.round, b.split_task_id, b.approach, b.created_at
		FROM breakdowns b JOIN tasks t ON t.id = b.split_task_id WHERE b.epic_id = ? ORDER BY b.version`, epicID)
	if err != nil {
		return nil, err
	}
	var out []Breakdown
	for rows.Next() {
		var b Breakdown
		if err := rows.Scan(&b.ID, &b.EpicID, &b.Version, &b.Cycle, &b.Round, &b.SplitTaskID, &b.Approach, &b.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, b)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		b := &out[i]
		if b.Drafts, err = loadDrafts(q, b.ID); err != nil {
			return nil, err
		}
		if b.Answers, err = loadAnswers(q, b.ID); err != nil {
			return nil, err
		}
		if b.Findings, err = queryFindings(q, `WHERE f.breakdown_id = ?`, b.ID); err != nil {
			return nil, err
		}
		var checkID int64
		err := q.QueryRow(`SELECT id FROM tasks WHERE kind = 'check' AND breakdown_id = ? AND state = 'done'`, b.ID).Scan(&checkID)
		if err != nil && err != sql.ErrNoRows {
			return nil, err
		}
		if checkID != 0 {
			b.Checked = true
			if b.Verdicts, err = loadVerdicts(q, checkID); err != nil {
				return nil, err
			}
			if b.Blocked, err = checkBlocked(q, checkID); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

func loadDrafts(q querier, breakdownID int64) ([]BreakdownDraft, error) {
	rows, err := q.Query(`SELECT id, key, title, brief, criteria, tests, priority, COALESCE(task_id, 0) FROM breakdown_drafts WHERE breakdown_id = ? ORDER BY id`, breakdownID)
	if err != nil {
		return nil, err
	}
	var out []BreakdownDraft
	byID := map[int64]int{}
	for rows.Next() {
		var d BreakdownDraft
		if err := rows.Scan(&d.ID, &d.Key, &d.Title, &d.Brief, &d.Criteria, &d.Tests, &d.Priority, &d.TaskID); err != nil {
			rows.Close()
			return nil, err
		}
		byID[d.ID] = len(out)
		out = append(out, d)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	drows, err := q.Query(`SELECT d.draft_id, o.key FROM draft_dependencies d JOIN breakdown_drafts o ON o.id = d.depends_on
		JOIN breakdown_drafts s ON s.id = d.draft_id WHERE s.breakdown_id = ? ORDER BY o.id`, breakdownID)
	if err != nil {
		return nil, err
	}
	for drows.Next() {
		var id int64
		var key string
		if err := drows.Scan(&id, &key); err != nil {
			drows.Close()
			return nil, err
		}
		out[byID[id]].DependsOn = append(out[byID[id]].DependsOn, key)
	}
	drows.Close()
	crows, err := q.Query(`SELECT c.draft_id, c.capability FROM draft_capabilities c JOIN breakdown_drafts s ON s.id = c.draft_id
		WHERE s.breakdown_id = ? ORDER BY c.capability`, breakdownID)
	if err != nil {
		return nil, err
	}
	defer crows.Close()
	for crows.Next() {
		var id int64
		var c string
		if err := crows.Scan(&id, &c); err != nil {
			return nil, err
		}
		out[byID[id]].Capabilities = append(out[byID[id]].Capabilities, c)
	}
	return out, crows.Err()
}

func loadAnswers(q querier, breakdownID int64) ([]FindingAnswer, error) {
	rows, err := q.Query(`SELECT f.number, a.answer FROM finding_answers a JOIN findings f ON f.id = a.finding_id
		WHERE a.breakdown_id = ? ORDER BY f.number`, breakdownID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FindingAnswer
	for rows.Next() {
		var a FindingAnswer
		if err := rows.Scan(&a.Finding, &a.Answer); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func loadVerdicts(q querier, checkTaskID int64) ([]FindingVerdict, error) {
	rows, err := q.Query(`SELECT f.number, v.solved, v.note FROM finding_verdicts v JOIN findings f ON f.id = v.finding_id
		WHERE v.check_task_id = ? ORDER BY f.number`, checkTaskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FindingVerdict
	for rows.Next() {
		var v FindingVerdict
		if err := rows.Scan(&v.Finding, &v.Solved, &v.Note); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func queryFindings(q querier, where string, args ...any) ([]Finding, error) {
	rows, err := q.Query(`SELECT f.id, f.number, b.version, f.blocking, f.draft_key, f.text FROM findings f
		JOIN breakdowns b ON b.id = f.breakdown_id `+where+` ORDER BY f.number`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Finding
	for rows.Next() {
		var f Finding
		if err := rows.Scan(&f.ID, &f.Number, &f.Version, &f.Blocking, &f.Draft, &f.Text); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// checkBlocked says if a done check found something blocking: a new
// blocking finding, or a blocking one from before that is not solved.
func checkBlocked(q querier, checkTaskID int64) (bool, error) {
	var blocked bool
	err := q.QueryRow(`SELECT EXISTS (SELECT 1 FROM findings WHERE check_task_id = ? AND blocking = 1)
		OR EXISTS (SELECT 1 FROM finding_verdicts WHERE check_task_id = ? AND solved = 0)`, checkTaskID, checkTaskID).Scan(&blocked)
	return blocked, err
}

// lastCheck returns the latest done check task of the epic's current
// cycle, or 0. Checks from before a send back do not count (TQ-64).
func lastCheck(q querier, e Epic) (Task, error) {
	t, err := scanTask(q.QueryRow(`SELECT `+taskCols+` FROM tasks WHERE epic_id = ? AND cycle = ? AND kind = 'check' AND state = 'done'
		ORDER BY round DESC, id DESC LIMIT 1`, e.ID, e.Cycle))
	if err == sql.ErrNoRows {
		return Task{}, nil
	}
	return t, err
}

// carriedFindings are the findings the check before the task's round, in
// the same cycle, gave: every new finding (for a split to answer), and
// the blocking ones from before it judged not solved, which count as
// blocking again (TQ-55). Round 1 of a cycle has none (TQ-64).
func carriedFindings(q querier, task Task) ([]Finding, error) {
	if task.Round <= 1 {
		return nil, nil
	}
	var checkID int64
	err := q.QueryRow(`SELECT id FROM tasks WHERE epic_id = ? AND cycle = ? AND kind = 'check' AND round = ? AND state = 'done'
		ORDER BY id DESC LIMIT 1`, task.EpicID, task.Cycle, task.Round-1).Scan(&checkID)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	fs, err := queryFindings(q, `WHERE f.check_task_id = ? OR f.id IN (SELECT finding_id FROM finding_verdicts WHERE check_task_id = ? AND solved = 0)`, checkID, checkID)
	if err != nil {
		return nil, err
	}
	for i := range fs {
		var fromCheck int64
		q.QueryRow(`SELECT check_task_id FROM findings WHERE id = ?`, fs[i].ID).Scan(&fromCheck)
		if fromCheck != checkID {
			fs[i].Blocking = true // not solved: blocking again
		}
	}
	return fs, nil
}

func blockingOnly(fs []Finding) []Finding {
	var out []Finding
	for _, f := range fs {
		if f.Blocking {
			out = append(out, f)
		}
	}
	return out
}

// atRoundLimit says if the epic's last check blocked in its last allowed
// round, so no split task follows (TQ-57).
func atRoundLimit(q querier, e Epic) (bool, error) {
	if e.State != EpicApproved {
		return false, nil
	}
	var open bool
	if err := q.QueryRow(`SELECT EXISTS (SELECT 1 FROM tasks WHERE epic_id = ? AND kind IN ('split', 'check') AND state NOT IN ('done', 'cancelled'))`, e.ID).Scan(&open); err != nil || open {
		return false, err
	}
	c, err := lastCheck(q, e)
	if err != nil || c.ID == 0 || c.Round < e.RoundsAllowed {
		return false, err
	}
	return checkBlocked(q, c.ID)
}

// breakdownContext assembles a split or check claim's content.
func (s *Store) breakdownContext(task Task) (*BreakdownContext, error) {
	e, err := s.Epic(task.EpicID)
	if err != nil {
		return nil, err
	}
	bc := &BreakdownContext{Epic: e, Round: task.Round}
	if bc.Requirements, err = epicRequirementVersions(s.db, e); err != nil {
		return nil, err
	}
	if bc.Capabilities, err = s.Capabilities(); err != nil {
		return nil, err
	}
	events, err := s.EpicEvents(e.ID)
	if err != nil {
		return nil, err
	}
	for _, ev := range events {
		if (ev.From == EpicReview || ev.From == EpicAccepted) && ev.To == EpicApproved && ev.Note != "" {
			bc.Feedback = append(bc.Feedback, ev.Note)
		}
	}
	if bc.SendBacks, err = s.EpicSendBacks(e.ID); err != nil {
		return nil, err
	}
	bc.StartFrom = e.Branch
	var built bool
	if err := s.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM runs r JOIN tasks t ON t.id = r.task_id
		WHERE t.epic_id = ? AND t.kind = 'build' AND r.outcome = 'success' AND r.commit_sha <> '')`, e.ID).Scan(&built); err != nil {
		return nil, err
	}
	if !built {
		p, err := s.Project(task.ProjectID)
		if err != nil {
			return nil, err
		}
		bc.StartFrom = p.BaseBranch
	}
	tasks, err := queryTasks(s.db, `SELECT `+taskCols+` FROM tasks WHERE epic_id = ? AND kind IN ('split', 'check') AND id <> ? ORDER BY id`, e.ID, task.ID)
	if err != nil {
		return nil, err
	}
	for _, t := range tasks {
		o := EpicTaskOutcome{TaskID: t.ID, Kind: t.Kind, Cycle: t.Cycle, Round: t.Round, State: t.State}
		runs, err := s.Runs(t.ID)
		if err != nil {
			return nil, err
		}
		for _, r := range runs {
			if r.Summary != "" {
				o.Summaries = append(o.Summaries, r.Summary)
			}
		}
		bc.EarlierTasks = append(bc.EarlierTasks, o)
	}
	if bc.Breakdowns, err = s.Breakdowns(e.ID); err != nil {
		return nil, err
	}
	carried, err := carriedFindings(s.db, task)
	if err != nil {
		return nil, err
	}
	if task.Kind == KindSplit {
		bc.ToAnswer = carried
	} else {
		bc.ToJudge = blockingOnly(carried)
		p, err := s.Project(task.ProjectID)
		if err != nil {
			return nil, err
		}
		bc.Checklist = p.BreakdownChecklist
		for _, b := range bc.Breakdowns {
			if b.ID == task.BreakdownID {
				bc.Version = b.Version
			}
		}
	}
	return bc, nil
}

// epicRequirementVersions returns the epic's requirements, each holding
// only the version the epic links to.
func epicRequirementVersions(q querier, e Epic) ([]Requirement, error) {
	all, err := loadRequirements(q, e.ProjectID, 0)
	if err != nil {
		return nil, err
	}
	want := map[int64]int64{}
	for _, r := range e.Requirements {
		want[r.RequirementID] = r.VersionID
	}
	var out []Requirement
	for _, r := range all {
		vid, ok := want[r.ID]
		if !ok {
			continue
		}
		for _, v := range r.Versions {
			if v.ID == vid {
				r.Versions = []Version{v}
				out = append(out, r)
				break
			}
		}
	}
	return out, nil
}

// checkDrafts lists what TQ-2, TQ-4, TQ-32 and TQ-38 find wrong with a
// split report's drafts.
func checkDrafts(drafts []DraftInput, caps map[string]bool) []string {
	var p []string
	if len(drafts) == 0 {
		p = append(p, "at least one drafted build task is required")
	}
	keys := map[string]bool{}
	for i := range drafts {
		d := &drafts[i]
		d.Key = strings.TrimSpace(d.Key)
		d.Title = strings.TrimSpace(d.Title)
		d.Brief = strings.TrimSpace(d.Brief)
		d.Criteria = strings.TrimSpace(d.Criteria)
		d.Tests = strings.TrimSpace(d.Tests)
		l := fmt.Sprintf("task %d", i+1)
		if d.Key == "" {
			p = append(p, l+": key is required")
		} else {
			l = "task " + d.Key
			if keys[d.Key] {
				p = append(p, l+": key is given twice")
			}
			keys[d.Key] = true
		}
		if d.Title == "" {
			p = append(p, l+": title is required")
		}
		if d.Brief == "" {
			p = append(p, l+": brief is required")
		}
		if d.Criteria == "" {
			p = append(p, l+": acceptance criteria are required")
		}
		if d.Priority < 1 || d.Priority > 5 {
			p = append(p, l+": priority must be 1 to 5")
		}
		for _, c := range d.Capabilities {
			if !caps[c] {
				p = append(p, fmt.Sprintf("%s: capability %q is not in the list", l, c))
			}
		}
	}
	deps := map[string][]string{}
	for _, d := range drafts {
		for _, k := range d.DependsOn {
			if !keys[k] {
				p = append(p, fmt.Sprintf("task %s: depends on %q, which is not a task in this breakdown", d.Key, k))
			}
		}
		deps[d.Key] = d.DependsOn
	}
	if hasCircle(deps) {
		p = append(p, "the task dependencies form a circle")
	}
	return p
}

// hasCircle finds a circle in a dependency graph keyed by name, including
// a node that depends on itself.
func hasCircle(deps map[string][]string) bool {
	state := map[string]int{} // 1 visiting, 2 done
	var visit func(string) bool
	visit = func(n string) bool {
		switch state[n] {
		case 1:
			return true
		case 2:
			return false
		}
		state[n] = 1
		for _, d := range deps[n] {
			if visit(d) {
				return true
			}
		}
		state[n] = 2
		return false
	}
	names := make([]string, 0, len(deps))
	for n := range deps {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if visit(n) {
			return true
		}
	}
	return false
}

// acceptSplit checks a split success report and keeps it as a new
// breakdown version with one check task (TQ-42, TQ-54).
func acceptSplit(tx *sql.Tx, task Task, rep *Report, who, now string) ([]string, error) {
	var p []string
	rep.Approach = strings.TrimSpace(rep.Approach)
	if rep.Approach == "" {
		p = append(p, "technical approach is required")
	}
	caps, err := capabilityList(tx)
	if err != nil {
		return nil, err
	}
	capSet := map[string]bool{}
	for _, c := range caps {
		capSet[c] = true
	}
	p = append(p, checkDrafts(rep.Tasks, capSet)...)
	toAnswer, err := carriedFindings(tx, task)
	if err != nil {
		return nil, err
	}
	answers := map[int64]string{}
	for _, a := range rep.Answers {
		answers[a.Finding] = strings.TrimSpace(a.Answer)
	}
	want := map[int64]bool{}
	for _, f := range toAnswer {
		want[f.Number] = true
		if answers[f.Number] == "" {
			p = append(p, fmt.Sprintf("finding F%d needs an answer: what changed, or why nothing", f.Number))
		}
	}
	for _, a := range rep.Answers {
		if !want[a.Finding] {
			p = append(p, fmt.Sprintf("F%d is not a finding given to this task", a.Finding))
		}
	}
	if len(p) > 0 {
		return p, nil
	}

	e, err := epicByID(tx, task.EpicID)
	if err != nil {
		return nil, err
	}
	var version int
	if err := tx.QueryRow(`SELECT COALESCE(MAX(version), 0) + 1 FROM breakdowns WHERE epic_id = ?`, e.ID).Scan(&version); err != nil {
		return nil, err
	}
	res, err := tx.Exec(`INSERT INTO breakdowns(epic_id, version, split_task_id, approach, created_at) VALUES (?, ?, ?, ?, ?)`,
		e.ID, version, task.ID, rep.Approach, now)
	if err != nil {
		return nil, err
	}
	bid, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	ids := map[string]int64{}
	for _, d := range rep.Tasks {
		res, err := tx.Exec(`INSERT INTO breakdown_drafts(breakdown_id, key, title, brief, criteria, tests, priority) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			bid, d.Key, d.Title, d.Brief, d.Criteria, d.Tests, d.Priority)
		if err != nil {
			return nil, err
		}
		if ids[d.Key], err = res.LastInsertId(); err != nil {
			return nil, err
		}
		for _, c := range d.Capabilities {
			if _, err := tx.Exec(`INSERT OR IGNORE INTO draft_capabilities(draft_id, capability) VALUES (?, ?)`, ids[d.Key], c); err != nil {
				return nil, err
			}
		}
	}
	for _, d := range rep.Tasks {
		for _, k := range d.DependsOn {
			if _, err := tx.Exec(`INSERT OR IGNORE INTO draft_dependencies(draft_id, depends_on) VALUES (?, ?)`, ids[d.Key], ids[k]); err != nil {
				return nil, err
			}
		}
	}
	for _, f := range toAnswer {
		if _, err := tx.Exec(`INSERT INTO finding_answers(finding_id, breakdown_id, answer) VALUES (?, ?, ?)`, f.ID, bid, answers[f.Number]); err != nil {
			return nil, err
		}
	}
	// The split task must be done before its check can be created, as only
	// one split or check per epic may be open.
	if err := setTaskState(tx, task.ID, TaskRunning, TaskDone, who, "breakdown version "+fmt.Sprint(version), now); err != nil {
		return nil, err
	}
	_, err = createEpicTask(tx, KindCheck, e, task.Round, bid, ServerActor, now)
	return nil, err
}

// acceptCheck checks a check success report, keeps its findings and moves
// the loop on (TQ-55, TQ-56, TQ-57).
func acceptCheck(tx *sql.Tx, task Task, rep *Report, who, now string) ([]string, error) {
	var p []string
	drafts, err := loadDrafts(tx, task.BreakdownID)
	if err != nil {
		return nil, err
	}
	keys := map[string]bool{}
	for _, d := range drafts {
		keys[d.Key] = true
	}
	for i := range rep.Findings {
		f := &rep.Findings[i]
		f.Severity = strings.TrimSpace(f.Severity)
		f.About = strings.TrimSpace(f.About)
		f.Text = strings.TrimSpace(f.Text)
		l := fmt.Sprintf("finding %d", i+1)
		if f.Severity != "blocking" && f.Severity != "minor" {
			p = append(p, l+`: severity must be "blocking" or "minor"`)
		}
		if f.About == "" || f.About == "whole" {
			f.About = "breakdown"
		}
		if f.About != "breakdown" && !keys[f.About] {
			p = append(p, fmt.Sprintf("%s: about must be a task key of this breakdown or \"breakdown\", not %q", l, f.About))
		}
		if f.Text == "" {
			p = append(p, l+": text is required: say what is wrong")
		}
	}
	carried, err := carriedFindings(tx, task)
	if err != nil {
		return nil, err
	}
	toJudge := blockingOnly(carried)
	verdicts := map[int64]VerdictInput{}
	for _, v := range rep.Verdicts {
		verdicts[v.Finding] = v
	}
	want := map[int64]bool{}
	for _, f := range toJudge {
		want[f.Number] = true
		if v, ok := verdicts[f.Number]; !ok || v.Solved == nil {
			p = append(p, fmt.Sprintf("blocking finding F%d from the round before needs a verdict: solved or not", f.Number))
		}
	}
	for _, v := range rep.Verdicts {
		if !want[v.Finding] {
			p = append(p, fmt.Sprintf("F%d is not a blocking finding from the round before", v.Finding))
		}
	}
	if len(p) > 0 {
		return p, nil
	}

	e, err := epicByID(tx, task.EpicID)
	if err != nil {
		return nil, err
	}
	blocked := false
	for _, f := range rep.Findings {
		var n int64
		if err := tx.QueryRow(`SELECT COALESCE(MAX(number), 0) + 1 FROM findings WHERE epic_id = ?`, e.ID).Scan(&n); err != nil {
			return nil, err
		}
		about := f.About
		if about == "breakdown" {
			about = ""
		}
		isBlocking := f.Severity == "blocking"
		blocked = blocked || isBlocking
		if _, err := tx.Exec(`INSERT INTO findings(epic_id, number, breakdown_id, check_task_id, blocking, draft_key, text, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			e.ID, n, task.BreakdownID, task.ID, isBlocking, about, f.Text, now); err != nil {
			return nil, err
		}
	}
	for _, f := range toJudge {
		v := verdicts[f.Number]
		blocked = blocked || !*v.Solved
		if _, err := tx.Exec(`INSERT INTO finding_verdicts(finding_id, check_task_id, solved, note) VALUES (?, ?, ?, ?)`,
			f.ID, task.ID, *v.Solved, strings.TrimSpace(v.Note)); err != nil {
			return nil, err
		}
	}
	if err := setTaskState(tx, task.ID, TaskRunning, TaskDone, who, "check done", now); err != nil {
		return nil, err
	}
	if e.State != EpicApproved {
		return nil, nil
	}
	switch {
	case !blocked:
		return nil, goAhead(tx, e, task.BreakdownID, ServerActor, "the check found nothing blocking", now)
	case task.Round < e.RoundsAllowed:
		_, err := createEpicTask(tx, KindSplit, e, task.Round+1, 0, ServerActor, now)
		if err != nil {
			return nil, err
		}
		return nil, refreshReadiness(tx, e.ProjectID, ServerActor, now)
	}
	return nil, nil // round limit reached: the human decides (TQ-57)
}

// goAhead creates every drafted build task of a breakdown version and
// makes the epic active, in the caller's transaction (TQ-56).
func goAhead(tx *sql.Tx, e Epic, breakdownID int64, who, note, now string) error {
	drafts, err := loadDrafts(tx, breakdownID)
	if err != nil {
		return err
	}
	ids := map[string]int64{}
	for _, d := range drafts {
		state := TaskReady
		if len(d.DependsOn) > 0 {
			state = TaskWaiting
		}
		t := Task{Kind: KindBuild, ProjectID: e.ProjectID, EpicID: e.ID, Cycle: e.Cycle, BreakdownID: breakdownID, Priority: d.Priority,
			Title: d.Title, Brief: d.Brief, Criteria: d.Criteria, Tests: d.Tests}
		id, err := insertTask(tx, t, state, ServerActor, now)
		if err != nil {
			return err
		}
		ids[d.Key] = id
		if _, err := tx.Exec(`UPDATE breakdown_drafts SET task_id = ? WHERE id = ?`, id, d.ID); err != nil {
			return err
		}
		for _, c := range d.Capabilities {
			if _, err := tx.Exec(`INSERT INTO task_capabilities(task_id, capability) VALUES (?, ?)`, id, c); err != nil {
				return err
			}
		}
	}
	for _, d := range drafts {
		for _, k := range d.DependsOn {
			if _, err := tx.Exec(`INSERT INTO task_dependencies(task_id, depends_on) VALUES (?, ?)`, ids[d.Key], ids[k]); err != nil {
				return err
			}
		}
	}
	return setEpicState(tx, e, EpicActive, who, note, now, EpicApproved)
}

// GoAhead lets the human go ahead with the latest breakdown version of an
// epic at its round limit (TQ-26, TQ-57).
func (s *Store) GoAhead(epicID int64, who string) error {
	return s.write(func(tx *sql.Tx) error {
		e, err := epicByID(tx, epicID)
		if err != nil {
			return err
		}
		if !e.AtLimit {
			return conflict(fmt.Sprintf("epic E%d is not waiting at its round limit", e.Number))
		}
		var bid int64
		if err := tx.QueryRow(`SELECT id FROM breakdowns WHERE epic_id = ? ORDER BY version DESC LIMIT 1`, e.ID).Scan(&bid); err != nil {
			return err
		}
		return goAhead(tx, e, bid, who, "go ahead with the latest breakdown", ts(s.Now()))
	})
}

// AllowMoreRounds lets an epic at its round limit run the same number of
// rounds again, starting with a new split task (TQ-57).
func (s *Store) AllowMoreRounds(epicID int64, who string) error {
	limits, err := s.Limits()
	if err != nil {
		return err
	}
	return s.write(func(tx *sql.Tx) error {
		e, err := epicByID(tx, epicID)
		if err != nil {
			return err
		}
		if !e.AtLimit {
			return conflict(fmt.Sprintf("epic E%d is not waiting at its round limit", e.Number))
		}
		now := ts(s.Now())
		if _, err := tx.Exec(`UPDATE epics SET rounds_allowed = rounds_allowed + ? WHERE id = ?`, limits.RoundLimit, e.ID); err != nil {
			return err
		}
		if err := addEpicEvent(tx, e.ID, e.State, e.State, who, fmt.Sprintf("allowed %d more rounds", limits.RoundLimit), now); err != nil {
			return err
		}
		if _, err := createEpicTask(tx, KindSplit, e, e.Round+1, 0, who, now); err != nil {
			return err
		}
		return refreshReadiness(tx, e.ProjectID, who, now)
	})
}

// TaskDetail adds a build task's dependencies and capabilities.
type TaskDetail struct {
	DependsOn    []Task
	Capabilities []string
}

// TaskDetail returns a task's dependencies and needed capabilities.
func (s *Store) TaskDetail(taskID int64) (TaskDetail, error) {
	var d TaskDetail
	var err error
	if d.DependsOn, err = queryTasks(s.db, `SELECT `+taskCols+` FROM tasks WHERE id IN (SELECT depends_on FROM task_dependencies WHERE task_id = ?) ORDER BY id`, taskID); err != nil {
		return d, err
	}
	rows, err := s.db.Query(`SELECT capability FROM task_capabilities WHERE task_id = ? ORDER BY capability`, taskID)
	if err != nil {
		return d, err
	}
	defer rows.Close()
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return d, err
		}
		d.Capabilities = append(d.Capabilities, c)
	}
	return d, rows.Err()
}
