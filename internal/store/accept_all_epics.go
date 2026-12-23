package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
)

// EpicToken is a hash of what the human approves in an epic: ID, title,
// goal, criteria, test note, priority, the linked requirement versions and
// the epics it depends on. State and worked-out values are left out.
func EpicToken(e Epic) string {
	d := struct {
		ID                          int64
		Title, Goal, Criteria, Note string
		Priority                    int
		Versions, Deps              []int64
	}{ID: e.ID, Title: e.Title, Goal: e.Goal, Criteria: e.Criteria, Note: e.TestNote, Priority: e.Priority,
		Versions: []int64{}, Deps: []int64{}}
	for _, r := range e.Requirements {
		d.Versions = append(d.Versions, r.VersionID)
	}
	for _, r := range e.DependsOn {
		d.Deps = append(d.Deps, r.ID)
	}
	b, _ := json.Marshal(d)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// ShownEpic is one proposed epic as the Epics page showed it.
type ShownEpic struct {
	Number int64
	Token  string
}

// LeftEpic is an epic that ApproveAllEpics did not approve.
type LeftEpic struct {
	Number int64
	ID     int64
	Title  string
	Reason string
}

// Reasons an epic is left, besides LeftChanged and LeftNew.
const LeftNotProposed = "it is no longer proposed"

// ApproveAllEpics approves the shown proposed epics of a project that are
// unchanged, in one transaction. Left epics are results, not errors.
func (s *Store) ApproveAllEpics(projectID int64, shown []ShownEpic, who string) (approved []int64, left []LeftEpic, err error) {
	limits, err := s.Limits()
	if err != nil {
		return nil, nil, err
	}
	err = s.write(func(tx *sql.Tx) error {
		approved, left = nil, nil
		es, err := loadEpics(tx, projectID, 0)
		if err != nil {
			return err
		}
		byNum := map[int64]Epic{}
		for _, e := range es {
			byNum[e.Number] = e
		}
		now := ts(s.Now())
		done := map[int64]bool{}
		for _, sh := range shown {
			e, ok := byNum[sh.Number]
			if !ok || done[sh.Number] {
				continue
			}
			done[sh.Number] = true
			switch {
			case e.State != EpicProposed:
				left = append(left, LeftEpic{e.Number, e.ID, e.Title, LeftNotProposed})
			case EpicToken(e) != sh.Token:
				left = append(left, LeftEpic{e.Number, e.ID, e.Title, LeftChanged})
			default:
				if err := approveEpicTx(tx, e, limits.RoundLimit, who, now); err != nil {
					return err
				}
				if err := refreshReadiness(tx, e.ProjectID, who, now); err != nil {
					return err
				}
				approved = append(approved, e.Number)
			}
		}
		for _, e := range es {
			if e.State == EpicProposed && !done[e.Number] {
				left = append(left, LeftEpic{e.Number, e.ID, e.Title, LeftNew})
			}
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return approved, left, nil
}
