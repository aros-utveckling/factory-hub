package worker_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/store"
	"github.com/aros-utveckling/factory-hub/internal/worker"
)

// Box checks use a real box and a fake Claude (reqs/req-worker-build.md).
// The image is the one built for the snake project, fixed by digest.
const boxImage = "localhost/factory-box-snake@sha256:9c568536a77c1a9559c155b4b357e2b33567af17253e3317fab6549442ac6aa7"

// boxToken stands in for FACTORY_WORKER_BOX_TOKEN.
const boxToken = "sk-ant-oat01-box-token-for-tests"

func needBox(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("podman"); err != nil {
		t.Skip("podman is not installed")
	}
	if err := exec.Command("podman", "image", "exists", boxImage).Run(); err != nil {
		t.Skip("the box image is not here: " + boxImage)
	}
}

// boxEnv is an env whose worker builds in real boxes.
type boxEnv struct {
	*env
	fake     string // mounted at /opt/fake: the fake Claude, its script and log
	settings string
	box      map[string]any
	more     []map[string]any // other projects' boxes
	limits   map[string]any
	standIn  bool // boxes are made by the fake podman
}

func newBoxEnv(t *testing.T, runs ...run) *boxEnv {
	t.Helper()
	needBox(t)
	return newBoxEnvAny(t, runs...)
}

// newStandInEnv is a boxEnv whose boxes are made by the fake podman
// (fakepodman), so it needs no podman and no image.
func newStandInEnv(t *testing.T, runs ...run) *boxEnv {
	t.Helper()
	b := newBoxEnvAny(t, runs...)
	b.standIn = true
	return b
}

func newBoxEnvAny(t *testing.T, runs ...run) *boxEnv {
	t.Helper()
	b := &boxEnv{env: newEnv(t), fake: t.TempDir()}
	// RQ-22: a worker with an open writing session gets only its tasks.
	if err := b.st.CloseSession(b.sid, "user:1"); err != nil {
		t.Fatal(err)
	}
	os.Chmod(b.fake, 0o777)
	copyFile(t, bins.fakeClaude, filepath.Join(b.fake, "claude"), 0o755)
	b.boxScript(runs...)
	b.box = map[string]any{"project_id": b.pid, "repo": b.repo, "image": boxImage, "allow_hosts": []string{},
		"tools": []map[string]string{{"name": "node", "check": "node --version"}}, "claude": "/opt/fake/claude", "test_mount": b.fake}
	b.limits = map[string]any{"memory": "2g", "save_every": "2s", "test_limit": "1m"}
	b.settings = filepath.Join(t.TempDir(), "boxes.json")
	b.writeSettings()
	return b
}

func copyFile(t *testing.T, from, to string, mode os.FileMode) {
	t.Helper()
	in, err := os.Open(from)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(out, in)
	out.Close()
}

func (b *boxEnv) writeSettings() {
	b.t.Helper()
	projects := []any{b.box}
	for _, m := range b.more {
		projects = append(projects, m)
	}
	data, _ := json.Marshal(map[string]any{"limits": b.limits, "projects": projects})
	if err := os.WriteFile(b.settings, data, 0o600); err != nil {
		b.t.Fatal(err)
	}
}

// boxScript sets what the fake Claude in the box does on each call. A
// run without usage reports usage well under the caps.
func (b *boxEnv) boxScript(runs ...run) {
	b.t.Helper()
	for i := range runs {
		if runs[i].Usage == nil {
			runs[i].Usage = b.okUsage()
		}
	}
	data, _ := json.Marshal(map[string]any{"runs": runs})
	if err := os.WriteFile(filepath.Join(b.fake, "fake-claude.json"), data, 0o644); err != nil {
		b.t.Fatal(err)
	}
}

func (b *boxEnv) boxCalls() []call { return callsIn(b.fake) }

// shOut is what the n-th fake Claude call's shell command printed.
func (b *boxEnv) shOut(n int) string {
	out, _ := os.ReadFile(filepath.Join(b.fake, "sh-"+itoa(int64(n))+".out"))
	return string(out)
}

func (b *boxEnv) boxConfig(extra ...string) worker.Config {
	b.t.Helper()
	extra = append([]string{}, extra...)
	if b.standIn {
		extra = append([]string{worker.EnvPodman, bins.fakePodman}, extra...)
	}
	cfg := b.config(append([]string{worker.EnvBoxes, b.settings, worker.EnvBoxToken, boxToken}, extra...)...)
	cfg.Self = bins.worker
	cfg.Guard = []string{bins.worker, worker.GuardArg}
	return cfg
}

