package store

import (
	"database/sql"
	"fmt"
	"strings"
)

// Limits of a review's pictures (E16).
const (
	MaxReviewScreenshots = 40
	// MaxRunImages is 40 pictures, the first answer and 3 corrections.
	MaxRunImages = 160
)

// Screenshot sizes.
const (
	SizePhone    = "phone"
	SizeComputer = "computer"
)

// ReviewScreenshotInput is one screenshot of a review report. Image and
// Before are image IDs uploaded by the run; Before is 0 for a new view.
type ReviewScreenshotInput struct {
	Caption string `json:"caption"`
	Size    string `json:"size"`
	Image   int64  `json:"image"`
	Before  int64  `json:"before,omitempty"`
	NewView bool   `json:"new_view,omitempty"`
}

// ReviewShot is a stored screenshot with the facts of its pictures.
type ReviewShot struct {
	Number  int // from 1
	Caption string
	Size    string
	After   Image
	Before  *Image // nil for a new view
	NewView bool
}

// CanUploadImage says whether a worker may upload a picture to a run: it
// holds the run, the lease has not ended and the task is a review.
func (s *Store) CanUploadImage(workerID, runID int64) error {
	return canUpload(s.db, workerID, runID, ts(s.Now()))
}

func canUpload(q querier, workerID, runID int64, now string) error {
	run, err := runByID(q, runID)
	if err != nil {
		return err
	}
	if run.WorkerID != workerID {
		return ErrNotYourRun
	}
	if run.EndedAt != "" {
		return &RunEndedError{Reason: endedReason(run.Outcome)}
	}
	if run.LeaseEnd <= now {
		return &RunEndedError{Reason: "expired"}
	}
	task, err := taskByID(q, run.TaskID)
	if err != nil {
		return err
	}
	if task.Kind != KindReview {
		return ErrNotFound
	}
	return nil
}

// RecordRunImage records a picture uploaded to a run. The same bytes again
// in the run return the first image, with existed true: the caller then
// discards its new file. At most MaxRunImages pictures per run.
func (s *Store) RecordRunImage(workerID, runID int64, im Image) (out Image, existed bool, err error) {
	err = s.write(func(tx *sql.Tx) error {
		now := ts(s.Now())
		if err := canUpload(tx, workerID, runID, now); err != nil {
			return err
		}
		first, err := scanImage(tx.QueryRow(`SELECT `+reviewImageCols+` FROM images i JOIN run_images r ON r.image_id = i.id
			WHERE r.run_id = ? AND r.sha256 = ?`, runID, im.SHA256))
		if err == nil {
			out, existed = first, true
			return nil
		}
		if err != sql.ErrNoRows {
			return err
		}
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM run_images WHERE run_id = ?`, runID).Scan(&n); err != nil {
			return err
		}
		if n >= MaxRunImages {
			return &ValidationError{Problems: []string{fmt.Sprintf("this run has uploaded %d pictures already, which is the most", MaxRunImages)}}
		}
		who := WorkerActor(workerID)
		r, err := tx.Exec(`INSERT INTO images(file, original_name, content_type, size, width, height, sha256, created_at, who)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, im.File, CleanImageName(im.Name), im.ContentType, im.Size, im.Width, im.Height, im.SHA256, now, who)
		if err != nil {
			return err
		}
		id, err := r.LastInsertId()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO run_images(run_id, image_id, sha256) VALUES (?, ?, ?)`, runID, id, im.SHA256); err != nil {
			return err
		}
		out = im
		out.ID, out.Name, out.At, out.Who = id, CleanImageName(im.Name), now, who
		return nil
	})
	return out, existed, err
}

// checkScreenshotFields checks what a screenshot says by itself, and that
// the report has screenshots or a reason, not both.
func checkScreenshotFields(rep *Report) []string {
	var p []string
	rep.NoScreenshots = strings.TrimSpace(rep.NoScreenshots)
	if len(rep.Screenshots) > 0 && rep.NoScreenshots != "" {
		p = append(p, "screenshots: give screenshots or a reason why there are none (no_screenshots), not both")
	}
	if len(rep.Screenshots) == 0 && rep.NoScreenshots == "" {
		p = append(p, "screenshots: give screenshots with captions, or say in no_screenshots why there are none. A worker from before this change can't send them: update the worker.")
	}
	if len(rep.Screenshots) > MaxReviewScreenshots {
		p = append(p, fmt.Sprintf("screenshots: %d screenshots, at most %d", len(rep.Screenshots), MaxReviewScreenshots))
	}
	for i := range rep.Screenshots {
		sc := &rep.Screenshots[i]
		sc.Caption, sc.Size = strings.TrimSpace(sc.Caption), strings.TrimSpace(sc.Size)
		name := fmt.Sprintf("screenshot %d %q", i+1, sc.Caption)
		switch {
		case sc.Caption == "":
			p = append(p, fmt.Sprintf("screenshot %d: the caption is empty", i+1))
			continue
		case sc.Size != SizePhone && sc.Size != SizeComputer:
			p = append(p, fmt.Sprintf("%s: size must be \"phone\" or \"computer\"", name))
		}
		switch {
		case sc.Before != 0 && sc.NewView:
			p = append(p, fmt.Sprintf("%s: has a before picture and is marked as a new view; give one of them", name))
		case sc.Before == 0 && !sc.NewView:
			p = append(p, fmt.Sprintf("%s: no before picture and not marked as a new view", name))
		}
	}
	return p
}

// checkScreenshotImages checks that every picture was uploaded by the run,
// and that before and after have the same pixel width.
func checkScreenshotImages(q querier, runID int64, shots []ReviewScreenshotInput) ([]string, error) {
	var p []string
	width := func(id int64) (int, bool, error) {
		var w int
		err := q.QueryRow(`SELECT i.width FROM images i JOIN run_images r ON r.image_id = i.id WHERE r.run_id = ? AND i.id = ?`, runID, id).Scan(&w)
		if err == sql.ErrNoRows {
			return 0, false, nil
		}
		return w, err == nil, err
	}
	for i, sc := range shots {
		if strings.TrimSpace(sc.Caption) == "" {
			continue
		}
		name := fmt.Sprintf("screenshot %d %q", i+1, sc.Caption)
		aw, ok, err := width(sc.Image)
		if err != nil {
			return nil, err
		}
		if !ok {
			p = append(p, fmt.Sprintf("%s: the picture was not uploaded by this run", name))
		}
		if sc.Before == 0 {
			continue
		}
		bw, bok, err := width(sc.Before)
		if err != nil {
			return nil, err
		}
		if !bok {
			p = append(p, fmt.Sprintf("%s: the before picture was not uploaded by this run", name))
		}
		if ok && bok && aw != bw {
			p = append(p, fmt.Sprintf("%s: before is %d px wide and after %d px; take both in the same size", name, bw, aw))
		}
	}
	return p, nil
}

func storeScreenshots(tx *sql.Tx, runID int64, rep *Report) error {
	for i, sc := range rep.Screenshots {
		var before any
		if sc.Before != 0 {
			before = sc.Before
		}
		if _, err := tx.Exec(`INSERT INTO review_screenshots(run_id, position, caption, size, image_id, before_id, new_view) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			runID, i+1, clipText(sc.Caption, 500), sc.Size, sc.Image, before, sc.NewView); err != nil {
			return err
		}
	}
	if rep.NoScreenshots != "" {
		if _, err := tx.Exec(`INSERT INTO review_no_screenshots(run_id, reason) VALUES (?, ?)`, runID, clipText(rep.NoScreenshots, 4000)); err != nil {
			return err
		}
	}
	return nil
}

