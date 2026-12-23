package store

import (
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"
)

// MaxQuestion is the longest question of a choice, in characters.
const MaxQuestion = 500

// MaxComment is the longest comment on an answer to a choice, in characters.
const MaxComment = 20000

// ReportChoice is a write report's question offering some of its images.
// Images are 1-based places in the report's images.
type ReportChoice struct {
	Question string `json:"question"`
	Images   []int  `json:"images"`
}

// MessageChoice is the choice on a worker message (RQ-24).
type MessageChoice struct {
	Question string
	Offered  []int64 // image IDs, in order
	Answered bool
	Picked   []int64 // image IDs; empty after "none"
	// AnswerMessageID is the human message that answered, or 0.
	AnswerMessageID int64
}

// checkChoice lists what is wrong with a report's choice.
func checkChoice(kind string, rep *Report) []string {
	if rep.Choice == nil {
		return nil
	}
	if kind != KindWrite || rep.Outcome != OutcomeSuccess {
		return []string{"only a successful write report can carry a choice"}
	}
	var p []string
	cc := *rep.Choice // a copy: the caller's report stays as sent
	rep.Choice = &cc
	c := rep.Choice
	c.Question = strings.TrimSpace(c.Question)
	switch {
	case c.Question == "":
		p = append(p, "choice: the question is required")
	case utf8.RuneCountInString(c.Question) > MaxQuestion:
		p = append(p, fmt.Sprintf("choice: the question is longer than %d characters", MaxQuestion))
	}
	seen := map[int]bool{}
	for _, n := range c.Images {
		switch {
		case n < 1 || n > len(rep.Images):
			p = append(p, fmt.Sprintf("choice: image %d is not one of the report's %d images", n, len(rep.Images)))
		case seen[n]:
			p = append(p, fmt.Sprintf("choice: image %d is offered twice", n))
		}
		seen[n] = true
	}
	if len(c.Images) < 2 {
		p = append(p, "choice: offer at least two images")
	}
	return p
}

// saveChoice stores a reply's choice. ids are the IDs of the reply's images,
// in order.
func saveChoice(tx *sql.Tx, msgID int64, c *ReportChoice, ids []int64) error {
	if c == nil {
		return nil
	}
	if _, err := tx.Exec(`INSERT INTO image_choices(message_id, question) VALUES (?, ?)`, msgID, c.Question); err != nil {
		return err
	}
	for _, n := range c.Images {
		if _, err := tx.Exec(`UPDATE message_images SET offered = 1 WHERE message_id = ? AND image_id = ?`, msgID, ids[n-1]); err != nil {
			return err
		}
	}
	return nil
}

// messageChoices returns a session's choices by message.
func messageChoices(q querier, sessionID int64) (map[int64]*MessageChoice, error) {
	rows, err := q.Query(`SELECT c.message_id, c.question, COALESCE(c.answer_message_id, 0)
		FROM image_choices c JOIN messages m ON m.id = c.message_id WHERE m.session_id = ?`, sessionID)
	if err != nil {
		return nil, err
	}
	out := map[int64]*MessageChoice{}
	for rows.Next() {
		var id int64
		c := &MessageChoice{Offered: []int64{}, Picked: []int64{}}
		if err := rows.Scan(&id, &c.Question, &c.AnswerMessageID); err != nil {
			rows.Close()
			return nil, err
		}
		c.Answered = c.AnswerMessageID != 0
		out[id] = c
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return out, nil
	}
	imgs, err := q.Query(`SELECT mi.message_id, mi.image_id, mi.offered, mi.picked FROM message_images mi
		JOIN messages m ON m.id = mi.message_id WHERE m.session_id = ? AND mi.offered = 1 ORDER BY mi.message_id, mi.position`, sessionID)
	if err != nil {
		return nil, err
	}
	defer imgs.Close()
	for imgs.Next() {
		var mid, iid int64
		var offered, picked bool
		if err := imgs.Scan(&mid, &iid, &offered, &picked); err != nil {
			return nil, err
		}
		if c := out[mid]; c != nil {
			c.Offered = append(c.Offered, iid)
			if picked {
				c.Picked = append(c.Picked, iid)
			}
		}
	}
	return out, imgs.Err()
}

