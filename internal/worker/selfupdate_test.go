package worker_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/version"
	"github.com/aros-utveckling/factory-hub/internal/worker"
)

// stubMain is a factory-worker that only knows its version: enough to
// test the build from the tag (RL-21) without the real source.
const stubMain = `package main

import (
	"fmt"
	"os"

	"github.com/aros-utveckling/factory-hub/internal/version"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "--version" {
		fmt.Printf("factory-worker %s (%s)\n", version.Version, version.Commit)
	}
}
`

type updateEnv struct {
	*releaseEnv
	swap  string
	boxes string
}

// newUpdateEnv is a release env whose repo is a stub of this module, with
// a recipe that updates the worker and box settings with a never list.
func newUpdateEnv(t *testing.T, changeNever bool) *updateEnv {
	goProg, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go program")
	}
	e := &updateEnv{releaseEnv: newReleaseEnv(t, goodCheck), swap: t.TempDir()}
	files := map[string]string{
		"go.mod":                       "module github.com/aros-utveckling/factory-hub\n\ngo 1.21\n",
		"internal/version/version.go":  "package version\n\nvar (\n\tVersion = \"dev\"\n\tCommit  = \"unknown\"\n)\n",
		"cmd/factory-worker/main.go":   stubMain,
		"cmd/factory-swap/main.go":     "package main\n\nfunc main() {}\n",
		"internal/worker/protect.go":   "package worker\n",
		"internal/worker/something.go": "package worker\n",
	}
	for name, text := range files {
		p := filepath.Join(e.repo, name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(text), 0o644)
	}
	gitIn(t, e.repo, "add", "-A")
	gitIn(t, e.repo, "commit", "-qm", "stub")
	gitIn(t, e.repo, "tag", "-d", "0.5.1")
	gitIn(t, e.repo, "tag", "-a", "0.5.1", "-m", "Release 0.5.1")
	change := "internal/worker/something.go"
	if changeNever {
		change = "cmd/factory-swap/main.go"
	}
	os.WriteFile(filepath.Join(e.repo, change), []byte("package main\n\n// changed\n"), 0o644)
	gitIn(t, e.repo, "commit", "-qam", "change "+change)

	var rec map[string][]map[string]any
	b, _ := os.ReadFile(e.recipes)
	json.Unmarshal(b, &rec)
	rec["projects"][0]["update_worker"] = true
	rec["projects"][0]["go"] = goProg
	rec["projects"][0]["rescue"] = "install by hand {version}"
	b, _ = json.Marshal(rec)
	os.WriteFile(e.recipes, b, 0o600)

	boxes := map[string]any{"projects": []any{map[string]any{
		"project_id": e.pid, "repo": e.repo, "image": "x@sha256:" + strings.Repeat("0", 64),
		"never_paths": []string{"cmd/factory-swap", "internal/worker/protect.go"}, "ask_paths": []string{"internal/worker"},
	}}}
	b, _ = json.Marshal(boxes)
	e.boxes = filepath.Join(e.steps, "boxes.json")
	os.WriteFile(e.boxes, b, 0o600)
	return e
}

// runAs runs a worker in this process as the given version. With
// wantExit it waits for Run to return, as for a swap, and returns its
// error; else it returns a func that stops it.
func (e *updateEnv) runAs(t *testing.T, v string, wantExit bool, extra ...string) (error, func()) {
	t.Helper()
	old := version.Version
	version.Version = v
	t.Cleanup(func() { version.Version = old })
	cfg := e.config(append([]string{worker.EnvRecipes, e.recipes, worker.EnvBoxes, e.boxes, worker.EnvSwapDir, e.swap}, extra...)...)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- worker.New(cfg, e.clk, newLogger(e.log)).Run(ctx) }()
	if !wantExit {
		return nil, func() { cancel(); <-done }
	}
	select {
	case err := <-done:
		cancel()
		return err, func() {}
	case <-time.After(2 * time.Minute):
		cancel()
		<-done
		t.Fatalf("the worker did not stop by itself\n%s", e.log.String())
		return nil, nil
	}
}