// reviewScreenshots reads a review run's screenshots and its reason.
func (s *Store) reviewScreenshots(runID int64) ([]ReviewShot, string, error) {
	rows, err := s.db.Query(`SELECT sc.position, sc.caption, sc.size, sc.new_view, sc.before_id,
		`+strings.ReplaceAll(reviewImageCols, "i.", "a.")+`
		FROM review_screenshots sc JOIN images a ON a.id = sc.image_id
		WHERE sc.run_id = ? ORDER BY sc.position`, runID)
	if err != nil {
		return nil, "", err
	}
	var out []ReviewShot
	var befores []sql.NullInt64
	for rows.Next() {
		var sh ReviewShot
		var b sql.NullInt64
		a := &sh.After
		if err := rows.Scan(&sh.Number, &sh.Caption, &sh.Size, &sh.NewView, &b,
			&a.ID, &a.File, &a.Name, &a.ContentType, &a.Size, &a.Width, &a.Height, &a.SHA256, &a.At, &a.Who, &a.Caption, &a.Offered, &a.Picked); err != nil {
			rows.Close()
			return nil, "", err
		}
		out = append(out, sh)
		befores = append(befores, b)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	for i, b := range befores {
		if !b.Valid {
			continue
		}
		im, err := scanImage(s.db.QueryRow(`SELECT `+reviewImageCols+` FROM images i WHERE i.id = ?`, b.Int64))
		if err != nil {
			return nil, "", err
		}
		out[i].Before = &im
	}
	var reason string
	err = s.db.QueryRow(`SELECT reason FROM review_no_screenshots WHERE run_id = ?`, runID).Scan(&reason)
	if err != nil && err != sql.ErrNoRows {
		return nil, "", err
	}
	return out, reason, nil
}

// ReviewImage returns an image that is on a screenshot (after or before)
// of a review of the epic, or ErrNotFound.
func (s *Store) ReviewImage(epicID, imageID int64) (Image, error) {
	im, err := scanImage(s.db.QueryRow(`SELECT `+reviewImageCols+` FROM images i WHERE i.id = ? AND EXISTS (
		SELECT 1 FROM review_screenshots sc JOIN runs r ON r.id = sc.run_id JOIN tasks t ON t.id = r.task_id
		WHERE t.epic_id = ? AND t.kind = 'review' AND (sc.image_id = i.id OR sc.before_id = i.id))`, imageID, epicID))
	if err == sql.ErrNoRows {
		return im, ErrNotFound
	}
	return im, err
}

// reviewImageCols is imageCols for an image that is not on a message: no
// caption of its own, nothing offered or picked.
const reviewImageCols = `i.id, i.file, i.original_name, i.content_type, i.size, i.width, i.height, i.sha256, i.created_at, i.who, '', 0, 0`
