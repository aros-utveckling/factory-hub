package store

import (
	"database/sql"
	"fmt"
	"strings"
	"unicode/utf8"
)

// Version states (req-requirements.md, "Requirement versions").
const (
	VersionDraft     = "draft"
	VersionApproved  = "approved"
	VersionDiscarded = "discarded"
	VersionReplaced  = "replaced"
	VersionRetired   = "retired"
)

// Progress values (RQ-6).
const (
	ProgressInWork    = "in work"
	ProgressUncovered = "uncovered"
	ProgressFailing   = "failing"
	ProgressVerified  = "verified"
	ProgressBuilt     = "built"
)

// TestInput is one test as a human form or a write report gives it.
// Number 0 means a new test.
type TestInput struct {
	Number   int64  `json:"number,omitempty"`
	Title    string `json:"title"`
	How      string `json:"how"`
	Expected string `json:"expected"`
	Kind     string `json:"kind"` // "automatic" or "human"
}

// RequirementInput is a draft to save. Number 0 means a new requirement.
type RequirementInput struct {
	Number   int64       `json:"number,omitempty"`
	Title    string      `json:"title"`
	Text     string      `json:"text"`
	Priority int         `json:"priority"`
	Tests    []TestInput `json:"tests"`
	// Pictures nil keeps the version's pictures; a list, also an empty one,
	// is the whole new list.
	Pictures *[]PictureInput `json:"pictures,omitempty"`
}

// PictureInput is one reference picture in a draft: an existing image by ID,
// or (for the human only) a new upload. Upload is never read from JSON.
type PictureInput struct {
	Image   int64  `json:"image,omitempty"`
	Caption string `json:"caption,omitempty"`
	Upload  *Image `json:"-"`
}

// MaxPictures is the most reference pictures on one version.
const MaxPictures = 10

// pictureScope says which images a save may use besides those already on
// the requirement. A zero sessionID is the human: any session image of the
// project and new uploads. Otherwise only the images of that session the run
// has received.
type pictureScope struct {
	sessionID int64
}

var humanScope = pictureScope{}

// Test is one test as stored in a version.
type Test struct {
	ID        int64
	Number    int64
	Title     string
	How       string
	Expected  string
	Automatic bool
	// Current is the test's current result, for the approved version only.
	Current *TestResult
}

// Kind is "automatic" or "human".
func (t Test) Kind() string {
	if t.Automatic {
		return "automatic"
	}
	return "human"
}

// Version is one version of a requirement, with its tests.
type Version struct {
	ID        int64
	Version   int
	State     string
	Title     string
	Text      string
	Priority  int
	Tests     []Test
	Pictures  []Image // reference pictures in order, with the caption of the link
	CreatedAt string
	CreatedBy string
	UpdatedAt string
	UpdatedBy string
}

// Requirement is a requirement with all its versions, newest first.
type Requirement struct {
	ID        int64
	ProjectID int64
	Number    int64
	Versions  []Version
	Draft     *Version
	Approved  *Version
	Retired   bool
	// Progress is empty unless there is an approved version (RQ-6).
	Progress string
	// Epics link to one of its versions (RQ-18); NotCovered are plans'
	// reasons for not covering it (RQ-10).
	Epics      []RequirementEpic
	NotCovered []PlanReason
}

// CurrentResults are the approved version's tests' current results, in
// test order (RQ-18).
func (r Requirement) CurrentResults() []TestResult {
	if r.Approved == nil {
		return nil
	}
	var out []TestResult
	for _, t := range r.Approved.Tests {
		if t.Current != nil {
			out = append(out, *t.Current)
		}
	}
	return out
}

// LastNotCovered is the latest plan's reason for not covering it, if any.
func (r Requirement) LastNotCovered() string {
	if len(r.NotCovered) == 0 {
		return ""
	}
	return r.NotCovered[len(r.NotCovered)-1].Reason
}