// RL-20, RL-21, RL-23: after a good release the worker builds itself from
// the tag and asks factory-swap to start it; the new one reports once it
// reached the hub.
func TestR7_WorkerUpdatesItself(t *testing.T) {
	e := newUpdateEnv(t, false)
	task := e.startRelease("0.6.0", e.head())
	err, _ := e.runAs(t, "0.5.1", true)
	if !errors.Is(err, worker.ErrSwap) {
		t.Fatalf("the old worker returned %v\n%s", err, e.log.String())
	}
	out, err := exec.Command(filepath.Join(e.swap, "next", "factory-worker"), "--version").Output()
	if err != nil || !strings.HasPrefix(string(out), "factory-worker 0.6.0 ") {
		t.Fatalf("the new program says %q %v", out, err)
	}
	var req worker.SwapRequest
	b, _ := os.ReadFile(filepath.Join(e.swap, worker.SwapRequestFile))
	json.Unmarshal(b, &req)
	if req.Action != "update" || req.Version != "0.6.0" {
		t.Fatalf("request %+v", req)
	}
	if r, _ := e.st.ReleaseOf(task); r.ReportedAt != "" {
		t.Fatalf("reported before the new worker ran: %+v", r)
	}

	trial := filepath.Join(e.swap, "trial-ok")
	_, stop := e.runAs(t, "0.6.0", false, worker.EnvSwapTrial, trial)
	defer stop()
	r := e.waitReported(task)
	if ok, _ := os.ReadFile(trial); string(ok) != "0.6.0" {
		t.Errorf("trial-ok holds %q", ok)
	}
	if r.Outcome != "success" || !strings.Contains(strings.Join(stepNames(r), " "), "update the worker to 0.6.0:pass") {
		t.Errorf("release %+v %v", r, stepNames(r))
	}
	if wk, _ := e.st.Worker(e.wid); wk.Version != "0.6.0" {
		t.Errorf("the hub saw version %q", wk.Version)
	}
}

// RL-23: when factory-swap put the old worker back, the old one reports
// why, with the rescue command.
func TestR7_OldWorkerReportsAFailedUpdate(t *testing.T) {
	e := newUpdateEnv(t, false)
	task := e.startRelease("0.6.0", e.head())
	if err, _ := e.runAs(t, "0.5.1", true); !errors.Is(err, worker.ErrSwap) {
		t.Fatalf("the old worker returned %v", err)
	}
	b, _ := json.Marshal(worker.SwapResult{Action: "update", OK: false, Version: "0.6.0", Reason: "the new worker did not reach the hub with every box ready within 5m0s"})
	os.WriteFile(filepath.Join(e.swap, worker.SwapResultFile), b, 0o600)
	_, stop := e.runAs(t, "0.5.1", false)
	defer stop()
	r := e.waitReported(task)
	if r.Outcome != "success" || r.Rescue != "install by hand 0.6.0" || !strings.Contains(r.Summary, "within 5m0s") {
		t.Errorf("release %+v %v", r, stepNames(r))
	}
}

// R8, RL-22: a never file changed between the two versions, so the worker
// does not update itself and names the file.
func TestR8_NeverFileStopsTheUpdate(t *testing.T) {
	e := newUpdateEnv(t, true)
	task := e.startRelease("0.6.0", e.head())
	_, stop := e.runAs(t, "0.5.1", false)
	defer stop()
	r := e.waitReported(task)
	if r.Outcome != "success" || r.Rescue != "install by hand 0.6.0" || !strings.Contains(r.Summary, `"cmd/factory-swap/main.go"`) {
		t.Errorf("release %+v %v", r, stepNames(r))
	}
	if _, err := os.Stat(filepath.Join(e.swap, worker.SwapRequestFile)); err == nil {
		t.Error("factory-swap was asked anyway")
	}
}

// RL-22: a worker built without a version does not update itself.
func TestR8_DevBuildDoesNotUpdate(t *testing.T) {
	e := newUpdateEnv(t, false)
	task := e.startRelease("0.6.0", e.head())
	_, stop := e.runAs(t, "dev", false)
	defer stop()
	if r := e.waitReported(task); !strings.Contains(r.Summary, "without a version") {
		t.Errorf("release %+v", r)
	}
}
