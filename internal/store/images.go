package store

import (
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
		now := ts(s.Now())
		res, err := tx.Exec(`INSERT INTO messages(session_id, author, who, body, created_at) VALUES (?, 'human', ?, ?, ?)`, sessionID, who, body, now)
		if err != nil {
			return err
		}
		msgID, err := res.LastInsertId()
		if err != nil {
			return err
		}
		for i, im := range images {
			r, err := tx.Exec(`INSERT INTO images(file, original_name, content_type, size, width, height, sha256, created_at, who)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, im.File, CleanImageName(im.Name), im.ContentType, im.Size, im.Width, im.Height, im.SHA256, now, who)
			if err != nil {
				return err
			}
			imgID, err := r.LastInsertId()
			if err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO message_images(message_id, image_id, position) VALUES (?, ?, ?)`, msgID, imgID, i+1); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`UPDATE writing_sessions SET last_activity_at = ? WHERE id = ?`, now, sessionID); err != nil {
			return err
		}
		task, err := openWriteTask(tx, sessionID)
		if err != nil || task != nil {
			return err
		}
		_, err = createTask(tx, KindWrite, ss.ProjectID, sessionID, who, now)
		return err
	})
	return workerID, err
}

const imageCols = `i.id, i.file, i.original_name, i.content_type, i.size, i.width, i.height, i.sha256, i.created_at, i.who`

func scanImage(row interface{ Scan(...any) error }) (Image, error) {
	var im Image
	err := row.Scan(&im.ID, &im.File, &im.Name, &im.ContentType, &im.Size, &im.Width, &im.Height, &im.SHA256, &im.At, &im.Who)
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
		if err := rows.Scan(&mid, &im.ID, &im.File, &im.Name, &im.ContentType, &im.Size, &im.Width, &im.Height, &im.SHA256, &im.At, &im.Who); err != nil {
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
	im, err := scanImage(s.db.QueryRow(`SELECT `+imageCols+` FROM images i
		JOIN message_images mi ON mi.image_id = i.id JOIN messages m ON m.id = mi.message_id
		JOIN tasks t ON t.session_id = m.session_id
		WHERE t.id = ? AND t.kind = 'write' AND m.received_by_run IS NOT NULL AND i.id = ?`, run.TaskID, imageID))
	if err == sql.ErrNoRows {
		return im, ErrNotFound
	}
	return im, err
}