// epic makes an active epic with build tasks; each task after the first
// waits on the one before it.
func (b *boxEnv) epic(branch string, titles ...string) (int64, []int64) {
	b.t.Helper()
	now := store.Stamp(b.clk.Now())
	db := b.st // writes take the store's lock: the worker may be claiming
	res, err := db.ExecLocked(`INSERT INTO epics(project_id, number, state, goal, criteria, test_note, priority, branch, created_at)
		VALUES (?, 1, 'active', 'Snake game', 'The snake moves', 'unit tests', 3, ?, ?)`, b.pid, branch, now)
	if err != nil {
		b.t.Fatal(err)
	}
	eid, _ := res.LastInsertId()
	var ids []int64
	for i, title := range titles {
		state := "ready"
		if i > 0 {
			state = "waiting"
		}
		res, err := db.ExecLocked(`INSERT INTO tasks(kind, project_id, epic_id, title, brief, criteria, state, priority, created_at)
			VALUES ('build', ?, ?, ?, ?, 'it works', ?, 3, ?)`, b.pid, eid, title, title+" brief", state, now)
		if err != nil {
			b.t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		if i > 0 {
			if _, err := db.ExecLocked(`INSERT INTO task_dependencies(task_id, depends_on) VALUES (?, ?)`, id, ids[i-1]); err != nil {
				b.t.Fatal(err)
			}
		}
		ids = append(ids, id)
	}
	return eid, ids
}

func (b *boxEnv) task(id int64) store.Task {
	b.t.Helper()
	t, err := b.st.Task(id)
	if err != nil {
		b.t.Fatal(err)
	}
	return t
}

// branchTip is a branch's commit in the project's repo, or "".
func (b *boxEnv) branchTip(branch string) string {
	out, err := exec.Command("git", "-C", b.repo, "rev-parse", "--verify", "-q", "refs/heads/"+branch).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func (b *boxEnv) fileAt(branch, path string) string {
	out, err := exec.Command("git", "-C", b.repo, "show", branch+":"+path).Output()
	if err != nil {
		return ""
	}
	return string(out)
}

// treeNames lists the files in a commit, exactly as named.
func (b *boxEnv) treeNames(ref string) map[string]bool {
	out, err := exec.Command("git", "-C", b.repo, "ls-tree", "-r", "-z", "--name-only", ref).Output()
	if err != nil {
		b.t.Fatalf("ls-tree %s: %v", ref, err)
	}
	names := map[string]bool{}
	for _, n := range strings.Split(string(out), "\x00") {
		if n != "" {
			names[n] = true
		}
	}
	return names
}

// waitState waits until the task is in one of the states.
func (b *boxEnv) waitState(id int64, d time.Duration, states ...string) store.Task {
	b.t.Helper()
	var t store.Task
	b.waitFor("task to be "+strings.Join(states, " or "), d, func() bool {
		t = b.task(id)
		for _, s := range states {
			if t.State == s {
				return true
			}
		}
		return false
	})
	return t
}

// done is a fake Claude build answer.
func doneAnswer(test string) map[string]any {
	return map[string]any{"outcome": "done", "summary": "built it", "test_command": test}
}

// commit is a shell command that writes a file and commits it.
func commit(file, text, msg string) string {
	return "printf '" + text + "' > " + file + " && git add " + file + " && git commit -qm '" + msg + "'"
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// addTask adds a ready build task to the epic.
func (b *boxEnv) addTask(eid int64, title string, caps ...string) int64 {
	b.t.Helper()
	res, err := b.st.ExecLocked(`INSERT INTO tasks(kind, project_id, epic_id, title, brief, criteria, state, priority, created_at)
		VALUES ('build', ?, ?, ?, ?, 'it works', 'ready', 3, ?)`, b.pid, eid, title, title+" brief", store.Stamp(b.clk.Now()))
	if err != nil {
		b.t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	for _, c := range caps {
		if _, err := b.st.ExecLocked(`INSERT INTO task_capabilities(task_id, capability) VALUES (?, ?)`, id, c); err != nil {
			b.t.Fatal(err)
		}
	}
	return id
}

// gateFile is a file a fake Claude run in the box can wait for.
func (b *boxEnv) gateFile() string { return "/opt/fake/go" }

func (b *boxEnv) openGate() {
	b.t.Helper()
	if err := os.WriteFile(filepath.Join(b.fake, "go"), nil, 0o644); err != nil {
		b.t.Fatal(err)
	}
}

// repoCommit commits a file on a branch of the project's repo, as
// another worker would, without touching its checkout.
func (b *boxEnv) repoCommit(branch, file, text string) string {
	b.t.Helper()
	wt := filepath.Join(b.t.TempDir(), "wt")
	gitIn(b.t, b.repo, "worktree", "add", "-q", wt, branch)
	defer gitIn(b.t, b.repo, "worktree", "remove", "--force", wt)
	os.WriteFile(filepath.Join(wt, file), []byte(text), 0o644)
	gitIn(b.t, wt, "add", file)
	gitIn(b.t, wt, "commit", "-q", "-m", "other work: "+file)
	return strings.TrimSpace(gitIn(b.t, wt, "rev-parse", "HEAD"))
}

func (b *boxEnv) logHas(s string) bool { return strings.Contains(b.log.String(), s) }

// waitRuns waits until the task has n runs that all ended.
func (b *boxEnv) waitRuns(id int64, n int, d time.Duration) []store.Run {
	b.t.Helper()
	var rs []store.Run
	b.waitFor(itoa(int64(n))+" ended runs", d, func() bool {
		rs = b.runs(id)
		if len(rs) < n {
			return false
		}
		for _, r := range rs {
			if r.EndedAt == "" {
				return false
			}
		}
		return true
	})
	return rs
}

// label is this worker's box label, as the worker computes it.
func (b *boxEnv) label() string {
	sum := sha256.Sum256([]byte(b.dir))
	return "factory-worker=" + hex.EncodeToString(sum[:6])
}

// labelled are the boxes with this worker's label.
func (b *boxEnv) labelled() []string {
	out, _ := exec.Command("podman", "ps", "-a", "-q", "--filter", "label="+b.label()).Output()
	return strings.Fields(string(out))
}
