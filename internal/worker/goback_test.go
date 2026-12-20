package worker_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/store"
	"github.com/aros-utveckling/factory-hub/internal/worker"
)

// goBackEnv is an update env where this worker deployed 0.6.1 after
// 0.6.0, so going back to 0.6.0 is allowed, and the hub asks for it.
func newGoBackEnv(t *testing.T) (*updateEnv, int64) {
	e := newUpdateEnv(t, false)
	gitIn(t, e.repo, "tag", "-a", "0.6.0", "-m", "Release 0.6.0", "0.5.1^{commit}")
	gitIn(t, e.repo, "tag", "-a", "0.6.1", "-m", "Release 0.6.1")
	e.setDeployed(map[string]any{"version": "0.6.1", "previous": "0.6.0"})
	os.WriteFile(filepath.Join(e.steps, "running"), []byte("0.6.1"), 0o644)
	return e, e.goBackTask("0.6.0")
}

func (e *updateEnv) setDeployed(d map[string]any) {
	e.t.Helper()
	os.MkdirAll(filepath.Join(e.dir, "state"), 0o700)
	b, _ := json.Marshal(map[string]any{fmt.Sprint(e.pid): d})
	if err := os.WriteFile(filepath.Join(e.dir, "state", "deployed.json"), b, 0o600); err != nil {
		e.t.Fatal(err)
	}
}