// RequirementEpic is an epic that links to a version of a requirement.
type RequirementEpic struct {
	EpicID    int64
	Number    int64
	Title     string
	State     string
	VersionID int64
	Version   int
	// Changed: the linked version is no longer the approved one (RQ-5).
	Changed bool
	DoneAt  string // when it became done, if it did
}

// Current is the version to show first: the draft, else the approved one,
// else the newest.
func (r Requirement) Current() Version {
	switch {
	case r.Draft != nil:
		return *r.Draft
	case r.Approved != nil:
		return *r.Approved
	case len(r.Versions) > 0:
		return r.Versions[0]
	}
	return Version{}
}

// RequirementEvent is one line of a requirement's history.
type RequirementEvent struct {
	Version int
	Action  string
	At      string
	Who     string
}

// progress works out a requirement's progress from the table in
// req-requirements.md, in its order. A live epic links to the approved
// version and is not rejected or cancelled; current results are set on
// the approved version's tests.
func progress(r Requirement) string {
	if r.Approved == nil {
		return ""
	}
	live, open := 0, 0
	for _, e := range r.Epics {
		if e.VersionID != r.Approved.ID || e.State == EpicRejected || e.State == EpicCancelled {
			continue
		}
		live++
		if e.State != EpicDone {
			open++
		}
	}
	switch {
	case open > 0:
		return ProgressInWork
	case live == 0:
		return ProgressUncovered
	}
	all := len(r.Approved.Tests) > 0
	for _, t := range r.Approved.Tests {
		switch {
		case t.Current == nil:
			all = false
		case t.Current.Result != ResultPass:
			return ProgressFailing
		}
	}
	if all {
		return ProgressVerified
	}
	return ProgressBuilt
}

// clean trims the input and returns what is wrong with it, each problem
// prefixed with label.
func (in *RequirementInput) clean(label string) []string {
	in.Title = strings.TrimSpace(in.Title)
	in.Text = strings.TrimSpace(in.Text)
	var p []string
	if in.Title == "" {
		p = append(p, label+": title is required")
	}
	if in.Text == "" {
		p = append(p, label+": text is required")
	}
	if in.Priority < 1 || in.Priority > 5 {
		p = append(p, label+": priority must be 1 to 5")
	}
	seen := map[int64]bool{}
	for i := range in.Tests {
		t := &in.Tests[i]
		t.Title = strings.TrimSpace(t.Title)
		t.How = strings.TrimSpace(t.How)
		t.Expected = strings.TrimSpace(t.Expected)
		t.Kind = strings.TrimSpace(t.Kind)
		tl := fmt.Sprintf("%s: test %d", label, i+1)
		if t.Number != 0 {
			tl = fmt.Sprintf("%s: test T%d", label, t.Number)
			if seen[t.Number] {
				p = append(p, tl+" is given twice")
			}
			seen[t.Number] = true
		}
		if t.Title == "" {
			p = append(p, tl+": title is required")
		}
		if t.How == "" {
			p = append(p, tl+": how to perform it is required")
		}
		if t.Expected == "" {
			p = append(p, tl+": expected result is required")
		}
		if t.Kind != "automatic" && t.Kind != "human" {
			p = append(p, tl+": kind must be automatic or human")
		}
	}
	return p
}

// SaveDraft creates or edits one requirement as a draft and returns its
// number. See saveDrafts.
func (s *Store) SaveDraft(projectID int64, in RequirementInput, who string) (int64, error) {
	var number int64
	err := s.write(func(tx *sql.Tx) error {
		nums, err := s.saveDrafts(tx, projectID, []RequirementInput{in}, who, humanScope, func(int) string { return "requirement" })
		if err != nil {
			return err
		}
		number = nums[0]
		return nil
	})
	return number, err
}

