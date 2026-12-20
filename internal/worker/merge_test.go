package worker_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/store"
)

// accepted is an accepted epic with a ready merge task: its branch is a
// commit ahead of where it started, and it has a done and a cancelled
// build task, each with a rescue branch.
type accepted struct {
	eid, mergeID  int64
	branch        string
	commit        string
	rescueOfBuild []string
}

// acceptedEpic adds one, its branch starting at from.
func (e *env) acceptedEpic(number int, from, file, text string, priority int) accepted {
	e.t.Helper()
	a := accepted{branch: "epic/" + strconv.Itoa(number) + "-work"}
	gitIn(e.t, e.repo, "branch", a.branch, from)
	a.commit = e.commitOn(a.branch, file, text)
	now := store.Stamp(e.clk.Now())
	db := e.st // writes take the store's lock: the worker may be claiming
	res, err := db.ExecLocked(`INSERT INTO epics(project_id, number, state, title, goal, criteria, test_note, priority, branch, accepted_commit, created_at)
		VALUES (?, ?, 'accepted', 'Saving', 'A game that saves', 'Saving works', 'unit tests', ?, ?, ?, ?)`, e.pid, number, priority, a.branch, a.commit, now)
	if err != nil {
		e.t.Fatal(err)
	}
	a.eid, _ = res.LastInsertId()
	for _, state := range []string{"done", "cancelled"} {
		res, err := db.ExecLocked(`INSERT INTO tasks(kind, project_id, epic_id, title, brief, criteria, state, priority, created_at)
			VALUES ('build', ?, ?, 'Save', 'Save it', 'it works', ?, 3, ?)`, e.pid, a.eid, state, now)
		if err != nil {
			e.t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		a.rescueOfBuild = append(a.rescueOfBuild, "factory/t"+itoa(id))
		gitIn(e.t, e.repo, "branch", "factory/t"+itoa(id), a.commit)
	}
	res, err = db.ExecLocked(`INSERT INTO tasks(kind, project_id, epic_id, state, priority, created_at) VALUES ('merge', ?, ?, 'ready', 3, ?)`, e.pid, a.eid, now)
	if err != nil {
		e.t.Fatal(err)
	}
	a.mergeID, _ = res.LastInsertId()
	return a
}

// mergeSetup is an env with no writing session whose repo takes pushes to
// main, with accepted epic E1 and another epic's rescue branch.
type mergeSetup struct {
	*env
	accepted
	base        string // main's tip when E1 was accepted
	otherRescue string
}

func newMergeSetup(t *testing.T) *mergeSetup {
	t.Helper()
	e := newEnv(t)
	if err := e.st.CloseSession(e.sid, "user:1"); err != nil {
		t.Fatal(err)
	}
	return setUpMerge(e)
}

func setUpMerge(e *env) *mergeSetup {
	gitIn(e.t, e.repo, "config", "receive.denyCurrentBranch", "updateInstead")
	m := &mergeSetup{env: e, base: e.tip("main"), otherRescue: "factory/t999"}
	m.accepted = e.acceptedEpic(1, "main", "save.js", "saved\n", 3)
	gitIn(e.t, e.repo, "branch", m.otherRescue, "main")
	return m
}

// withClaude is what the last run of a task reported in with_claude.
func (e *env) withClaude(task int64) string {
	e.t.Helper()
	var v string
	if err := e.st.DB().QueryRow(`SELECT COALESCE(CAST(with_claude AS TEXT), 'none') FROM runs WHERE task_id = ? ORDER BY id DESC LIMIT 1`, task).Scan(&v); err != nil {
		e.t.Fatal(err)
	}
	return v
}

// tip is a branch's commit in the project's repo, or "".
func (e *env) tip(branch string) string {
	out, err := exec.Command("git", "-C", e.repo, "rev-parse", "--verify", "-q", "refs/heads/"+branch).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// commitOn commits a file on a branch of the project's repo without
// touching its checkout, and returns the commit.
func (e *env) commitOn(branch, file, text string) string {
	e.t.Helper()
	wt := e.repo // main is checked out there
	if branch != "main" {
		wt = filepath.Join(e.t.TempDir(), "wt")
		gitIn(e.t, e.repo, "worktree", "add", "-q", wt, branch)
		defer gitIn(e.t, e.repo, "worktree", "remove", "--force", wt)
	}
	os.MkdirAll(filepath.Dir(filepath.Join(wt, file)), 0o755)
	os.WriteFile(filepath.Join(wt, file), []byte(text), 0o644)
	gitIn(e.t, wt, "add", file)
	gitIn(e.t, wt, "commit", "-q", "-m", "work: "+file)
	return strings.TrimSpace(gitIn(e.t, wt, "rev-parse", "HEAD"))
}

func (e *env) waitTask(id int64, d time.Duration, states ...string) store.Task {
	e.t.Helper()
	var t store.Task
	e.waitFor("task to be "+strings.Join(states, " or "), d, func() bool {
		t, _ = e.st.Task(id)
		for _, s := range states {
			if t.State == s {
				return true
			}
		}
		return false
	})
	return t
}

// pauseShown writes the pause a worker keeps after usage ran out and a
// give back showed it.
func (e *env) pauseShown(until time.Time, reason string) {
	e.t.Helper()
	os.MkdirAll(filepath.Join(e.dir, "state"), 0o700)
	b, _ := json.Marshal(map[string]any{"until": until, "reason": reason, "shown": true})
	if err := os.WriteFile(filepath.Join(e.dir, "state", "pause.json"), b, 0o600); err != nil {
		e.t.Fatal(err)
	}
}

// WK-46, WK-50, C40 (clean half): with usage spent and no box, an epic
// whose branch has all of the base branch is merged without Claude, from
// git objects: the merge commit has the base and the accepted commit as
// parents and the accepted tree. The epic is done and the rescue branches
// of its tasks, also the cancelled one, are deleted.
func TestWK46_CleanMergeWithoutClaudeOrBox(t *testing.T) {
	m := newMergeSetup(t)
	m.pauseShown(m.clk.Now().Add(3*time.Hour), "Claude usage limit reached")
	m.start(m.config())
	task := m.waitTask(m.mergeID, 10*time.Second, store.TaskDone, store.TaskFailed)
	if task.State != store.TaskDone {
		t.Fatalf("merge task is %s:\n%s", task.State, m.log.String())
	}
	if n := len(m.calls()); n != 0 {
		t.Fatalf("Claude ran %d times for a clean merge", n)
	}
	merge := m.tip("main")
	parents := strings.Fields(gitIn(t, m.repo, "rev-list", "--parents", "-n", "1", merge))
	if len(parents) != 3 || parents[1] != m.base || parents[2] != m.commit {
		t.Fatalf("merge commit parents %v, want %s %s", parents, m.base, m.commit)
	}
	if a, b := gitIn(t, m.repo, "rev-parse", merge+"^{tree}"), gitIn(t, m.repo, "rev-parse", m.commit+"^{tree}"); a != b {
		t.Fatal("the merged tree is not the accepted commit's")
	}
	runs := m.runs(m.mergeID)
	if last := runs[len(runs)-1]; last.Commit != merge {
		t.Fatalf("the report's commit is %q, want %s", last.Commit, merge)
	}
	if wc := m.withClaude(m.mergeID); wc != "0" {
		t.Errorf("RQ-38: with_claude is %q, want false", wc)
	}
	if ep, _ := m.st.Epic(m.eid); ep.State != store.EpicDone {
		t.Fatalf("epic is %s", ep.State)
	}
	for _, b := range m.rescueOfBuild {
		if m.tip(b) != "" {
			t.Errorf("rescue branch %s is still there", b)
		}
	}
	if m.tip(m.otherRescue) == "" || m.tip(m.branch) == "" {
		t.Error("the merge deleted another epic's rescue branch or the epic branch")
	}
}

// User decision: the merge uses exactly the commit the human accepted. If
// the epic branch moved after that, nothing is merged and the report says
// so.
func TestWK46_MovedEpicBranchIsNotMerged(t *testing.T) {
	m := newMergeSetup(t)
	m.commitOn(m.branch, "late.js", "late\n")
	m.start(m.config())
	m.waitFor("a failed merge run", 10*time.Second, func() bool {
		rs := m.runs(m.mergeID)
		return len(rs) > 0 && rs[0].Outcome == store.OutcomeFailure
	})
	if m.tip("main") != m.base {
		t.Fatal("the base branch changed")
	}
	if s := m.runs(m.mergeID)[0].Summary; !strings.Contains(s, "moved after the epic was accepted") || !strings.Contains(s, m.commit) {
		t.Fatalf("summary: %s", s)
	}
}

// C41 and WK-51: an epic branch that got a CI workflow file by another way
// than a build run is not merged, and the reason names the file. The
// project's allow_paths lets it through.
func TestC41_ProtectedFileStopsTheMerge(t *testing.T) {
	m := newMergeSetup(t)
	m.commit = m.commitOn(m.branch, ".github/workflows/ci.yml", "on: push\n")
	m.st.ExecLocked(`UPDATE epics SET accepted_commit = ? WHERE id = ?`, m.commit, m.eid)
	m.start(m.config())
	m.waitFor("a failed merge run", 10*time.Second, func() bool {
		rs := m.runs(m.mergeID)
		return len(rs) > 0 && rs[0].Outcome == store.OutcomeFailure
	})
	if m.tip("main") != m.base {
		t.Fatal("something reached the base branch")
	}
	if s := m.runs(m.mergeID)[0].Summary; !strings.Contains(s, `".github/workflows/ci.yml"`) || !strings.Contains(s, "Nothing reached the base branch") {
		t.Fatalf("summary: %s", s)
	}
}

// User decision: the project's allow_paths also applies to WK-51.
func TestWK51_AllowPathsLetAMergeThrough(t *testing.T) {
	m := newMergeSetup(t)
	m.commit = m.commitOn(m.branch, ".github/workflows/ci.yml", "on: push\n")
	m.st.ExecLocked(`UPDATE epics SET accepted_commit = ? WHERE id = ?`, m.commit, m.eid)
	settings := filepath.Join(t.TempDir(), "boxes.json")
	b, _ := json.Marshal(map[string]any{"limits": map[string]any{"memory": "2g"}, "projects": []any{map[string]any{"project_id": m.pid, "repo": m.repo,
		"image": "localhost/none@sha256:" + strings.Repeat("0", 64), "allow_hosts": []string{}, "allow_paths": []string{".github/workflows"}}}})
	os.WriteFile(settings, b, 0o600)
	m.start(m.config("FACTORY_WORKER_BOXES", settings))
	if task := m.waitTask(m.mergeID, 10*time.Second, store.TaskDone, store.TaskFailed); task.State != store.TaskDone {
		t.Fatalf("merge task is %s:\n%s", task.State, m.log.String())
	}
	if m.tip("main") == m.base {
		t.Fatal("nothing was merged")
	}
}

// WK-48: when the base branch moves while the merge pushes, the push is
// refused and the merge starts over; the other commit stays on the base
// branch, since the worker never forces.
func TestWK48_MergeNeverForces(t *testing.T) {
	m := newMergeSetup(t)
	marker := filepath.Join(t.TempDir(), "moved")
	other := filepath.Join(t.TempDir(), "other")
	gitIn(t, "", "clone", "-q", m.repo, other)
	// The first push to main makes another commit land on main, then is
	// refused, as when another merge got there first.
	hook := "#!/bin/sh\nif [ ! -e " + marker + " ]; then touch " + marker + "\n" +
		"  env -u GIT_QUARANTINE_PATH -u GIT_OBJECT_DIRECTORY -u GIT_ALTERNATE_OBJECT_DIRECTORIES -u GIT_DIR sh -c 'cd " + other +
		" && echo x > other.txt && git add other.txt && git -c user.name=o -c user.email=o@x commit -qm other && git push -q origin HEAD:main'\n" +
		"  exit 1\nfi\nexit 0\n"
	os.WriteFile(filepath.Join(m.repo, ".git", "hooks", "pre-receive"), []byte(hook), 0o755)
	m.start(m.config())
	m.waitFor("the run to end", 10*time.Second, func() bool {
		rs := m.runs(m.mergeID)
		return len(rs) > 0 && rs[0].EndedAt != ""
	})
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("the merge never pushed")
	}
	if !strings.Contains(m.log.String(), "the base branch moved while merging; starting over") {
		t.Fatalf("the merge did not start over:\n%s", m.log.String())
	}
	if got := gitIn(t, m.repo, "show", "main:other.txt"); got != "x\n" {
		t.Fatal("the other commit is gone from main")
	}
}

// C40 and the user's decision on it: usage is spent; one accepted epic
// merges cleanly and one has a conflict. The worker merges the first and
// gives the second back with the time, without starting Claude, and
// claims no merge again before that time.
func TestC40_SpentUsageMergesCleanOnlyAndDoesNotLoop(t *testing.T) {
	m := newMergeSetup(t)
	// main moves after E1 branched off, on E1's own file: a conflict.
	m.commitOn("main", "save.js", "other\n")
	clean := m.acceptedEpic(2, "main", "score.js", "score\n", 5)
	until := m.clk.Now().Add(3 * time.Hour)
	m.pauseShown(until, "Claude usage limit reached")
	m.start(m.config())
	if st := m.waitTask(clean.mergeID, 10*time.Second, store.TaskDone, store.TaskFailed).State; st != store.TaskDone {
		t.Fatalf("the clean merge is %s:\n%s", st, m.log.String())
	}
	m.waitFor("the conflicting merge to be given back", 10*time.Second, func() bool {
		rs := m.runs(m.mergeID)
		return len(rs) == 1 && rs[0].EndedAt != ""
	})
	r := m.runs(m.mergeID)[0]
	if r.Outcome != store.OutcomeGivenBack || !strings.Contains(r.GiveBackReason, "Claude must merge it") || !strings.Contains(r.GiveBackReason, "usage limit") {
		t.Fatalf("run: %+v", r)
	}
	if r.AvailableAt == "" || store.ParseTime(r.AvailableAt).Sub(until).Abs() > time.Second {
		t.Fatalf("given back until %q, want %s", r.AvailableAt, until)
	}
	// The task is ready again at once, but time passes, short of the
	// pause's end, without a new merge run.
	for i := 0; i < 5; i++ {
		m.clk.Advance(30 * time.Minute)
		time.Sleep(200 * time.Millisecond)
	}
	if n := len(m.runs(m.mergeID)); n != 1 || len(m.calls()) != 0 {
		t.Fatalf("%d merge runs and %d Claude calls before the pause ended", n, len(m.calls()))
	}
	if strings.Count(m.log.String(), "claiming no merge tasks until") != 1 {
		t.Fatalf("want one hold:\n%s", m.log.String())
	}
}

func (e *env) task(id int64) store.Task {
	e.t.Helper()
	t, err := e.st.Task(id)
	if err != nil {
		e.t.Fatal(err)
	}
	return t
}

// WK-47 with WK-39 to WK-41: the base branch moved and the merge has a
// conflict, so Claude merges in a box. The worker tests the committed
// merge in a fresh box, pushes it to the base branch without force, and
// reports the conflict; the epic is done.
func TestWK47_ClaudeMergesAConflictInABox(t *testing.T) {
	b := newBoxEnv(t)
	m := setUpMerge(b.env)
	moved := m.commitOn("main", "save.js", "other\n")
	b.boxScript(run{
		Sh: "git merge --no-ff -m 'Merge E1' " + m.commit + " >/dev/null 2>&1; printf 'saved and other\\n' > save.js && git add save.js && git commit -qm 'Merge E1' && git log --format=%s -1",
		Output: map[string]any{"outcome": "done", "summary": "Merged E1.", "conflicts": []any{map[string]any{"path": "save.js", "resolution": "kept both lines"}},
			"test_command": "grep -q other save.js && grep -q saved save.js"},
	})
	b.start(b.boxConfig())
	if st := b.waitTask(m.mergeID, 90*time.Second, store.TaskDone, store.TaskFailed).State; st != store.TaskDone {
		t.Fatalf("merge task is %s:\n%s", st, b.log.String())
	}
	tip := b.tip("main")
	parents := strings.Fields(gitIn(t, b.repo, "rev-list", "--parents", "-n", "1", tip))
	if len(parents) != 3 || parents[1] != moved || parents[2] != m.commit {
		t.Fatalf("main's tip parents %v, want %s %s", parents, moved, m.commit)
	}
	if got := gitIn(t, b.repo, "show", tip+":save.js"); got != "saved and other\n" {
		t.Fatalf("save.js on main: %q", got)
	}
	cs, err := b.st.MergeConflicts(m.mergeID)
	if err != nil || len(cs) != 1 || cs[0].Path != "save.js" || cs[0].Resolution != "kept both lines" {
		t.Fatalf("conflicts: %+v %v", cs, err)
	}
	calls := b.boxCalls()
	if len(calls) != 1 || !strings.Contains(calls[0].arg("--json-schema"), `"conflicts"`) || !strings.Contains(calls[0].Stdin, "git merge --no-ff "+m.commit) {
		t.Fatalf("Claude calls: %d", len(calls))
	}
	if !b.logHas("test passed") || !b.logHas("pushed the merge") {
		t.Fatalf("no test or push in the log:\n%s", b.log.String())
	}
	if e, _ := b.st.Epic(m.eid); e.State != store.EpicDone {
		t.Fatalf("epic is %s", e.State)
	}
	if wc := b.withClaude(m.mergeID); wc != "1" {
		t.Errorf("RQ-38: with_claude is %q, want true", wc)
	}
	b.waitFor("the rescue branches to go", 20*time.Second, func() bool {
		return b.tip(m.rescueOfBuild[0]) == "" && b.tip(m.rescueOfBuild[1]) == "" && b.tip("factory/t"+itoa(m.mergeID)) == ""
	})
}

// C49 and WK-51: protect_paths stops a merge even when allow_paths
// covers the same file.
func TestC49_ProtectPathsStopAMerge(t *testing.T) {
	m := newMergeSetup(t)
	m.commit = m.commitOn(m.branch, "deploy/run.sh", "run\n")
	m.st.ExecLocked(`UPDATE epics SET accepted_commit = ? WHERE id = ?`, m.commit, m.eid)
	settings := filepath.Join(t.TempDir(), "boxes.json")
	b, _ := json.Marshal(map[string]any{"limits": map[string]any{"memory": "2g"}, "projects": []any{map[string]any{"project_id": m.pid, "repo": m.repo,
		"image": "localhost/none@sha256:" + strings.Repeat("0", 64), "allow_hosts": []string{}, "allow_paths": []string{"deploy"}, "protect_paths": []string{"deploy"}}}})
	os.WriteFile(settings, b, 0o600)
	m.start(m.config("FACTORY_WORKER_BOXES", settings))
	m.waitFor("a failed merge run", 10*time.Second, func() bool {
		rs := m.runs(m.mergeID)
		return len(rs) > 0 && rs[0].Outcome == store.OutcomeFailure
	})
	if m.tip("main") != m.base {
		t.Fatal("something reached the base branch")
	}
	if s := m.runs(m.mergeID)[0].Summary; !strings.Contains(s, `"deploy/run.sh"`) {
		t.Fatalf("summary: %s", s)
	}
}

// askMergeSetup is a box env with ask list "reqs", where main and the
// accepted, ticked epic E1 both changed reqs/rule.md after E1 started.
func askMergeSetup(t *testing.T, mainText, epicText string) (*boxEnv, *mergeSetup, string) {
	b := newBoxEnv(t)
	b.commitOn("main", "reqs/rule.md", "a\nb\nc\n")
	m := setUpMerge(b.env)
	m.commit = m.commitOn(m.branch, "reqs/rule.md", epicText)
	if _, err := m.st.ExecLocked(`UPDATE epics SET accepted_commit = ?, ask_approved_commit = ? WHERE id = ?`, m.commit, m.commit, m.eid); err != nil {
		t.Fatal(err)
	}
	moved := m.commitOn("main", "reqs/rule.md", mainText)
	b.box["ask_paths"] = []string{"reqs"}
	b.writeSettings()
	return b, m, moved
}

// backToReview checks that the merge went to the epic branch, not main,
// and put the epic back in review with the new ask diff; then accepts it
// again with the tick, and checks that it merges cleanly without Claude.
func backToReview(t *testing.T, b *boxEnv, m *mergeSetup, moved, want string) {
	if st := b.waitTask(m.mergeID, 90*time.Second, store.TaskDone, store.TaskFailed).State; st != store.TaskDone {
		t.Fatalf("merge task is %s:\n%s", st, b.log.String())
	}
	if b.tip("main") != moved {
		t.Fatal("the merge reached main")
	}
	merged := b.tip(m.branch)
	parents := strings.Fields(gitIn(t, b.repo, "rev-list", "--parents", "-n", "1", merged))
	if len(parents) != 3 || parents[1] != moved || parents[2] != m.commit {
		t.Fatalf("epic branch tip parents %v, want %s %s", parents, moved, m.commit)
	}
	e, _ := b.st.Epic(m.eid)
	commit, files, _ := b.st.EpicAskFiles(m.eid)
	note, _ := b.st.EpicReviewNote(m.eid)
	if e.State != store.EpicReview || commit != merged || len(files) != 1 || files[0].Path != "reqs/rule.md" || !strings.Contains(note, `"reqs/rule.md"`) {
		t.Fatalf("epic %s, ask commit %s (want %s), files %+v, note %q", e.State, commit, merged, files, note)
	}
	if err := b.st.AcceptEpicAsk(m.eid, merged, "", "user:1"); err == nil {
		t.Fatal("accepted without the new tick")
	}
	if err := b.st.AcceptEpicAsk(m.eid, merged, merged, "user:1"); err != nil {
		t.Fatal(err)
	}
	var second int64
	b.st.DB().QueryRow(`SELECT MAX(id) FROM tasks WHERE epic_id = ? AND kind = 'merge'`, m.eid).Scan(&second)
	if st := b.waitTask(second, 60*time.Second, store.TaskDone, store.TaskFailed).State; st != store.TaskDone {
		t.Fatalf("second merge is %s:\n%s", st, b.log.String())
	}
	tip := b.tip("main")
	parents = strings.Fields(gitIn(t, b.repo, "rev-list", "--parents", "-n", "1", tip))
	if len(parents) != 3 || parents[1] != moved || parents[2] != merged || gitIn(t, b.repo, "show", tip+":reqs/rule.md") != want {
		t.Fatalf("main's tip parents %v, rule %q", parents, gitIn(t, b.repo, "show", tip+":reqs/rule.md"))
	}
	if e, _ := b.st.Epic(m.eid); e.State != store.EpicDone {
		t.Fatalf("epic is %s", e.State)
	}
	if n := len(b.boxCalls()); n != 1 {
		t.Errorf("%d Claude calls, want 1", n)
	}
}

// RL-31: main and the epic changed different lines of the same ask file.
// git merges them cleanly, but the file is not as approved: tested, it
// goes back to review, and merges after the new tick.
func TestR12_AskFileChangedOnBothSidesGoesBackToReview(t *testing.T) {
	b, m, moved := askMergeSetup(t, "a\nb\nC\n", "A\nb\nc\n")
	b.boxScript(run{
		Sh:     "git merge --no-ff -m 'Merge E1' " + m.commit + " >/dev/null && git log --format=%s -1",
		Output: map[string]any{"outcome": "done", "summary": "Merged E1.", "conflicts": []any{}, "test_command": "grep -q A reqs/rule.md && grep -q C reqs/rule.md"},
	})
	b.start(b.boxConfig())
	backToReview(t, b, m, moved, "A\nb\nC\n")
}

// RL-31: a real conflict in an ask file: Claude solves it, the tested
// merge goes back to review, and merges after the new tick.
func TestR12_AskFileConflictGoesBackToReview(t *testing.T) {
	b, m, moved := askMergeSetup(t, "X\nb\nc\n", "A\nb\nc\n")
	b.boxScript(run{
		Sh: "git merge --no-ff " + m.commit + " >/dev/null 2>&1; printf 'A and X\\nb\\nc\\n' > reqs/rule.md && git add reqs/rule.md && git commit -qm 'Merge E1' && git log --format=%s -1",
		Output: map[string]any{"outcome": "done", "summary": "Merged E1.", "conflicts": []any{map[string]any{"path": "reqs/rule.md", "resolution": "kept both"}},
			"test_command": "grep -q 'A and X' reqs/rule.md"},
	})
	b.start(b.boxConfig())
	backToReview(t, b, m, moved, "A and X\nb\nc\n")
	if cs, _ := b.st.MergeConflicts(m.mergeID); len(cs) != 1 || cs[0].Path != "reqs/rule.md" {
		t.Errorf("conflicts %+v", cs)
	}
}