// goBackTask is a ready going-back release task, as the hub's Go back
// button makes it.
func (e *releaseEnv) goBackTask(version string) int64 {
	e.t.Helper()
	commit := strings.TrimSpace(gitIn(e.t, e.repo, "rev-parse", version+"^{commit}"))
	// One transaction: a worker must not claim the task before its release.
	tx, err := e.st.DB().Begin()
	if err != nil {
		e.t.Fatal(err)
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT INTO tasks(kind, project_id, state, priority, created_at) VALUES ('release', ?, 'ready', 3, '2026-12-20T00:00:00.000Z')`, e.pid)
	if err != nil {
		e.t.Fatal(err)
	}
	tid, _ := res.LastInsertId()
	if _, err := tx.Exec(`INSERT INTO releases(project_id, task_id, version, commit_sha, going_back, created_by, created_at) VALUES (?, ?, ?, ?, 1, 'user:1', '2026-12-20T00:00:00.000Z')`, e.pid, tid, version, commit); err != nil {
		e.t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		e.t.Fatal(err)
	}
	return tid
}

// keep puts a fake worker of the version in factory-swap's previous/.
func (e *updateEnv) keep(version string) {
	e.t.Helper()
	dir := filepath.Join(e.swap, "previous")
	os.MkdirAll(dir, 0o700)
	script := fmt.Sprintf("#!/bin/sh\necho 'factory-worker %s (abc1234)'\n", version)
	if err := os.WriteFile(filepath.Join(dir, "factory-worker"), []byte(script), 0o755); err != nil {
		e.t.Fatal(err)
	}
}

func (e *updateEnv) noSwapAsked() {
	e.t.Helper()
	if _, err := os.Stat(filepath.Join(e.swap, worker.SwapRequestFile)); err == nil {
		e.t.Error("factory-swap was asked to swap")
	}
}

// RL-18: the worker runs the target already, so only the hub goes back.
func TestR6_GoBackWorkerRunsTheTargetAlready(t *testing.T) {
	e, task := newGoBackEnv(t)
	e.keep("0.5.1")
	_, stop := e.runAs(t, "0.6.0", false)
	defer stop()
	r := e.waitReported(task)
	if got := strings.Join(stepNames(r), " "); r.Outcome != "success" || got != "which version runs:pass put the worker back to 0.6.0:skipped go back: deploy:pass go back: check:pass" {
		t.Fatalf("release %+v\nsteps %s\n%s", r, got, e.log.String())
	}
	if e.running() != "0.6.0" {
		t.Errorf("running %q", e.running())
	}
	e.noSwapAsked()
}

// RL-18: factory-swap keeps exactly the target, so the worker goes back
// first.
func TestR6_GoBackPutsTheKeptWorkerBack(t *testing.T) {
	e, _ := newGoBackEnv(t)
	e.keep("0.6.0")
	if err, _ := e.runAs(t, "0.6.1", true); !errors.Is(err, worker.ErrSwap) {
		t.Fatalf("the worker returned %v\n%s", err, e.log.String())
	}
	var req worker.SwapRequest
	b, _ := os.ReadFile(filepath.Join(e.swap, worker.SwapRequestFile))
	json.Unmarshal(b, &req)
	if req.Action != "back" || req.Version != "0.6.0" || e.running() != "0.6.1" {
		t.Fatalf("request %+v, running %q", req, e.running())
	}
}

// RL-18: factory-swap keeps an older worker than the target: nothing
// changes, and the page shows the command.
func TestR6_GoBackRefusesATooOldWorker(t *testing.T) {
	e, task := newGoBackEnv(t)
	e.keep("0.5.1")
	_, stop := e.runAs(t, "0.6.1", false)
	defer stop()
	r := e.waitReported(task)
	if r.Outcome != "failure" || !strings.Contains(r.Summary, "keeps 0.5.1 in previous/, not 0.6.0") || r.Rescue != "install by hand 0.6.0" {
		t.Fatalf("release %+v %v", r, stepNames(r))
	}
	if e.running() != "0.6.1" {
		t.Errorf("the hub went back: running %q", e.running())
	}
	e.noSwapAsked()
}

// RL-18, RL-22: the update was skipped for a changed never file, so the
// worker still runs the release before; going back changes only the hub,
// and never starts the older worker factory-swap keeps.
func TestR6_GoBackAfterASkippedUpdate(t *testing.T) {
	e := newUpdateEnv(t, true)
	e.keep("0.4.0")
	first := e.startRelease("0.6.0", e.head())
	_, stop := e.runAs(t, "0.5.1", false)
	defer stop()
	if r := e.waitReported(first); r.Outcome != "success" || !strings.Contains(r.Summary, "never files changed") {
		t.Fatalf("release %+v", r)
	}
	page, _ := e.st.Release(e.pid)
	back, err := e.st.GoBack(e.pid, page.GoBackTo.ID, store.UserActor(1))
	if err != nil {
		t.Fatal(err)
	}
	r := e.waitReported(back)
	if got := strings.Join(stepNames(r), " "); r.Outcome != "success" || got != "which version runs:pass put the worker back to 0.5.1:skipped go back: deploy:pass go back: check:pass" {
		t.Fatalf("going back %+v\nsteps %s", r, got)
	}
	if e.running() != "0.5.1" {
		t.Errorf("running %q", e.running())
	}
	e.noSwapAsked()
}

// RL-18 end to end: the real factory-swap runs worker 0.6.1, which asks to
// go back; factory-swap starts the kept 0.6.0, which then takes the hub
// back.
func TestR6_WholeGoBackWithFactorySwap(t *testing.T) {
	e, task := newGoBackEnv(t)
	bin := t.TempDir()
	build := func(out, pkg, ldflags string) {
		cmd := exec.Command("go", "build", "-ldflags", ldflags, "-o", out, pkg)
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v\n%s", pkg, err, b)
		}
	}
	vpkg := "github.com/aros-utveckling/factory-hub/internal/version"
	for slot, v := range map[string]string{"current": "0.6.1", "previous": "0.6.0"} {
		os.MkdirAll(filepath.Join(e.swap, slot), 0o700)
		build(filepath.Join(e.swap, slot, "factory-worker"), "../../cmd/factory-worker", "-X "+vpkg+".Version="+v+" -X "+vpkg+".Commit=abc1234")
	}
	swap := filepath.Join(bin, "factory-swap")
	build(swap, "../../cmd/factory-swap", "-X main.Version=0.6.1")

	var env []string
	for k, v := range e.vars(worker.EnvRecipes, e.recipes, worker.EnvBoxes, e.boxes, worker.EnvSwapDir, e.swap) {
		env = append(env, k+"="+v)
	}
	out := &syncBuf{}
	cmd := exec.Command(swap)
	cmd.Env, cmd.Stdout, cmd.Stderr = env, out, out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Signal(syscall.SIGTERM); cmd.Wait() }()

	var r *store.Release
	e.waitFor("the going back report", 90*time.Second, func() bool {
		r, _ = e.st.ReleaseOf(task)
		return r != nil && r.ReportedAt != ""
	})
	if got := strings.Join(stepNames(r), " "); r.Outcome != "success" || got != "which version runs:pass put the worker back to 0.6.0:pass go back: deploy:pass go back: check:pass" {
		t.Fatalf("release %+v\nsteps %s\n%s", r, got, out.String())
	}
	if e.running() != "0.6.0" {
		t.Errorf("running %q", e.running())
	}
	if v, _ := exec.Command(filepath.Join(e.swap, "current", "factory-worker"), "--version").Output(); !strings.HasPrefix(string(v), "factory-worker 0.6.0 ") {
		t.Errorf("current worker says %q", v)
	}
}