// saveDrafts checks every input first and saves nothing if any is invalid
// (RQ-24). An input with a number edits that requirement: its draft in
// place, or a new draft if it has none. Without a number it creates a new
// requirement. It returns the requirement numbers in input order.
func (s *Store) saveDrafts(tx *sql.Tx, projectID int64, ins []RequirementInput, who string, scope pictureScope, label func(i int) string) ([]int64, error) {
	if _, err := projectByID(tx, projectID); err != nil {
		return nil, err
	}
	var problems []string
	seen := map[int64]bool{}
	for i := range ins {
		in := &ins[i]
		problems = append(problems, in.clean(label(i))...)
		if in.Number == 0 {
			pp, err := pictureProblems(tx, projectID, 0, in, scope, label(i))
			if err != nil {
				return nil, err
			}
			problems = append(problems, pp...)
			continue
		}
		if seen[in.Number] {
			problems = append(problems, fmt.Sprintf("%s: requirement R%d is given twice", label(i), in.Number))
		}
		seen[in.Number] = true
		r, err := requirementByNumber(tx, projectID, in.Number)
		if err == ErrNotFound {
			problems = append(problems, fmt.Sprintf("%s: requirement R%d does not exist", label(i), in.Number))
			continue
		}
		if err != nil {
			return nil, err
		}
		if r.Retired {
			problems = append(problems, fmt.Sprintf("%s: requirement R%d is retired", label(i), in.Number))
		}
		pp, err := pictureProblems(tx, projectID, r.ID, in, scope, label(i))
		if err != nil {
			return nil, err
		}
		problems = append(problems, pp...)
		owned, err := testNumbers(tx, r.ID)
		if err != nil {
			return nil, err
		}
		for _, t := range in.Tests {
			if t.Number != 0 && !owned[t.Number] {
				problems = append(problems, fmt.Sprintf("%s: test T%d does not belong to R%d", label(i), t.Number, in.Number))
			}
		}
	}
	for i, in := range ins {
		if in.Number == 0 {
			for _, t := range in.Tests {
				if t.Number != 0 {
					problems = append(problems, fmt.Sprintf("%s: a new requirement cannot have test T%d", label(i), t.Number))
				}
			}
		}
	}
	if len(problems) > 0 {
		return nil, &ValidationError{Problems: problems}
	}

	now := ts(s.Now())
	nums := make([]int64, len(ins))
	for i, in := range ins {
		var reqID int64
		if in.Number == 0 {
			n, err := nextNumber(tx, projectID, "next_requirement_number")
			if err != nil {
				return nil, err
			}
			res, err := tx.Exec(`INSERT INTO requirements(project_id, number, created_at) VALUES (?, ?, ?)`, projectID, n, now)
			if err != nil {
				return nil, err
			}
			if reqID, err = res.LastInsertId(); err != nil {
				return nil, err
			}
			in.Number = n
		} else if err := tx.QueryRow(`SELECT id FROM requirements WHERE project_id = ? AND number = ?`, projectID, in.Number).Scan(&reqID); err != nil {
			return nil, err
		}
		nums[i] = in.Number

		var versionID int64
		action := "edited"
		err := tx.QueryRow(`SELECT id FROM requirement_versions WHERE requirement_id = ? AND state = 'draft'`, reqID).Scan(&versionID)
		switch {
		case err == sql.ErrNoRows:
			action = "created"
			var from int64 // the version a new draft starts from (Requirement.Current)
			if in.Pictures == nil {
				if err := tx.QueryRow(`SELECT id FROM requirement_versions WHERE requirement_id = ?
					ORDER BY state = 'approved' DESC, version DESC LIMIT 1`, reqID).Scan(&from); err != nil && err != sql.ErrNoRows {
					return nil, err
				}
			}
			res, err := tx.Exec(`INSERT INTO requirement_versions(requirement_id, version, state, title, body, priority, created_at, created_by, updated_at, updated_by)
				VALUES (?, (SELECT COALESCE(MAX(version), 0) + 1 FROM requirement_versions WHERE requirement_id = ?), 'draft', ?, ?, ?, ?, ?, ?, ?)`,
				reqID, reqID, in.Title, in.Text, in.Priority, now, who, now, who)
			if err != nil {
				return nil, err
			}
			if versionID, err = res.LastInsertId(); err != nil {
				return nil, err
			}
			if from != 0 {
				if _, err := tx.Exec(`INSERT INTO requirement_images(version_id, image_id, position, caption)
					SELECT ?, image_id, position, caption FROM requirement_images WHERE version_id = ?`, versionID, from); err != nil {
					return nil, err
				}
			}
		case err != nil:
			return nil, err
		default:
			if _, err := tx.Exec(`UPDATE requirement_versions SET title = ?, body = ?, priority = ?, updated_at = ?, updated_by = ? WHERE id = ?`,
				in.Title, in.Text, in.Priority, now, who, versionID); err != nil {
				return nil, err
			}
			// A draft is edited in place, tests included.
			if _, err := tx.Exec(`DELETE FROM test_versions WHERE version_id = ?`, versionID); err != nil {
				return nil, err
			}
		}
		if in.Pictures != nil {
			if err := replacePictures(tx, versionID, *in.Pictures, scope, who, now); err != nil {
				return nil, err
			}
		}
		for _, t := range in.Tests {
			var testID int64
			if t.Number == 0 {
				n, err := nextNumber(tx, projectID, "next_test_number")
				if err != nil {
					return nil, err
				}
				res, err := tx.Exec(`INSERT INTO tests(project_id, requirement_id, number) VALUES (?, ?, ?)`, projectID, reqID, n)
				if err != nil {
					return nil, err
				}
				if testID, err = res.LastInsertId(); err != nil {
					return nil, err
				}
			} else if err := tx.QueryRow(`SELECT id FROM tests WHERE requirement_id = ? AND number = ?`, reqID, t.Number).Scan(&testID); err != nil {
				return nil, err
			}
			if _, err := tx.Exec(`INSERT INTO test_versions(version_id, test_id, title, how, expected, automatic) VALUES (?, ?, ?, ?, ?, ?)`,
				versionID, testID, t.Title, t.How, t.Expected, t.Kind == "automatic"); err != nil {
				return nil, err
			}
		}
		if err := addRequirementEvent(tx, reqID, versionID, action, now, who); err != nil {
			return nil, err
		}
		if scope.sessionID != 0 {
			if _, err := tx.Exec(`INSERT OR IGNORE INTO session_drafts(session_id, version_id) VALUES (?, ?)`, scope.sessionID, versionID); err != nil {
				return nil, err
			}
		}
	}
	return nums, nil
}

