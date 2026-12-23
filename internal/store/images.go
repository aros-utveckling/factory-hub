package store

import (
	"fmt"
	"database/sql"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Image holds the facts about one stored image. The file itself is in the
// image folder, under File.
type Image struct {
	ID          int64
	File        string
	Name        string // original name, cleaned
	ContentType string
	Size        int64
	Width       int
	Height      int
	SHA256      string
	At          string
	Who         string
	Caption     string // on a worker message; empty for a human's image
	// Offered and Picked are set on an image a worker offered in a choice,
	// and on the ones the human picked.
	Offered bool
	Picked  bool
}

// MaxImageName is the longest original file name kept.
const MaxImageName = 200

// CleanImageName keeps the base name only, with no control characters or
// line breaks, at most MaxImageName characters.
func CleanImageName(name string) string {
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' || r == utf8.RuneError {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if r := []rune(name); len(r) > MaxImageName {
		name = strings.TrimSpace(string(r[:MaxImageName]))
	}
	if name == "" || name == "." || name == ".." {
		return "image"
	}
	return name
}

// SendMessage adds a human message without images. See SendMessageImages.
func (s *Store) SendMessage(sessionID int64, who, text string) (int64, error) {
	return s.SendMessageImages(sessionID, who, text, nil)
}

// SendMessageImages adds a human message with images to an open session in
// one transaction: message, image rows, links and the write task (RQ-21).
// Empty text is allowed only with at least one image. It returns the
// allocated worker, to wake if it is waiting.
func (s *Store) SendMessageImages(sessionID int64, who, text string, images []Image) (int64, error) {
	text = strings.TrimSpace(text)
	if text == "" && len(images) == 0 {
		return 0, &ValidationError{Problems: []string{"the message is empty"}}
	}
	body := text
	if body == "" {
		body = " " // messages.body may not be empty; Messages reads it back as empty
	}
	var workerID int64
	err := s.write(func(tx *sql.Tx) error {
		ss, err := sessionByID(tx, sessionID)
		if err != nil {
			return err
		}
		if !ss.Open() {
			return conflict("the session is closed; reopen it to send messages")
		}
		workerID = ss.WorkerID
		_, err = addHumanMessage(tx, ss, who, body, images, ts(s.Now()))
		return err
	})
	return workerID, err
}

// addHumanMessage adds a human message with its images to an open session,
// touches the session and makes sure there is a write task (RQ-21). It
// returns the message ID.
func addHumanMessage(tx *sql.Tx, ss Session, who, body string, images []Image, now string) (int64, error) {
	res, err := tx.Exec(`INSERT INTO messages(session_id, author, who, body, created_at) VALUES (?, 'human', ?, ?, ?)`, ss.ID, who, body, now)
	if err != nil {
		return 0, err
	}
	msgID, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	if _, err := insertMessageImages(tx, msgID, who, images, now); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`UPDATE writing_sessions SET last_activity_at = ? WHERE id = ?`, now, ss.ID); err != nil {
		return 0, err
	}
	task, err := openWriteTask(tx, ss.ID)
	if err != nil || task != nil {
		return msgID, err
	}
	_, err = createTask(tx, KindWrite, ss.ProjectID, ss.ID, who, now)
	return msgID, err
}

const imageCols = `i.id, i.file, i.original_name, i.content_type, i.size, i.width, i.height, i.sha256, i.created_at, i.who, mi.caption, mi.offered, mi.picked`

func scanImage(row interface{ Scan(...any) error }) (Image, error) {
	var im Image
	err := row.Scan(&im.ID, &im.File, &im.Name, &im.ContentType, &im.Size, &im.Width, &im.Height, &im.SHA256, &im.At, &im.Who, &im.Caption, &im.Offered, &im.Picked)
	return im, err
}

// messageImages returns a session's images by message, in order, in one query.
func messageImages(q querier, sessionID int64) (map[int64][]Image, error) {
	rows, err := q.Query(`SELECT mi.message_id, `+imageCols+` FROM message_images mi
		JOIN images i ON i.id = mi.image_id JOIN messages m ON m.id = mi.message_id
		WHERE m.session_id = ? ORDER BY mi.message_id, mi.position`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][]Image{}
	for rows.Next() {
		var mid int64
		var im Image
		if err := rows.Scan(&mid, &im.ID, &im.File, &im.Name, &im.ContentType, &im.Size, &im.Width, &im.Height, &im.SHA256, &im.At, &im.Who, &im.Caption, &im.Offered, &im.Picked); err != nil {
			return nil, err
		}
		out[mid] = append(out[mid], im)
	}
	return out, rows.Err()
}

