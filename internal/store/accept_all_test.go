package store

import (
	"os"
	"strings"
	"testing"
)

func TestDraftToken(t *testing.T) {
	base := func() Version {
		return Version{ID: 7, Title: "T", Text: "x", Priority: 3,
			Tests:    []Test{{Number: 1, Title: "a", How: "b", Expected: "c", Automatic: true}},
			Pictures: []Image{{ID: 4, Caption: "cap"}, {ID: 5}}}
	}
	want := DraftToken(base())
	if DraftToken(base()) != want {
		t.Fatal("token changes without a change")
	}
	for name, mod := range map[string]func(v *Version){
		"version":  func(v *Version) { v.ID = 8 },
		"title":    func(v *Version) { v.Title = "U" },
		"text":     func(v *Version) { v.Text = "y" },
		"priority": func(v *Version) { v.Priority = 2 },
		"number":   func(v *Version) { v.Tests[0].Number = 2 },
		"ttitle":   func(v *Version) { v.Tests[0].Title = "z" },
		"how":      func(v *Version) { v.Tests[0].How = "z" },
		"expected": func(v *Version) { v.Tests[0].Expected = "z" },
		"kind":     func(v *Version) { v.Tests[0].Automatic = false },
		"notest":   func(v *Version) { v.Tests = nil },
		"caption":  func(v *Version) { v.Pictures[0].Caption = "other" },
		"image":    func(v *Version) { v.Pictures[0].ID = 9 },
		"order":    func(v *Version) { v.Pictures[0], v.Pictures[1] = v.Pictures[1], v.Pictures[0] },
		"removed":  func(v *Version) { v.Pictures = v.Pictures[:1] },
	} {
		v := base()
		mod(&v)
		if DraftToken(v) == want {
			t.Errorf("token does not change with %s", name)
		}
	}
}

func okInput(title string) RequirementInput {
	return RequirementInput{Title: title, Text: "x", Priority: 3,
		Tests: []TestInput{{Title: "a", How: "b", Expected: "c", Kind: "automatic"}}}
}

func TestAcceptAllDrafts(t *testing.T) {
	s := openTestStore(t)
	pid, _ := s.CreateProject(Project{Name: "p", RepoURL: "r", BaseBranch: "main", TestApproach: "t"})
	n1, _ := s.SaveDraft(pid, okInput("One"), "user:1")
	n2, _ := s.SaveDraft(pid, okInput("Two"), "user:1")
	r1, _ := s.Requirement(pid, n1)
	r2, _ := s.Requirement(pid, n2)
	shown := []ShownDraft{{n1, DraftToken(*r1.Draft)}, {n2, DraftToken(*r2.Draft)}}

	// Two is edited after the page: it is left, One is approved.
	in := okInput("Two")
	in.Number, in.Text = n2, "changed"
	in.Tests[0].Number = r2.Draft.Tests[0].Number
	if _, err := s.SaveDraft(pid, in, "user:1"); err != nil {
		t.Fatal(err)
	}
	done, left, err := s.AcceptAllDrafts(pid, 0, shown, "user:1")
	if err != nil || len(done) != 1 || done[0] != n1 || len(left) != 1 || left[0].Number != n2 || left[0].Reason != LeftChanged {
		t.Fatalf("done %v left %+v err %v", done, left, err)
	}
	// Pressing again: One is no longer open; nothing else is approved.
	done, left, _ = s.AcceptAllDrafts(pid, 0, shown, "user:1")
	if len(done) != 0 || len(left) != 2 {
		t.Fatalf("second press: %v %+v", done, left)
	}
	if left[0].Reason != LeftClosed {
		t.Errorf("reason %q", left[0].Reason)
	}
	// A session scope never touches drafts that are not linked to it.
	r2, _ = s.Requirement(pid, n2)
	done, left, _ = s.AcceptAllDrafts(pid, 99, []ShownDraft{{n2, DraftToken(*r2.Draft)}}, "user:1")
	if len(done) != 0 || len(left) != 0 {
		t.Fatalf("foreign session: %v %+v", done, left)
	}
}