// pictureProblems checks an input's pictures (RQ-1) and returns the
// problems, each prefixed with label. reqID is 0 for a new requirement.
func pictureProblems(q querier, projectID, reqID int64, in *RequirementInput, scope pictureScope, label string) ([]string, error) {
	if in.Pictures == nil {
		return nil, nil
	}
	var p []string
	pics := *in.Pictures
	if len(pics) > MaxPictures {
		p = append(p, fmt.Sprintf("%s: at most %d pictures", label, MaxPictures))
	}
	seen := map[int64]bool{}
	for i := range pics {
		pc := &pics[i]
		pc.Caption = strings.TrimSpace(pc.Caption)
		if scope.sessionID != 0 {
			pc.Upload = nil // a report never uploads
		}
		pl := fmt.Sprintf("%s: picture %d", label, i+1)
		switch {
		case strings.ContainsAny(pc.Caption, "\r\n\u2028\u2029"):
			p = append(p, pl+": the caption must be one line")
		case utf8.RuneCountInString(pc.Caption) > MaxCaption:
			p = append(p, fmt.Sprintf("%s: the caption is longer than %d characters", pl, MaxCaption))
		}
		if pc.Upload != nil {
			continue
		}
		if pc.Image <= 0 {
			p = append(p, pl+": an image is required")
			continue
		}
		if seen[pc.Image] {
			p = append(p, fmt.Sprintf("%s: image %d is given twice", pl, pc.Image))
		}
		seen[pc.Image] = true
		ok, err := pictureAllowed(q, projectID, reqID, pc.Image, scope)
		if err != nil {
			return nil, err
		}
		if !ok {
			switch {
			case scope.sessionID == 0:
				p = append(p, fmt.Sprintf("%s: image %d is not from one of this project's sessions", label, pc.Image))
			case reqID != 0:
				p = append(p, fmt.Sprintf("%s: image %d is not an image of this session or a picture of R%d", label, pc.Image, in.Number))
			default:
				p = append(p, fmt.Sprintf("%s: image %d is not an image of this session", label, pc.Image))
			}
		}
	}
	return p, nil
}

