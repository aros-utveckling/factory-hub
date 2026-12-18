package worker_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/store"
)

// mergeSetup is an env whose project has an accepted epic E1 with a ready
// merge task: its branch is a commit ahead of main, it has a done and a
// cancelled build task, each with a rescue branch, and another epic's
// task has one too.
type mergeSetup struct {
	*env
	eid, mergeID  int64
	builds        []int64
	branch        string
	accepted      string
	base          string // main's tip when the epic was accepted
	otherRescue   string
	rescueOfBuild []string
}

func newMergeSetup(t *testing.T) *mergeSetup {
	t.Helper()
	e := newEnv(t)
	if err := e.st.CloseSession(e.sid, "user:1"); err != nil {
		t.Fatal(err)
	}
	gitIn(t, e.repo, "config", "receive.denyCurrentBranch", "updateInstead")
	m := &mergeSetup{env: e, branch: "epic/1-saving"}
	m.base = e.tip("main")
	gitIn(t, e.repo, "branch", m.branch, "main")
	m.accepted = e.commitOn(m.branch, "save.js", "saved\n")
	now := store.Stamp(e.clk.Now())
	db := e.st.DB()
	res, err := db.Exec(`INSERT INTO epics(project_id, number, state, title, goal, criteria, test_note, priority, branch, accepted_commit, created_at)
		VALUES (?, 1, 'accepted', 'Saving', 'A game that saves', 'Saving works', 'unit tests', 3, ?, ?, ?)`, e.pid, m.branch, m.accepted, now)
	if err != nil {
		t.Fatal(err)
	}
	m.eid, _ = res.LastInsertId()
	for _, state := range []string{"done", "cancelled"} {
		res, err := db.Exec(`INSERT INTO tasks(kind, project_id, epic_id, title, brief, criteria, state, priority, created_at)
			VALUES ('build', ?, ?, 'Save', 'Save it', 'it works', ?, 3, ?)`, e.pid, m.eid, state, now)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		m.builds = append(m.builds, id)
		m.rescueOfBuild = append(m.rescueOfBuild, "factory/t"+itoa(id))
		gitIn(t, e.repo, "branch", "factory/t"+itoa(id), m.accepted)
	}
	m.otherRescue = "factory/t999"
	gitIn(t, e.repo, "branch", m.otherRescue, "main")
	res, err = db.Exec(`INSERT INTO tasks(kind, project_id, epic_id, state, priority, created_at) VALUES ('merge', ?, ?, 'ready', 3, ?)`, e.pid, m.eid, now)
	if err != nil {
		t.Fatal(err)
	}
	m.mergeID, _ = res.LastInsertId()
	return m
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
	wt := filepath.Join(e.t.TempDir(), "wt")
	gitIn(e.t, e.repo, "worktree", "add", "-q", wt, branch)
	defer gitIn(e.t, e.repo, "worktree", "remove", "--force", wt)
	os.MkdirAll(filepath.Dir(filepath.Join(wt, file)), 0o755)
	os.WriteFile(filepath.Join(wt, file), []byte(text), 0o644)
	gitIn(e.t, wt, "add", file)
	gitIn(e.t, wt, "commit", "-q", "-m", "work: "+file)
	return strings.TrimSpace(gitIn(e.t, wt, "rev-parse", "HEAD"))
}

func (m *mergeSetup) mergeTask() store.Task {
	m.t.Helper()
	t, err := m.st.Task(m.mergeID)
	if err != nil {
		m.t.Fatal(err)
	}
	return t
}

func (m *mergeSetup) waitMerge(d time.Duration, states ...string) store.Task {
	m.t.Helper()
	var t store.Task
	m.waitFor("merge task to be "+strings.Join(states, " or "), d, func() bool {
		t = m.mergeTask()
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
	task := m.waitMerge(10*time.Second, store.TaskDone, store.TaskFailed)
	if task.State != store.TaskDone {
		t.Fatalf("merge task is %s:\n%s", task.State, m.log.String())
	}
	if n := len(m.calls()); n != 0 {
		t.Fatalf("Claude ran %d times for a clean merge", n)
	}
	merge := m.tip("main")
	parents := strings.Fields(gitIn(t, m.repo, "rev-list", "--parents", "-n", "1", merge))
	if len(parents) != 3 || parents[1] != m.base || parents[2] != m.accepted {
		t.Fatalf("merge commit parents %v, want %s %s", parents, m.base, m.accepted)
	}
	if a, b := gitIn(t, m.repo, "rev-parse", merge+"^{tree}"), gitIn(t, m.repo, "rev-parse", m.accepted+"^{tree}"); a != b {
		t.Fatal("the merged tree is not the accepted commit's")
	}
	runs := m.runs(m.mergeID)
	if last := runs[len(runs)-1]; last.Commit != merge {
		t.Fatalf("the report's commit is %q, want %s", last.Commit, merge)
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
	if s := m.runs(m.mergeID)[0].Summary; !strings.Contains(s, "moved after the epic was accepted") || !strings.Contains(s, m.accepted) {
		t.Fatalf("summary: %s", s)
	}
}

// C41 and WK-51: an epic branch that got a CI workflow file by another way
// than a build run is not merged, and the reason names the file. The
// project's allow_paths lets it through.
func TestC41_ProtectedFileStopsTheMerge(t *testing.T) {
	m := newMergeSetup(t)
	m.accepted = m.commitOn(m.branch, ".github/workflows/ci.yml", "on: push\n")
	m.st.DB().Exec(`UPDATE epics SET accepted_commit = ? WHERE id = ?`, m.accepted, m.eid)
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
	m.accepted = m.commitOn(m.branch, ".github/workflows/ci.yml", "on: push\n")
	m.st.DB().Exec(`UPDATE epics SET accepted_commit = ? WHERE id = ?`, m.accepted, m.eid)
	settings := filepath.Join(t.TempDir(), "boxes.json")
	b, _ := json.Marshal(map[string]any{"limits": map[string]any{"memory": "2g"}, "projects": []any{map[string]any{"project_id": m.pid, "repo": m.repo,
		"image": "localhost/none@sha256:" + strings.Repeat("0", 64), "allow_hosts": []string{}, "allow_paths": []string{".github/workflows"}}}})
	os.WriteFile(settings, b, 0o600)
	m.start(m.config("FACTORY_WORKER_BOXES", settings))
	if task := m.waitMerge(10*time.Second, store.TaskDone, store.TaskFailed); task.State != store.TaskDone {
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