// SessionImage returns an image on a message in the session, or ErrNotFound.
func (s *Store) SessionImage(sessionID, imageID int64) (Image, error) {
	im, err := scanImage(s.db.QueryRow(`SELECT `+imageCols+` FROM images i
		JOIN message_images mi ON mi.image_id = i.id JOIN messages m ON m.id = mi.message_id
		WHERE m.session_id = ? AND i.id = ?`, sessionID, imageID))
	if err == sql.ErrNoRows {
		return im, ErrNotFound
	}
	return im, err
}

// RunImage returns an image for a worker's run. The worker must hold the
// run (ErrNotYourRun), its lease must not have ended (RunEndedError), and
// the image must be on a message in the write task's session that a run
// has received (ErrNotFound otherwise).
func (s *Store) RunImage(workerID, runID, imageID int64) (Image, error) {
	run, err := runByID(s.db, runID)
	if err != nil {
		return Image{}, err
	}
	if run.WorkerID != workerID {
		return Image{}, ErrNotYourRun
	}
	if run.EndedAt != "" {
		return Image{}, &RunEndedError{Reason: endedReason(run.Outcome)}
	}
	if run.LeaseEnd <= ts(s.Now()) {
		return Image{}, &RunEndedError{Reason: "expired"}
	}
	task, err := s.Task(run.TaskID)
	if err != nil {
		return Image{}, err
	}
	var im Image
	switch task.Kind {
	case KindSplit, KindCheck, KindBuild:
		im, err = scanImage(s.db.QueryRow(plainImage+`WHERE i.id = ?1 AND (
			EXISTS (SELECT 1 FROM epic_event_images eei JOIN epic_events ev ON ev.id = eei.event_id WHERE eei.image_id = i.id AND ev.epic_id = ?2)
			OR EXISTS (SELECT 1 FROM requirement_images ri JOIN epic_requirements er ON er.version_id = ri.version_id WHERE ri.image_id = i.id AND er.epic_id = ?2))`, imageID, task.EpicID))
	case KindReview:
		im, err = scanImage(s.db.QueryRow(`SELECT DISTINCT i.id, i.file, i.original_name, i.content_type, i.size, i.width, i.height, i.sha256, i.created_at, i.who, '', 0, 0 FROM images i
			JOIN requirement_images ri ON ri.image_id = i.id JOIN epic_requirements er ON er.version_id = ri.version_id
			WHERE er.epic_id = ? AND i.id = ?`, task.EpicID, imageID))
	case KindPlan:
		im, err = scanImage(s.db.QueryRow(`SELECT DISTINCT i.id, i.file, i.original_name, i.content_type, i.size, i.width, i.height, i.sha256, i.created_at, i.who, '', 0, 0 FROM images i
			JOIN requirement_images ri ON ri.image_id = i.id JOIN run_versions rv ON rv.version_id = ri.version_id
			WHERE rv.run_id = ? AND i.id = ?`, runID, imageID))
	default:
		im, err = scanImage(s.db.QueryRow(`SELECT `+imageCols+` FROM images i
			JOIN message_images mi ON mi.image_id = i.id JOIN messages m ON m.id = mi.message_id
			JOIN tasks t ON t.session_id = m.session_id
			WHERE t.id = ? AND t.kind = 'write' AND (m.received_by_run IS NOT NULL OR m.author = 'worker') AND i.id = ?`, run.TaskID, imageID))
	}
	if err == sql.ErrNoRows && task.Kind == KindWrite {
		// A write run also gets the pictures on the project's requirements.
		im, err = scanImage(s.db.QueryRow(`SELECT DISTINCT i.id, i.file, i.original_name, i.content_type, i.size, i.width, i.height, i.sha256, i.created_at, i.who, '', 0, 0 FROM images i
			JOIN requirement_images ri ON ri.image_id = i.id JOIN requirement_versions v ON v.id = ri.version_id
			JOIN requirements r ON r.id = v.requirement_id JOIN tasks t ON t.project_id = r.project_id
			WHERE t.id = ? AND i.id = ?`, run.TaskID, imageID))
	}
	if err == sql.ErrNoRows {
		return im, ErrNotFound
	}
	return im, err
}

const plainImage = `SELECT i.id, i.file, i.original_name, i.content_type, i.size, i.width, i.height, i.sha256, i.created_at, i.who, '', 0, 0 FROM images i `