func pictureAllowed(q querier, projectID, reqID, imageID int64, scope pictureScope) (bool, error) {
	var n int
	if reqID != 0 {
		if err := q.QueryRow(`SELECT COUNT(*) FROM requirement_images ri JOIN requirement_versions v ON v.id = ri.version_id
			WHERE v.requirement_id = ? AND ri.image_id = ?`, reqID, imageID).Scan(&n); err != nil {
			return false, err
		}
		if n > 0 {
			return true, nil
		}
	}
	if scope.sessionID == 0 {
		err := q.QueryRow(`SELECT COUNT(*) FROM message_images mi JOIN messages m ON m.id = mi.message_id
			JOIN writing_sessions ws ON ws.id = m.session_id WHERE ws.project_id = ? AND mi.image_id = ?`, projectID, imageID).Scan(&n)
		return n > 0, err
	}
	err := q.QueryRow(`SELECT COUNT(*) FROM message_images mi JOIN messages m ON m.id = mi.message_id
		WHERE m.session_id = ? AND mi.image_id = ? AND (m.received_by_run IS NOT NULL OR m.author = 'worker')`, scope.sessionID, imageID).Scan(&n)
	return n > 0, err
}

// replacePictures makes the list the version's pictures. It never deletes an
// image row or a file.
func replacePictures(tx *sql.Tx, versionID int64, pics []PictureInput, scope pictureScope, who, now string) error {
	if _, err := tx.Exec(`DELETE FROM requirement_images WHERE version_id = ?`, versionID); err != nil {
		return err
	}
	for i, pc := range pics {
		id := pc.Image
		if pc.Upload != nil && scope.sessionID == 0 {
			var err error
			if id, err = insertImage(tx, *pc.Upload, who, now); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`INSERT INTO requirement_images(version_id, image_id, position, caption) VALUES (?, ?, ?, ?)`, versionID, id, i+1, pc.Caption); err != nil {
			return err
		}
	}
	return nil
}

// nextNumber takes the next value of a per-project counter, so numbers are
// never reused (RQ-2, RQ-4).
func nextNumber(tx *sql.Tx, projectID int64, column string) (int64, error) {
	var n int64
	err := tx.QueryRow(`UPDATE projects SET `+column+` = `+column+` + 1 WHERE id = ? RETURNING `+column+` - 1`, projectID).Scan(&n)
	return n, err
}

func testNumbers(q querier, requirementID int64) (map[int64]bool, error) {
	rows, err := q.Query(`SELECT number FROM tests WHERE requirement_id = ?`, requirementID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var n int64
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out[n] = true
	}
	return out, rows.Err()
}

func addRequirementEvent(tx *sql.Tx, requirementID, versionID int64, action, at, who string) error {
	_, err := tx.Exec(`INSERT INTO requirement_events(requirement_id, version_id, action, at, who) VALUES (?, ?, ?, ?, ?)`,
		requirementID, versionID, action, at, who)
	return err
}

