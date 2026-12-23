package store

import "testing"

func TestEpicToken(t *testing.T) {
	base := Epic{ID: 1, Title: "t", Goal: "g", Criteria: "c", TestNote: "n", Priority: 3,
		Requirements: []EpicRequirement{{VersionID: 5}}, DependsOn: []EpicRef{{ID: 9}}}
	tok := EpicToken(base)
	if EpicToken(base) != tok {
		t.Fatal("same epic, other token")
	}
	same := base
	same.State, same.Finished, same.Stuck = EpicApproved, 3, true
	if EpicToken(same) != tok {
		t.Error("state or worked-out values change the token")
	}
	muts := map[string]func(*Epic){
		"title":    func(e *Epic) { e.Title = "u" },
		"goal":     func(e *Epic) { e.Goal = "h" },
		"criteria": func(e *Epic) { e.Criteria = "d" },
		"note":     func(e *Epic) { e.TestNote = "m" },
		"priority": func(e *Epic) { e.Priority = 4 },
		"version":  func(e *Epic) { e.Requirements = []EpicRequirement{{VersionID: 6}} },
		"deps":     func(e *Epic) { e.DependsOn = nil },
		"boundary": func(e *Epic) { e.Title, e.Goal = "tg", "" },
	}
	for name, m := range muts {
		e := base
		m(&e)
		if EpicToken(e) == tok {
			t.Errorf("%s does not change the token", name)
		}
	}
}
