package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
)

// Reasons a draft is left by AcceptAllDrafts.
const (
	LeftChanged = "it has changed since the page was shown"
	LeftNoTest  = "it has no test"
	LeftClosed  = "it is no longer open"
	LeftNew     = "it is new since the page was shown"
)

// DraftToken is a hash of what the human can approve in a draft version:
// text, priority, tests and pictures. Two reads of the same content give
// the same token, and any change gives another one.
func DraftToken(v Version) string {
	type test struct {
		Number                     int64
		Title, How, Expected, Kind string
	}
	type pic struct {
		Image   int64
		Caption string
	}
	d := struct {
		Version  int64
		Title    string
		Text     string
		Priority int
		Tests    []test
		Pictures []pic
	}{Version: v.ID, Title: v.Title, Text: v.Text, Priority: v.Priority, Tests: []test{}, Pictures: []pic{}}
	for _, t := range v.Tests {
		d.Tests = append(d.Tests, test{t.Number, t.Title, t.How, t.Expected, t.Kind()})
	}
	for _, p := range v.Pictures {
		d.Pictures = append(d.Pictures, pic{p.ID, p.Caption})
	}
	b, _ := json.Marshal(d)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// ShownDraft is one draft as a page showed it.
type ShownDraft struct {
	Number int64
	Token  string
}

// LeftDraft is a draft that AcceptAllDrafts did not approve.
type LeftDraft struct {
	Number int64
	Title  string
	Reason string
}

// SessionDraftVersions returns the draft version IDs linked to a session.
func (s *Store) SessionDraftVersions(sessionID int64) (map[int64]bool, error) {
	return sessionVersions(s.db, sessionID)
}

func sessionVersions(q querier, sessionID int64) (map[int64]bool, error) {
	rows, err := q.Query(`SELECT version_id FROM session_drafts WHERE session_id = ?`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// AcceptAllDrafts approves the shown drafts that are unchanged, open and
// have a test, in one transaction. sessionID 0 means the whole project;
// otherwise only drafts linked to that session count. A left draft is a
// result, never an error.
func (s *Store) AcceptAllDrafts(projectID, sessionID int64, shown []ShownDraft, who string) (approved []int64, left []LeftDraft, err error) {
	err = s.write(func(tx *sql.Tx) error {
		approved, left = nil, nil
		rs, err := loadRequirements(tx, projectID, 0)
		if err != nil {
			return err
		}
		var linked map[int64]bool
		if sessionID != 0 {
			if linked, err = sessionVersions(tx, sessionID); err != nil {
				return err
			}
		}
		byNum := map[int64]Requirement{}
		for _, r := range rs {
			byNum[r.Number] = r
		}
		inScope := func(r Requirement) bool {
			return r.Draft != nil && (sessionID == 0 || linked[r.Draft.ID])
		}
		now := ts(s.Now())
		done := map[int64]bool{}
		for _, sh := range shown {
			if done[sh.Number] {
				continue
			}
			done[sh.Number] = true
			r, ok := byNum[sh.Number]
			if !ok || (r.Draft != nil && !inScope(r)) {
				continue // not from this project or session: never touched
			}
			title := ""
			if r.Draft != nil {
				title = r.Draft.Title
			} else if len(r.Versions) > 0 {
				title = r.Versions[0].Title
			}
			switch {
			case r.Draft == nil:
				left = append(left, LeftDraft{sh.Number, title, LeftClosed})
			case DraftToken(*r.Draft) != sh.Token:
				left = append(left, LeftDraft{sh.Number, title, LeftChanged})
			case len(r.Draft.Tests) == 0:
				left = append(left, LeftDraft{sh.Number, title, LeftNoTest})
			default:
				if err := approveDraftTx(tx, r, now, who); err != nil {
					return err
				}
				approved = append(approved, sh.Number)
			}
		}
		for _, r := range rs {
			if inScope(r) && !done[r.Number] {
				left = append(left, LeftDraft{r.Number, r.Draft.Title, LeftNew})
			}
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return approved, left, nil
}