// insertMessageImages adds image rows and links them to a message in order.
// It returns the new image IDs in order.
func insertMessageImages(tx *sql.Tx, msgID int64, who string, images []Image, now string) ([]int64, error) {
	var ids []int64
	for i, im := range images {
		imgID, err := insertImage(tx, im, who, now)
		if err != nil {
			return nil, err
		}
		ids = append(ids, imgID)
		if _, err := tx.Exec(`INSERT INTO message_images(message_id, image_id, position, caption) VALUES (?, ?, ?, ?)`, msgID, imgID, i+1, im.Caption); err != nil {
			return nil, err
		}
	}
	return ids, nil
}

// insertImage adds one image row and returns its ID.
func insertImage(tx *sql.Tx, im Image, who, now string) (int64, error) {
	r, err := tx.Exec(`INSERT INTO images(file, original_name, content_type, size, width, height, sha256, created_at, who)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, im.File, CleanImageName(im.Name), im.ContentType, im.Size, im.Width, im.Height, im.SHA256, now, who)
	if err != nil {
		return 0, err
	}
	return r.LastInsertId()
}

// insertEpicImages adds an epic's diagrams in order.
func insertEpicImages(tx *sql.Tx, epicID int64, imgs []ReportImage, who, now string) error {
	for i, ri := range imgs {
		im := ri.image()
		id, err := insertImage(tx, im, who, now)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO epic_images(epic_id, image_id, position, caption) VALUES (?, ?, ?, ?)`, epicID, id, i+1, im.Caption); err != nil {
			return err
		}
	}
	return nil
}

const epicImageCols = `i.id, i.file, i.original_name, i.content_type, i.size, i.width, i.height, i.sha256, i.created_at, i.who, ei.caption, 0, 0`

// EpicImages returns an epic's diagrams in order.
func (s *Store) EpicImages(epicID int64) ([]Image, error) {
	rows, err := s.db.Query(`SELECT `+epicImageCols+` FROM images i JOIN epic_images ei ON ei.image_id = i.id
		WHERE ei.epic_id = ? ORDER BY ei.position`, epicID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Image
	for rows.Next() {
		im, err := scanImage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, im)
	}
	return out, rows.Err()
}

// EpicImage returns a diagram or a feedback image of the epic, or ErrNotFound.
func (s *Store) EpicImage(epicID, imageID int64) (Image, error) {
	im, err := scanImage(s.db.QueryRow(`SELECT `+epicImageCols+` FROM images i JOIN epic_images ei ON ei.image_id = i.id
		WHERE ei.epic_id = ? AND i.id = ?`, epicID, imageID))
	if err == sql.ErrNoRows {
		im, err = scanImage(s.db.QueryRow(`SELECT i.id, i.file, i.original_name, i.content_type, i.size, i.width, i.height, i.sha256, i.created_at, i.who, '', 0, 0
			FROM images i JOIN epic_event_images eei ON eei.image_id = i.id JOIN epic_events ev ON ev.id = eei.event_id
			WHERE ev.epic_id = ? AND i.id = ?`, epicID, imageID))
	}
	if err == sql.ErrNoRows {
		return im, ErrNotFound
	}
	return im, err
}

// SendBack is one send back of an epic: the feedback with its images.
type SendBack struct {
	At     string
	Who    string
	Text   string
	Images []Image
}