// ChoiceAnswer is the human's answer to a choice.
type ChoiceAnswer struct {
	Picks   []int64 // image IDs
	None    bool    // "None of these": wins over Picks
	Comment string
}

// AnswerChoice answers an unanswered choice in an open session. In one
// transaction it adds the human message, marks the picks, links the answer
// and makes sure there is a write task. It returns the allocated worker, to
// wake. ErrNotFound: no such message in the session, or it offers nothing.
func (s *Store) AnswerChoice(sessionID, messageID int64, who string, a ChoiceAnswer) (int64, error) {
	comment := strings.TrimSpace(a.Comment)
	if utf8.RuneCountInString(comment) > MaxComment {
		return 0, &ValidationError{Problems: []string{fmt.Sprintf("the comment is longer than %d characters", MaxComment)}}
	}
	var workerID int64
	err := s.write(func(tx *sql.Tx) error {
		ss, err := sessionByID(tx, sessionID)
		if err != nil {
			return err
		}
		var question string
		var answer sql.NullInt64
		err = tx.QueryRow(`SELECT c.question, c.answer_message_id FROM image_choices c JOIN messages m ON m.id = c.message_id
			WHERE c.message_id = ? AND m.session_id = ?`, messageID, sessionID).Scan(&question, &answer)
		if err == sql.ErrNoRows {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if !ss.Open() {
			return conflict("the session is closed; reopen it to answer")
		}
		if answer.Valid {
			return conflict("this choice has already been answered; write a message instead")
		}
		type offer struct {
			id      int64
			caption string
		}
		rows, err := tx.Query(`SELECT mi.image_id, mi.caption FROM message_images mi WHERE mi.message_id = ? AND mi.offered = 1 ORDER BY mi.position`, messageID)
		if err != nil {
			return err
		}
		var offers []offer
		for rows.Next() {
			var o offer
			if err := rows.Scan(&o.id, &o.caption); err != nil {
				rows.Close()
				return err
			}
			offers = append(offers, o)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		var picked []int // places in offers
		if !a.None {
			if len(a.Picks) == 0 {
				return &ValidationError{Problems: []string{"tick an image, or choose None of these"}}
			}
			want := map[int64]bool{}
			for _, id := range a.Picks {
				want[id] = true
			}
			for i, o := range offers {
				if want[o.id] {
					picked = append(picked, i)
					delete(want, o.id)
				}
			}
			if len(want) > 0 {
				return &ValidationError{Problems: []string{"an image you ticked was not offered by this question"}}
			}
		}
		body := choiceText(question, comment, len(offers), picked, func(i int) string { return offers[i].caption })
		now := ts(s.Now())
		workerID = ss.WorkerID
		ansID, err := addHumanMessage(tx, ss, who, body, nil, now)
		if err != nil {
			return err
		}
		for _, i := range picked {
			if _, err := tx.Exec(`UPDATE message_images SET picked = 1 WHERE message_id = ? AND image_id = ?`, messageID, offers[i].id); err != nil {
				return err
			}
		}
		_, err = tx.Exec(`UPDATE image_choices SET answer_message_id = ? WHERE message_id = ? AND answer_message_id IS NULL`, ansID, messageID)
		return err
	})
	return workerID, err
}

// choiceText is the message a worker reads for an answer, so any worker
// understands it. picked holds 0-based places among the offered images.
func choiceText(question, comment string, total int, picked []int, caption func(int) string) string {
	sort.Ints(picked)
	var text string
	if len(picked) == 0 {
		text = fmt.Sprintf("Picked none of the %d images for: %s", total, question)
	} else {
		nums := make([]string, len(picked))
		caps := make([]string, len(picked))
		for i, p := range picked {
			nums[i] = fmt.Sprint(p + 1)
			caps[i] = fmt.Sprintf("%q", caption(p))
		}
		which := "image " + nums[0]
		if len(nums) > 1 {
			which = "images " + strings.Join(nums[:len(nums)-1], ", ") + " and " + nums[len(nums)-1]
		}
		text = fmt.Sprintf("Picked %s of %d (%s) for: %s", which, total, strings.Join(caps, ", "), question)
	}
	if comment != "" {
		text += "\n\n" + comment
	}
	return text
}