// ApproveDraft approves a requirement's draft; the approved version it
// replaces becomes "replaced". Only the human calls this (RQ-1). A draft
// without a test is refused (RQ-3).
func (s *Store) ApproveDraft(projectID, number int64, who string) error {
	limits, err := s.Limits()
	if err != nil {
		return err
	}
	return s.write(func(tx *sql.Tx) error {
		r, err := requirementByNumber(tx, projectID, number)
		if err != nil {
			return err
		}
		if r.Draft == nil {
			return conflict(fmt.Sprintf("R%d has no draft to approve", number))
		}
		if len(r.Draft.Tests) == 0 {
			return &ValidationError{Problems: []string{fmt.Sprintf("R%d needs at least one test before it can be approved", number)}}
		}
		now := ts(s.Now())
		if err := approveDraftTx(tx, r, who, now); err != nil {
			return err
		}
		return applyAutoSteps(tx, projectID, limits.RoundLimit, now)
	})
}

// approveDraftTx approves r's draft, which must exist and have a test. The
// approved version it replaces becomes "replaced".
func approveDraftTx(tx *sql.Tx, r Requirement, who, now string) error {
	if r.Approved != nil {
		if _, err := tx.Exec(`UPDATE requirement_versions SET state = 'replaced' WHERE id = ?`, r.Approved.ID); err != nil {
			return err
		}
		if err := addRequirementEvent(tx, r.ID, r.Approved.ID, "replaced", now, ServerActor); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE requirement_versions SET state = 'approved' WHERE id = ?`, r.Draft.ID); err != nil {
		return err
	}
	return addRequirementEvent(tx, r.ID, r.Draft.ID, "approved", now, who)
}

// DiscardDraft discards a requirement's draft.
func (s *Store) DiscardDraft(projectID, number int64, who string) error {
	return s.write(func(tx *sql.Tx) error {
		r, err := requirementByNumber(tx, projectID, number)
		if err != nil {
			return err
		}
		if r.Draft == nil {
			return conflict(fmt.Sprintf("R%d has no draft to discard", number))
		}
		if _, err := tx.Exec(`UPDATE requirement_versions SET state = 'discarded' WHERE id = ?`, r.Draft.ID); err != nil {
			return err
		}
		return addRequirementEvent(tx, r.ID, r.Draft.ID, "discarded", ts(s.Now()), who)
	})
}

// RetireRequirement retires a requirement's draft and approved version.
func (s *Store) RetireRequirement(projectID, number int64, who string) error {
	return s.write(func(tx *sql.Tx) error {
		r, err := requirementByNumber(tx, projectID, number)
		if err != nil {
			return err
		}
		if r.Draft == nil && r.Approved == nil {
			return conflict(fmt.Sprintf("R%d has nothing to retire", number))
		}
		now := ts(s.Now())
		for _, v := range []*Version{r.Draft, r.Approved} {
			if v == nil {
				continue
			}
			if _, err := tx.Exec(`UPDATE requirement_versions SET state = 'retired' WHERE id = ?`, v.ID); err != nil {
				return err
			}
			if err := addRequirementEvent(tx, r.ID, v.ID, "retired", now, who); err != nil {
				return err
			}
		}
		return nil
	})
}

// Requirement returns one requirement with all versions, or ErrNotFound.
func (s *Store) Requirement(projectID, number int64) (Requirement, error) {
	return requirementByNumber(s.db, projectID, number)
}

func requirementByNumber(q querier, projectID, number int64) (Requirement, error) {
	rs, err := loadRequirements(q, projectID, number)
	if err != nil {
		return Requirement{}, err
	}
	if len(rs) == 0 {
		return Requirement{}, ErrNotFound
	}
	return rs[0], nil
}

// Requirements returns a project's requirements by number.
func (s *Store) Requirements(projectID int64) ([]Requirement, error) {
	return loadRequirements(s.db, projectID, 0)
}

// loadRequirements loads one requirement (number > 0) or all of them.
func loadRequirements(q querier, projectID, number int64) ([]Requirement, error) {
	rows, err := q.Query(`SELECT r.id, r.number, v.id, v.version, v.state, v.title, v.body, v.priority, v.created_at, v.created_by, v.updated_at, v.updated_by
		FROM requirements r JOIN requirement_versions v ON v.requirement_id = r.id
		WHERE r.project_id = ? AND (? = 0 OR r.number = ?)
		ORDER BY r.number, v.version DESC`, projectID, number, number)
	if err != nil {
		return nil, err
	}
	var out []Requirement
	byVersion := map[int64]*Version{}
	for rows.Next() {
		var reqID, num int64
		var v Version
		if err := rows.Scan(&reqID, &num, &v.ID, &v.Version, &v.State, &v.Title, &v.Text, &v.Priority, &v.CreatedAt, &v.CreatedBy, &v.UpdatedAt, &v.UpdatedBy); err != nil {
			rows.Close()
			return nil, err
		}
		if len(out) == 0 || out[len(out)-1].ID != reqID {
			out = append(out, Requirement{ID: reqID, ProjectID: projectID, Number: num})
		}
		r := &out[len(out)-1]
		r.Versions = append(r.Versions, v)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		r := &out[i]
		for j := range r.Versions {
			v := &r.Versions[j]
			byVersion[v.ID] = v
			switch v.State {
			case VersionDraft:
				r.Draft = v
			case VersionApproved:
				r.Approved = v
			case VersionRetired:
				r.Retired = true
			}
		}
	}
	if err := loadRequirementEpics(q, projectID, out); err != nil {
		return nil, err
	}

	trows, err := q.Query(`SELECT tv.version_id, t.id, t.number, tv.title, tv.how, tv.expected, tv.automatic
		FROM test_versions tv JOIN tests t ON t.id = tv.test_id
		WHERE t.project_id = ? ORDER BY t.number`, projectID)
	if err != nil {
		return nil, err
	}
	defer trows.Close()
	for trows.Next() {
		var versionID int64
		var t Test
		if err := trows.Scan(&versionID, &t.ID, &t.Number, &t.Title, &t.How, &t.Expected, &t.Automatic); err != nil {
			trows.Close()
			return nil, err
		}
		if v := byVersion[versionID]; v != nil {
			v.Tests = append(v.Tests, t)
		}
	}
	trows.Close()
	if err := trows.Err(); err != nil {
		return nil, err
	}
	prows, err := q.Query(`SELECT ri.version_id, i.id, i.file, i.original_name, i.content_type, i.size, i.width, i.height, i.sha256, i.created_at, i.who, ri.caption, 0, 0
		FROM requirement_images ri JOIN images i ON i.id = ri.image_id
		JOIN requirement_versions v ON v.id = ri.version_id JOIN requirements r ON r.id = v.requirement_id
		WHERE r.project_id = ? ORDER BY ri.version_id, ri.position`, projectID)
	if err != nil {
		return nil, err
	}
	defer prows.Close()
	for prows.Next() {
		var versionID int64
		var im Image
		if err := prows.Scan(&versionID, &im.ID, &im.File, &im.Name, &im.ContentType, &im.Size, &im.Width, &im.Height, &im.SHA256, &im.At, &im.Who, &im.Caption, &im.Offered, &im.Picked); err != nil {
			return nil, err
		}
		if v := byVersion[versionID]; v != nil {
			v.Pictures = append(v.Pictures, im)
		}
	}
	prows.Close()
	if err := prows.Err(); err != nil {
		return nil, err
	}
	if err := loadCurrentResults(q, out); err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Progress = progress(out[i])
	}
	return out, nil
}

// RequirementEvents returns a requirement's history, oldest first.
func (s *Store) RequirementEvents(requirementID int64) ([]RequirementEvent, error) {
	rows, err := s.db.Query(`SELECT v.version, e.action, e.at, e.who FROM requirement_events e
		JOIN requirement_versions v ON v.id = e.version_id WHERE e.requirement_id = ? ORDER BY e.id`, requirementID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RequirementEvent
	for rows.Next() {
		var e RequirementEvent
		if err := rows.Scan(&e.Version, &e.Action, &e.At, &e.Who); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// DraftRef points to one requirement draft.
type DraftRef struct {
	ProjectID   int64
	ProjectName string
	Number      int64
	Title       string
	UpdatedAt   string
}

// Drafts returns every requirement draft across projects, for "Needs you".
func (s *Store) Drafts() ([]DraftRef, error) {
	rows, err := s.db.Query(`SELECT p.id, p.name, r.number, v.title, v.updated_at
		FROM requirement_versions v JOIN requirements r ON r.id = v.requirement_id JOIN projects p ON p.id = r.project_id
		WHERE v.state = 'draft' ORDER BY p.name, r.number`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DraftRef
	for rows.Next() {
		var d DraftRef
		if err := rows.Scan(&d.ProjectID, &d.ProjectName, &d.Number, &d.Title, &d.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// loadRequirementEpics fills in each requirement's epics and plan reasons.
func loadRequirementEpics(q querier, projectID int64, reqs []Requirement) error {
	index := map[int64]int{}
	for i, r := range reqs {
		index[r.ID] = i
	}
	rows, err := q.Query(`SELECT er.requirement_id, e.id, e.number, e.title, e.state, v.id, v.version, v.state <> 'approved',
			COALESCE((SELECT MAX(ev.at) FROM epic_events ev WHERE ev.epic_id = e.id AND ev.to_state = 'done'), '')
		FROM epic_requirements er JOIN epics e ON e.id = er.epic_id JOIN requirement_versions v ON v.id = er.version_id
		WHERE e.project_id = ? ORDER BY e.number`, projectID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var rid int64
		var e RequirementEpic
		if err := rows.Scan(&rid, &e.EpicID, &e.Number, &e.Title, &e.State, &e.VersionID, &e.Version, &e.Changed, &e.DoneAt); err != nil {
			rows.Close()
			return err
		}
		if i, ok := index[rid]; ok {
			reqs[i].Epics = append(reqs[i].Epics, e)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	prows, err := q.Query(`SELECT pr.requirement_id, pr.task_id, v.version, pr.reason, pr.at
		FROM plan_reasons pr JOIN requirement_versions v ON v.id = pr.version_id JOIN requirements r ON r.id = pr.requirement_id
		WHERE r.project_id = ? ORDER BY pr.at`, projectID)
	if err != nil {
		return err
	}
	defer prows.Close()
	for prows.Next() {
		var rid int64
		var p PlanReason
		if err := prows.Scan(&rid, &p.TaskID, &p.Version, &p.Reason, &p.At); err != nil {
			return err
		}
		if i, ok := index[rid]; ok {
			reqs[i].NotCovered = append(reqs[i].NotCovered, p)
		}
	}
	return prows.Err()
}

// PlanStart is a plan task that held a requirement: when planning was
// started and by whom (R52).
type PlanStart struct {
	TaskID int64
	At     string
	Who    string
}

// RequirementPlans returns the plan tasks that held a requirement, oldest
// first, with the task's creation event.
func (s *Store) RequirementPlans(requirementID int64) ([]PlanStart, error) {
	rows, err := s.db.Query(`SELECT t.id, e.at, e.who FROM plan_requirements p JOIN tasks t ON t.id = p.task_id
		JOIN task_events e ON e.id = (SELECT MIN(id) FROM task_events WHERE task_id = t.id)
		WHERE p.requirement_id = ? ORDER BY t.id`, requirementID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PlanStart
	for rows.Next() {
		var p PlanStart
		if err := rows.Scan(&p.TaskID, &p.At, &p.Who); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