// EpicSendBacks returns an epic's send backs, oldest first. It uses the
// same events as a split claim's feedback.
func (s *Store) EpicSendBacks(epicID int64) ([]SendBack, error) {
	rows, err := s.db.Query(`SELECT id, at, who, note FROM epic_events
		WHERE epic_id = ? AND from_state IN ('review', 'accepted') AND to_state = 'approved' AND note <> '' ORDER BY id`, epicID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SendBack
	var ids []int64
	for rows.Next() {
		var id int64
		var sb SendBack
		if err := rows.Scan(&id, &sb.At, &sb.Who, &sb.Text); err != nil {
			return nil, err
		}
		ids = append(ids, id)
		out = append(out, sb)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	for i, id := range ids {
		ir, err := s.db.Query(`SELECT i.id, i.file, i.original_name, i.content_type, i.size, i.width, i.height, i.sha256, i.created_at, i.who, '', 0, 0
			FROM images i JOIN epic_event_images eei ON eei.image_id = i.id WHERE eei.event_id = ? ORDER BY eei.position`, id)
		if err != nil {
			return nil, err
		}
		for ir.Next() {
			im, err := scanImage(ir)
			if err != nil {
				ir.Close()
				return nil, err
			}
			out[i].Images = append(out[i].Images, im)
		}
		err = ir.Err()
		ir.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// MaxCaption is the longest image caption, in characters.
const MaxCaption = 200

// MaxReportImages is the most images in one reply.
const MaxReportImages = 10

// ReportImage is an image in a report. The worker sends Name, Caption and
// Data (base64). The web layer checks and saves it, then fills the rest and
// drops Data, so the stored and hashed report never holds bytes or the file's
// random name.
type ReportImage struct {
	Name    string `json:"name,omitempty"`
	Caption string `json:"caption"`
	Data    string `json:"data,omitempty"`
	SHA256  string `json:"sha256,omitempty"`

	File        string `json:"-"`
	ContentType string `json:"-"`
	Size        int64  `json:"-"`
	Width       int    `json:"-"`
	Height      int    `json:"-"`
}

// CheckCaption returns what is wrong with a caption, or "".
func CheckCaption(c string) string {
	switch {
	case strings.TrimSpace(c) == "":
		return "the caption is required"
	case strings.ContainsAny(c, "\r\n\u2028\u2029"):
		return "the caption must be one line"
	case utf8.RuneCountInString(c) > MaxCaption:
		return fmt.Sprintf("the caption is longer than %d characters", MaxCaption)
	}
	return ""
}

func (ri ReportImage) image() Image {
	return Image{File: ri.File, Name: ri.Name, ContentType: ri.ContentType, Size: ri.Size, Width: ri.Width,
		Height: ri.Height, SHA256: ri.SHA256, Caption: strings.TrimSpace(ri.Caption)}
}

// RunOpen says whether the worker holds a run that has neither ended nor
// expired. A foreign run gives ErrNotYourRun. A run that is over gives false,
// and SubmitReport then answers (a repeat, or 409).
func (s *Store) RunOpen(workerID, runID int64) (bool, error) {
	run, err := runByID(s.db, runID)
	if err != nil {
		return false, err
	}
	if run.WorkerID != workerID {
		return false, ErrNotYourRun
	}
	return run.EndedAt == "" && run.LeaseEnd > ts(s.Now()), nil
}

// UsedImageFiles returns which of the files an image row uses.
func (s *Store) UsedImageFiles(files []string) (map[string]bool, error) {
	used := map[string]bool{}
	for _, f := range files {
		var n int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM images WHERE file = ?`, f).Scan(&n); err != nil {
			return nil, err
		}
		used[f] = n > 0
	}
	return used, nil
}

// RequirementImage returns a picture on any version of the requirement, or
// ErrNotFound.
func (s *Store) RequirementImage(projectID, number, imageID int64) (Image, error) {
	im, err := scanImage(s.db.QueryRow(`SELECT i.id, i.file, i.original_name, i.content_type, i.size, i.width, i.height, i.sha256, i.created_at, i.who, '', 0, 0
		FROM images i WHERE i.id = ? AND EXISTS (SELECT 1 FROM requirement_images ri
			JOIN requirement_versions v ON v.id = ri.version_id JOIN requirements r ON r.id = v.requirement_id
			WHERE ri.image_id = i.id AND r.project_id = ? AND r.number = ?)`, imageID, projectID, number))
	if err == sql.ErrNoRows {
		return im, ErrNotFound
	}
	return im, err
}

// SessionImages is every image on the messages of one session, in message order.
type SessionImages struct {
	SessionID int64
	OpenedAt  string
	Images    []Image
}

// ProjectSessionImages lists the images in a project's sessions, newest
// session first, in message order. Sessions without images are left out.
func (s *Store) ProjectSessionImages(projectID int64) ([]SessionImages, error) {
	rows, err := s.db.Query(`SELECT ws.id, ws.opened_at, `+imageCols+` FROM message_images mi
		JOIN images i ON i.id = mi.image_id JOIN messages m ON m.id = mi.message_id
		JOIN writing_sessions ws ON ws.id = m.session_id
		WHERE ws.project_id = ? ORDER BY ws.id DESC, m.id, mi.position`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SessionImages
	for rows.Next() {
		var id int64
		var opened string
		var im Image
		if err := rows.Scan(&id, &opened, &im.ID, &im.File, &im.Name, &im.ContentType, &im.Size, &im.Width, &im.Height, &im.SHA256, &im.At, &im.Who, &im.Caption, &im.Offered, &im.Picked); err != nil {
			return nil, err
		}
		if len(out) == 0 || out[len(out)-1].SessionID != id {
			out = append(out, SessionImages{SessionID: id, OpenedAt: opened})
		}
		out[len(out)-1].Images = append(out[len(out)-1].Images, im)
	}
	return out, rows.Err()
}
