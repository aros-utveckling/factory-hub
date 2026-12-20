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
	"github.com/aros-utveckling/factory-hub/internal/worker"
)

// releaseEnv is a hub, a worker in a writing session, a repo tagged
// 0.5.1, and fake recipe steps that deploy by writing the version to a
// file. Nothing here touches a real system.
type releaseEnv struct {
	*env
	steps   string // the folder with the step scripts and the "running" file
	recipes string // the recipes file
}

func newReleaseEnv(t *testing.T, checkScript string) *releaseEnv {
	e := &releaseEnv{env: newEnv(t)}
	gitIn(t, e.repo, "tag", "-a", "0.5.1", "-m", "Release 0.5.1")
	e.steps = t.TempDir()
	scripts := map[string]string{
		"deploy.sh": "#!/bin/sh\nprintf '%s' \"$1\" > \"$(dirname \"$0\")/running\"\necho deployed \"$1\"\n",
		"check.sh":  checkScript,
		"slow.sh":   "#!/bin/sh\necho started > \"$(dirname \"$0\")/slow-started\"\nsleep 60\n",
	}
	for name, text := range scripts {
		if err := os.WriteFile(filepath.Join(e.steps, name), []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(e.steps, "running"), []byte("0.5.1"), 0o644)
	e.writeRecipe(nil)
	return e
}

// goodCheck prints what runs, like the hub's /healthz.
const goodCheck = "#!/bin/sh\nprintf 'ok '; cat \"$(dirname \"$0\")/running\"\n"

// stuckCheck always reports the old version.
const stuckCheck = "#!/bin/sh\necho ok 0.5.1\n"

func (e *releaseEnv) writeRecipe(extraSteps []map[string]any) {
	e.t.Helper()
	step := func(name string, run []string, extra map[string]any) map[string]any {
		m := map[string]any{"name": name, "run": run, "timeout": "1m"}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	steps := append(extraSteps,
		step("deploy", []string{filepath.Join(e.steps, "deploy.sh"), "{version}"}, map[string]any{"deploy": true, "rescue": "redeploy {previous}"}),
		step("check", []string{filepath.Join(e.steps, "check.sh")}, map[string]any{"expect": "ok {version}", "retry_for": "2s", "rescue": "look at {version}"}),
	)
	rec := map[string]any{"projects": []any{map[string]any{
		"project_id": e.pid, "repo": e.repo, "dir": e.steps,
		"running": step("which version runs", []string{filepath.Join(e.steps, "check.sh")}, map[string]any{"rescue": "ask the hub"}),
		"steps":   steps,
		"rollback": []any{
			step("deploy", []string{filepath.Join(e.steps, "deploy.sh"), "{previous}"}, nil),
			step("check", []string{filepath.Join(e.steps, "check.sh")}, map[string]any{"expect": "ok {previous}"}),
		},
	}}}
	b, _ := json.Marshal(rec)
	e.recipes = filepath.Join(e.steps, "recipes.json")
	if err := os.WriteFile(e.recipes, b, 0o600); err != nil {
		e.t.Fatal(err)
	}
}

func (e *releaseEnv) head() string { return strings.TrimSpace(gitIn(e.t, e.repo, "rev-parse", "HEAD")) }

func (e *releaseEnv) running() string {
	b, _ := os.ReadFile(filepath.Join(e.steps, "running"))
	return string(b)
}

func (e *releaseEnv) startRelease(version, commit string) int64 {
	e.t.Helper()
	id, err := e.st.StartRelease(e.pid, version, commit, nil, store.UserActor(1))
	if err != nil {
		e.t.Fatal(err)
	}
	return id
}

func (e *releaseEnv) waitReported(taskID int64) *store.Release {
	e.t.Helper()
	var r *store.Release
	e.waitFor("the release report", 30*time.Second, func() bool {
		r, _ = e.st.ReleaseOf(taskID)
		return r != nil && r.ReportedAt != ""
	})
	return r
}

func stepNames(r *store.Release) []string {
	var out []string
	for _, s := range r.Steps {
		out = append(out, s.Name+":"+s.Outcome)
	}
	return out
}

// R2, RL-6: the worker sits in an open writing session, a merge would come
// first otherwise, and still the release is claimed. The tag is made
// before the first deploy step, and the hub learns what ran before.
func TestR2_ReleaseRunsAndTags(t *testing.T) {
	e := newReleaseEnv(t, goodCheck)
	head := e.head()
	task := e.startRelease("0.6.0", head)
	e.start(e.config(worker.EnvRecipes, e.recipes))
	r := e.waitReported(task)
	if r.Outcome != "success" || r.TaskState != store.TaskDone {
		t.Fatalf("release %+v\n%s", r, e.log.String())
	}
	if got := strings.Join(stepNames(r), " "); got != "which version runs:pass tag 0.6.0:pass deploy:pass check:pass" {
		t.Errorf("steps %s", got)
	}
	if tag := strings.TrimSpace(gitIn(t, e.repo, "rev-parse", "0.6.0^{commit}")); tag != head {
		t.Errorf("tag on %s, want %s", tag, head)
	}
	if e.running() != "0.6.0" {
		t.Errorf("running %q", e.running())
	}
	if r.Previous != "0.5.1" || r.PreviousCommit == "" {
		t.Errorf("previous %q %q", r.Previous, r.PreviousCommit)
	}
	page, _ := e.st.Release(e.pid)
	if page.GoBackTo == nil || page.GoBackTo.Version != "0.5.1" {
		t.Errorf("go back to %+v", page.GoBackTo)
	}
}

// R2, RL-7: a worker without a recipe does not get the release.
func TestR2_NoRecipeNoRelease(t *testing.T) {
	e := newReleaseEnv(t, goodCheck)
	task := e.startRelease("0.6.0", e.head())
	e.start(e.config())
	time.Sleep(2 * time.Second)
	if tk, _ := e.st.Task(task); tk.State != store.TaskReady {
		t.Fatalf("the release is %s", tk.State)
	}
}

// R3, RL-9: an existing tag, a commit that is not on the base branch and
// a bad version are refused, and no step runs.
func TestR3_ChecksRefuse(t *testing.T) {
	e := newReleaseEnv(t, goodCheck)
	stop := e.start(e.config(worker.EnvRecipes, e.recipes))

	task := e.startRelease("0.5.1", e.head())
	if r := e.waitReported(task); r.Outcome != "failure" || len(r.Steps) != 0 || !strings.Contains(r.Summary, "exists already") {
		t.Errorf("existing tag: %+v", r)
	}

	gitIn(t, e.repo, "checkout", "-q", "-b", "side")
	os.WriteFile(filepath.Join(e.repo, "side.txt"), []byte("x"), 0o644)
	gitIn(t, e.repo, "add", "-A")
	gitIn(t, e.repo, "commit", "-qm", "side")
	side := e.head()
	gitIn(t, e.repo, "checkout", "-q", "main")
	task = e.startRelease("0.6.0", side)
	if r := e.waitReported(task); r.Outcome != "failure" || len(r.Steps) != 0 || !strings.Contains(r.Summary, "not on the base branch") {
		t.Errorf("side commit: %+v", r)
	}

	stop()
	task = e.startRelease("0.6.1", e.head())
	if _, err := e.st.DB().Exec(`UPDATE releases SET version = '1.2' WHERE task_id = ?`, task); err != nil {
		t.Fatal(err)
	}
	e.start(e.config(worker.EnvRecipes, e.recipes))
	if r := e.waitReported(task); r.Outcome != "failure" || len(r.Steps) != 0 || !strings.Contains(r.Summary, "not X.Y.Z") {
		t.Errorf("bad version: %+v", r)
	}
	if e.running() != "0.5.1" {
		t.Errorf("something was deployed: %q", e.running())
	}
}

// R4, RL-14: a check that fails after the deploy makes the worker go back
// by itself, and the report says so with the rescue command.
func TestR4_FailedCheckGoesBack(t *testing.T) {
	e := newReleaseEnv(t, stuckCheck)
	task := e.startRelease("0.6.0", e.head())
	e.start(e.config(worker.EnvRecipes, e.recipes))
	r := e.waitReported(task)
	if r.Outcome != "failure" || r.TaskState != store.TaskFailed || !strings.Contains(r.Summary, "went back to 0.5.1") {
		t.Fatalf("release %+v", r)
	}
	if got := strings.Join(stepNames(r), " "); got != "which version runs:pass tag 0.6.0:pass deploy:pass check:fail go back: deploy:pass go back: check:pass" {
		t.Errorf("steps %s", got)
	}
	if e.running() != "0.5.1" || r.Rescue != "look at 0.6.0" {
		t.Errorf("running %q, rescue %q", e.running(), r.Rescue)
	}
	if err := e.st.Retry(task, store.UserActor(1)); err == nil {
		t.Error("a failed release was retried")
	}
}

// R5, RL-15: a worker killed during a step reports, at its next start,
// that the step's result is not known, with the step's rescue command.
func TestR5_KilledWorkerReportsAfterRestart(t *testing.T) {
	e := newReleaseEnv(t, goodCheck)
	e.writeRecipe([]map[string]any{{"name": "slow", "run": []string{filepath.Join(e.steps, "slow.sh")}, "timeout": "5m", "deploy": true, "rescue": "check the server"}})
	task := e.startRelease("0.6.0", e.head())
	p := e.startBinary(worker.EnvRecipes, e.recipes)
	e.waitFor("the slow step", 30*time.Second, func() bool {
		_, err := os.Stat(filepath.Join(e.steps, "slow-started"))
		return err == nil
	})
	p.cmd.Process.Kill()
	p.cmd.Wait()
	if r, _ := e.st.ReleaseOf(task); r.ReportedAt != "" {
		t.Fatalf("reported before the restart: %+v", r)
	}
	e.start(e.config(worker.EnvRecipes, e.recipes))
	r := e.waitReported(task)
	if r.Outcome != "failure" || !strings.Contains(r.Summary, `in the step "slow"`) || r.Rescue != "check the server" {
		t.Fatalf("release %+v", r)
	}
}

// R6, RL-17: going back works once, to the release just before; then it
// is refused by the hub, and by the worker if the hub asks anyway.
func TestR6_GoBackOnceOnly(t *testing.T) {
	e := newReleaseEnv(t, goodCheck)
	e.start(e.config(worker.EnvRecipes, e.recipes))
	first := e.startRelease("0.6.0", e.head())
	e.waitReported(first)
	page, _ := e.st.Release(e.pid)
	back, err := e.st.GoBack(e.pid, page.GoBackTo.ID, store.UserActor(1))
	if err != nil {
		t.Fatal(err)
	}
	r := e.waitReported(back)
	if r.Outcome != "success" || !r.GoingBack || e.running() != "0.5.1" {
		t.Fatalf("going back: %+v, running %q", r, e.running())
	}
	if got := strings.Join(stepNames(r), " "); got != "which version runs:pass go back: deploy:pass go back: check:pass" {
		t.Errorf("steps %s", got)
	}
	page, _ = e.st.Release(e.pid)
	if page.GoBackTo != nil {
		t.Errorf("a second go back is offered: %+v", page.GoBackTo)
	}
	// The hub is asked anyway: the worker refuses on its own.
	tid := e.goBackTask("0.5.1")
	if r := e.waitReported(tid); r.Outcome != "failure" || !strings.Contains(r.Summary, "going back further needs the terminal") {
		t.Errorf("second go back: %+v", r)
	}
}

func (e *releaseEnv) setCheck(script string) {
	e.t.Helper()
	if err := os.WriteFile(filepath.Join(e.steps, "check.sh"), []byte(script), 0o755); err != nil {
		e.t.Fatal(err)
	}
}

// RL-12: a failed first release made its tag; the next release must go
// back to what really runs, not to the highest tag.
func TestR11_PreviousAfterAFailedReleaseWithItsTag(t *testing.T) {
	e := newReleaseEnv(t, stuckCheck)
	e.start(e.config(worker.EnvRecipes, e.recipes))
	first := e.startRelease("0.6.0", e.head())
	if r := e.waitReported(first); r.Outcome != "failure" || e.running() != "0.5.1" {
		t.Fatalf("first release %+v, running %q", r, e.running())
	}
	gitIn(t, e.repo, "rev-parse", "0.6.0") // its tag was made
	// The next one deploys, then its check fails: the rollback must deploy
	// 0.5.1, which runs, not 0.6.0, which never ran.
	second := e.startRelease("0.6.1", e.head())
	r := e.waitReported(second)
	if r.Outcome != "failure" || !strings.Contains(r.Summary, "went back to 0.5.1") || e.running() != "0.5.1" {
		t.Fatalf("second release %+v, running %q", r, e.running())
	}
}

// RL-12, RL-17: a version deployed by hand after this worker's release is
// what runs: the next release goes back to it, and going back to the
// release before the worker's own is refused.
func TestR11_VersionDeployedByHand(t *testing.T) {
	e := newReleaseEnv(t, goodCheck)
	e.start(e.config(worker.EnvRecipes, e.recipes))
	if r := e.waitReported(e.startRelease("0.6.0", e.head())); r.Outcome != "success" {
		t.Fatalf("first release %+v", r)
	}
	// By hand: tag 0.6.1 and deploy it.
	gitIn(t, e.repo, "tag", "-a", "0.6.1", "-m", "Release 0.6.1")
	os.WriteFile(filepath.Join(e.steps, "running"), []byte("0.6.1"), 0o644)

	back := e.goBackTask("0.5.1")
	if r := e.waitReported(back); r.Outcome != "failure" || !strings.Contains(r.Summary, "0.6.1 runs now, not 0.6.0") || e.running() != "0.6.1" {
		t.Fatalf("going back %+v, running %q", r, e.running())
	}
	r := e.waitReported(e.startRelease("0.6.2", e.head()))
	if r.Outcome != "success" || r.Previous != "0.6.1" {
		t.Fatalf("release after the hand deploy %+v", r)
	}
}

// RL-12: when the project can't say which version runs, or that version
// has no tag, nothing runs: no tag, no deploy.
func TestR11_UnknownRunningVersionRefuses(t *testing.T) {
	e := newReleaseEnv(t, "#!/bin/sh\necho ok\n")
	e.start(e.config(worker.EnvRecipes, e.recipes))
	r := e.waitReported(e.startRelease("0.6.0", e.head()))
	if r.Outcome != "failure" || !strings.Contains(r.Summary, "exactly one version") || e.running() != "0.5.1" {
		t.Fatalf("no version: %+v, running %q", r, e.running())
	}
	e.setCheck(goodCheck)
	os.WriteFile(filepath.Join(e.steps, "running"), []byte("0.5.9"), 0o644)
	r = e.waitReported(e.startRelease("0.6.1", e.head()))
	if r.Outcome != "failure" || !strings.Contains(r.Summary, "0.5.9 runs now, but it has no tag") || e.running() != "0.5.9" {
		t.Fatalf("no tag: %+v, running %q", r, e.running())
	}
	if out, _ := exec.Command("git", "-C", e.repo, "tag", "--list", "0.6.*").Output(); len(out) != 0 {
		t.Errorf("tags were made: %s", out)
	}
}

// A step whose exit code says it failed for good, like a failed image
// build, ends at once even with a long retry_for; nothing is deployed.
func TestR13_StopOnExitEndsRetriesAtOnce(t *testing.T) {
	e := newReleaseEnv(t, goodCheck)
	os.WriteFile(filepath.Join(e.steps, "image.sh"), []byte("#!/bin/sh\necho 'the image build failed'\nexit 2\n"), 0o755)
	e.writeRecipe([]map[string]any{{"name": "wait for the image", "run": []string{filepath.Join(e.steps, "image.sh")}, "timeout": "1m",
		"retry_for": "30m", "after_tag": true, "stop_on_exit": []int{2}, "rescue": "look at the build"}})
	e.start(e.config(worker.EnvRecipes, e.recipes))
	started := time.Now()
	r := e.waitReported(e.startRelease("0.6.0", e.head()))
	if r.Outcome != "failure" || r.Rescue != "look at the build" || e.running() != "0.5.1" || time.Since(started) > 20*time.Second {
		t.Fatalf("release %+v after %s, running %q", r, time.Since(started), e.running())
	}
	if last := r.Steps[len(r.Steps)-1]; last.Name != "wait for the image" || !strings.Contains(last.Log, "failed for good") || strings.Contains(last.Log, "try 2") {
		t.Errorf("last step %+v", last)
	}
}