func TestAcceptAllNeverApprovesUnseenVersion(t *testing.T) {
	s := openTestStore(t)
	pid, _ := s.CreateProject(Project{Name: "p", RepoURL: "r", BaseBranch: "main", TestApproach: "t"})
	n, _ := s.SaveDraft(pid, okInput("One"), "user:1")
	r, _ := s.Requirement(pid, n)
	shown := []ShownDraft{{n, DraftToken(*r.Draft)}}
	done := make(chan bool)
	go func() {
		in := okInput("One")
		in.Number, in.Text = n, "edited at the same moment"
		in.Tests[0].Number = r.Draft.Tests[0].Number
		s.SaveDraft(pid, in, "user:1")
		done <- true
	}()
	approved, _, err := s.AcceptAllDrafts(pid, 0, shown, "user:1")
	<-done
	if err != nil {
		t.Fatal(err)
	}
	got, _ := s.Requirement(pid, n)
	if len(approved) == 1 {
		// the approval came first: it is the shown text
		if got.Approved == nil || got.Approved.Text != "x" {
			t.Fatalf("approved %+v", got.Approved)
		}
	} else if got.Draft == nil || got.Approved != nil {
		t.Fatalf("edited version approved: %+v", got)
	}
}

func TestSessionDraftsBackfill(t *testing.T) {
	s := openTestStore(t)
	pid, _ := s.CreateProject(Project{Name: "p", RepoURL: "r", BaseBranch: "main", TestApproach: "t"})
	wid, _, _ := s.CreateWorker("w")
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := s.db.Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`INSERT INTO writing_sessions(id, project_id, worker_id, opened_at, closed_at, last_activity_at) VALUES (1, ?, ?, '2026-12-01T10:00:00.000Z', '2026-12-01T10:05:00.000Z', '2026-12-01T10:05:00.000Z')`, pid, wid)
	exec(`INSERT INTO writing_sessions(id, project_id, worker_id, opened_at, last_activity_at) VALUES (2, ?, ?, '2026-12-01T10:06:00.000Z', '2026-12-01T10:06:00.000Z')`, pid, wid)
	for i, st := range []string{"2026-12-01T10:00:00.000Z", "2026-12-01T10:10:00.000Z"} {
		exec(`INSERT INTO tasks(id, kind, project_id, session_id, state, created_at) VALUES (?, 'write', ?, ?, 'done', ?)`, i+1, pid, i+1, st)
		exec(`INSERT INTO runs(id, task_id, worker_id, slot, started_at, lease_end, ended_at, outcome) VALUES (?, ?, ?, 'work', ?, ?, ?, 'success')`, i+1, i+1, wid, st, st, st)
	}
	exec(`INSERT INTO requirements(id, project_id, number, created_at) VALUES (1, ?, 1, 'x'), (2, ?, 2, 'x'), (3, ?, 3, 'x')`, pid, pid, pid)
	for i := 1; i <= 3; i++ {
		exec(`INSERT INTO requirement_versions(id, requirement_id, version, state, title, body, priority, created_at, created_by, updated_at, updated_by) VALUES (?, ?, 1, 'draft', 't', 'b', 3, 'x', 'x', 'x', 'x')`, i, i)
	}
	ev := func(v int64, action, at, who string) {
		exec(`INSERT INTO requirement_events(requirement_id, version_id, action, at, who) VALUES (?, ?, ?, ?, ?)`, v, v, action, at, who)
	}
	ev(1, "created", "2026-12-01T10:00:00.250Z", "worker:1") // a ms after the run started: session 1
	ev(2, "created", "2026-12-01T10:10:00.300Z", "worker:1") // session 2
	ev(2, "edited", "2026-12-01T10:12:00.000Z", "user:1")    // the human: no new link
	ev(3, "created", "2026-12-01T10:20:00.000Z", "user:1")   // by hand: no link

	mig, err := os.ReadFile("schema/0017_session_drafts.sql")
	if err != nil {
		t.Fatal(err)
	}
	i := strings.Index(string(mig), "INSERT OR IGNORE")
	exec(`DELETE FROM session_drafts`)
	exec(string(mig)[i:])

	for sid, want := range map[int64][]int64{1: {1}, 2: {2}} {
		got, _ := s.SessionDraftVersions(sid)
		if len(got) != len(want) || !got[want[0]] {
			t.Errorf("session %d: %v, want %v", sid, got, want)
		}
	}
}
