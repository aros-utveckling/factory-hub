package worker

// The worker's update of itself, with factory-swap (RL-20 to RL-24). This
// file is on factory-hub's never list: the factory must not change it.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/version"
)

// Settings factory-swap gives the worker it starts.
const (
	// EnvSwapDir is factory-swap's folder. Without it the worker does not
	// update itself.
	EnvSwapDir = "FACTORY_SWAP_DIR"
	// EnvSwapTrial is the file the new worker writes its version to once
	// it counts as good (RL-23). Set only on a trial start.
	EnvSwapTrial = "FACTORY_SWAP_TRIAL"
)

// SwapExit is the exit code that asks factory-swap to swap workers; the
// request is in request.json in the swap folder.
const SwapExit = 75

// ErrSwap ends Run so that the program exits with SwapExit.
var ErrSwap = errors.New("swap requested")

// ErrTrialFailed ends Run of a new worker that is not good, so
// factory-swap puts the old one back at once.
var ErrTrialFailed = errors.New("the new worker is not good")

// SwapRequest is request.json: what factory-swap must do.
type SwapRequest struct {
	Action  string `json:"action"` // update or back
	Version string `json:"version"`
}

// SwapResult is result.json: what factory-swap did last.
type SwapResult struct {
	Action  string `json:"action"`
	OK      bool   `json:"ok"`
	Version string `json:"version"`
	Reason  string `json:"reason"`
	At      string `json:"at"`
}

// Files in the swap folder.
const (
	SwapRequestFile = "request.json"
	SwapResultFile  = "result.json"
	SwapFailedFile  = "trial-failed" // why a new worker is not good
)

// trialWait is how long a new worker tries to reach the hub; factory-swap
// gives up at 5 minutes (RL-23).
const trialWait = 4 * time.Minute

// updateSelf builds the new worker from the release's tag and asks
// factory-swap to start it (RL-20 to RL-22).
func (w *Worker) updateSelf(ctx context.Context, st *releaseState, rc *Recipe, repo string) {
	done := fmt.Sprintf("Released %s and deployed it; every check passed.", st.Version)
	res := w.beginStep(st, "update the worker to "+st.Version)
	if why := w.mayUpdate(ctx, repo, st); why != "" {
		res.Outcome, res.Log, res.Rescue = "skipped", why, w.fill(rc.Rescue, st, repo)
		w.endStep(st, res)
		w.finishRelease(ctx, st, "success", done+" The worker did not update itself: "+why, res.Rescue)
		return
	}
	log, err := w.buildSelf(ctx, rc, repo, st)
	if err != nil {
		res.Outcome, res.Log, res.Rescue = "fail", log+"\n"+err.Error(), w.fill(rc.Rescue, st, repo)
		w.endStep(st, res)
		w.finishRelease(ctx, st, "success", done+" The worker could not build its new version, so it keeps "+version.Version+".", res.Rescue)
		return
	}
	st.BoxesReady = nil
	for id, ck := range w.boxChecks {
		if ck != nil && ck.OK {
			st.BoxesReady = append(st.BoxesReady, id)
		}
	}
	st.OldVersion = version.Version
	w.waitTestsIdle(ctx)
	st.Phase = phaseUpdate
	st.Running = res.Name
	if err := w.save(releaseFile, st); err == nil {
		err = writeJSON(filepath.Join(w.cfg.SwapDir, SwapRequestFile), SwapRequest{Action: "update", Version: st.Version})
	}
	if err != nil {
		w.holdTests.Store(false)
		res.Outcome, res.Log, res.Rescue = "fail", "could not ask factory-swap: "+err.Error(), w.fill(rc.Rescue, st, repo)
		st.Running = ""
		w.endStep(st, res)
		w.finishRelease(ctx, st, "success", done+" The worker could not ask factory-swap to update it.", res.Rescue)
		return
	}
	w.logf("run %d: built factory-worker %s; asking factory-swap to start it", st.RunID, st.Version)
	w.swapRequested = true
}

// mayUpdate says why the worker must not update itself, or "".
func (w *Worker) mayUpdate(ctx context.Context, repo string, st *releaseState) string {
	if w.cfg.SwapDir == "" {
		return "it was not started by factory-swap (" + EnvSwapDir + " is not set), so nothing could put the old one back"
	}
	if !versionRe.MatchString(version.Version) {
		return fmt.Sprintf("it runs a build without a version (%q), so it can't tell what changed (RL-22)", version.Version)
	}
	if version.Version == st.Version {
		return "it runs " + st.Version + " already"
	}
	pb := w.boxes.boxFor(st.ProjectID, st.Repo)
	if pb == nil || len(pb.NeverPaths) == 0 {
		return "the box settings have no never list for this project, so the worker can't check its own protected files (RL-22)"
	}
	if _, err := w.gitOut(ctx, repo, "rev-parse", "--verify", "refs/tags/"+version.Version+"^{commit}"); err != nil {
		return "the tag " + version.Version + " of the version it runs is not in the repo"
	}
	bad, err := w.neverChanges(ctx, repo, pb, "refs/tags/"+version.Version, "refs/tags/"+st.Version)
	if err != nil {
		return "could not compare the versions: " + cleanErr(err)
	}
	if len(bad) > 0 {
		return "never files changed since " + version.Version + ": " + quoteAll(bad) + ". Update it by hand after reading them (RL-22)"
	}
	return ""
}

// buildSelf builds factory-worker from a clean copy of the tag on the
// host, without make and without downloads (RL-21), into the swap
// folder's next/.
func (w *Worker) buildSelf(ctx context.Context, rc *Recipe, repo string, st *releaseState) (string, error) {
	work, err := os.MkdirTemp(w.cfg.Dir, "selfbuild-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(work)
	src := filepath.Join(work, "src")
	tarFile := filepath.Join(work, "src.tar")
	if err := w.safeGit(ctx, repo, "archive", "--format=tar", "-o", tarFile, "refs/tags/"+st.Version); err != nil {
		return "", err
	}
	if err := os.Mkdir(src, 0o700); err != nil {
		return "", err
	}
	if out, err := exec.CommandContext(ctx, "tar", "--no-same-owner", "--no-same-permissions", "-xf", tarFile, "-C", src).CombinedOutput(); err != nil {
		return string(out), fmt.Errorf("unpack the tag: %w", err)
	}
	goProg := rc.Go
	if goProg == "" {
		goProg = "go"
	}
	next := filepath.Join(w.cfg.SwapDir, "next")
	if err := os.MkdirAll(next, 0o700); err != nil {
		return "", err
	}
	out := filepath.Join(next, "factory-worker")
	os.Remove(out)
	commit, _ := w.gitOut(ctx, repo, "rev-parse", "--short", "refs/tags/"+st.Version+"^{commit}")
	ldflags := "-X github.com/aros-utveckling/factory-hub/internal/version.Version=" + st.Version +
		" -X github.com/aros-utveckling/factory-hub/internal/version.Commit=" + commit
	env := append(stepEnv(os.Getenv, []string{"GOPATH", "GOMODCACHE", "GOCACHE"}),
		"CGO_ENABLED=0", "GOTOOLCHAIN=local", "GOFLAGS=-mod=readonly", "GOPROXY=off", "GOSUMDB=off", "GOWORK=off")
	log, err := runProgram(ctx, src, env, 15*time.Minute, []string{goProg, "build", "-trimpath", "-ldflags", ldflags, "-o", out, "./cmd/factory-worker"})
	if err != nil {
		return log, fmt.Errorf("go build: %w", err)
	}
	v, err := runProgram(ctx, next, stepEnv(os.Getenv, nil), time.Minute, []string{out, "--version"})
	if err != nil || !strings.Contains(v, "factory-worker "+st.Version+" ") {
		return log + v, fmt.Errorf("the new program says %q, not version %s", strings.TrimSpace(v), st.Version)
	}
	return log, nil
}

// workerForGoingBack decides the worker's part of going back (RL-18):
// "skip" when it runs the target version already, "back" when
// factory-swap keeps exactly the target in previous/, else "stop": it has
// then reported, and nothing was changed.
func (w *Worker) workerForGoingBack(ctx context.Context, st *releaseState, rc *Recipe, repo string) string {
	res := w.beginStep(st, "put the worker back to "+st.Version)
	if version.Version == st.Version {
		res.Outcome, res.Log = "skipped", "factory-worker "+st.Version+" runs already"
		w.endStep(st, res)
		return "skip"
	}
	kept := "nothing"
	if w.cfg.SwapDir != "" {
		kept = w.keptVersion(ctx)
		if kept == st.Version {
			// requestBack records the step.
			st.Running = ""
			return "back"
		}
	}
	why := fmt.Sprintf("the worker runs %s and factory-swap keeps %s in previous/, not %s", version.Version, kept, st.Version)
	if w.cfg.SwapDir == "" {
		why = fmt.Sprintf("the worker runs %s and was not started by factory-swap", version.Version)
	}
	res.Outcome, res.Log = "fail", why+"; nothing was changed"
	res.Rescue = w.fill(rc.Rescue, st, repo)
	if res.Rescue == "" {
		res.Rescue = "factory-swap --status"
	}
	w.endStep(st, res)
	w.finishRelease(ctx, st, "failure", fmt.Sprintf("Going back stopped before anything changed: %s. Install the worker %s by hand, then go back again.", why, st.Version), res.Rescue)
	return "stop"
}

// keptVersion is the version of the worker in factory-swap's previous/,
// or a word saying why there is none.
func (w *Worker) keptVersion(ctx context.Context) string {
	prog := filepath.Join(w.cfg.SwapDir, "previous", "factory-worker")
	if _, err := os.Stat(prog); err != nil {
		return "no worker"
	}
	out, err := runProgram(ctx, filepath.Dir(prog), stepEnv(os.Getenv, nil), time.Minute, []string{prog, "--version"})
	f := strings.Fields(out)
	if err != nil || len(f) < 2 || f[0] != "factory-worker" || !versionRe.MatchString(f[1]) {
		return "a worker that does not say its version"
	}
	return f[1]
}

// requestBack asks factory-swap to put the previous worker back before the
// hub goes back (RL-18). The old worker then runs the rest.
func (w *Worker) requestBack(ctx context.Context, st *releaseState, rc *Recipe) {
	res := w.beginStep(st, "put the worker back to "+st.Version)
	why := ""
	if w.cfg.SwapDir == "" {
		why = "it was not started by factory-swap"
	} else if _, err := os.Stat(filepath.Join(w.cfg.SwapDir, "previous", "factory-worker")); err != nil {
		why = "factory-swap keeps no previous worker"
	}
	if why != "" {
		res.Outcome, res.Log = "fail", why+"; nothing was changed, the hub did not go back"
		res.Rescue = "factory-swap --status"
		w.endStep(st, res)
		w.finishRelease(ctx, st, "failure", "Going back stopped before the hub: the worker must go back first, and "+why+". Go back by hand.", res.Rescue)
		return
	}
	w.waitTestsIdle(ctx)
	st.Phase = phaseBack
	st.OldVersion = version.Version
	err := w.save(releaseFile, st)
	if err == nil {
		err = writeJSON(filepath.Join(w.cfg.SwapDir, SwapRequestFile), SwapRequest{Action: "back", Version: st.Version})
	}
	if err != nil {
		w.holdTests.Store(false)
		res.Outcome, res.Log = "fail", "could not ask factory-swap: "+err.Error()
		w.endStep(st, res)
		w.finishRelease(ctx, st, "failure", "Going back stopped before the hub: the worker could not ask factory-swap to put the previous worker back.", "factory-swap --status")
		return
	}
	w.logf("run %d: asking factory-swap to put the previous worker back", st.RunID)
	w.swapRequested = true
}

// resumeRelease goes on with a release kept across a restart (RL-15): a
// swap's result, the hub's rollback after the worker went back, or the
// report of a release the worker stopped in. It returns ErrTrialFailed
// when this new worker is not good.
func (w *Worker) resumeRelease(ctx context.Context) error {
	var st releaseState
	if ok, err := w.load(releaseFile, &st); !ok || err != nil {
		return nil
	}
	rc := w.recipes.recipeFor(st.ProjectID, st.Repo)
	runCtx, lose := context.WithCancelCause(ctx)
	defer lose(nil)
	stopLease := w.keepLease(runCtx, lose, st.RunID, time.Time{})
	defer stopLease()
	repo := filepath.Join(w.cfg.Dir, "repos", fmt.Sprint(st.ProjectID))
	switch st.Phase {
	case phaseUpdate:
		return w.resumeUpdate(ctx, &st, rc, repo)
	case phaseBack:
		res := StepResult{Name: st.Running, StartedAt: w.clk.Now().UTC().Format(time.RFC3339)}
		if res.Name == "" {
			res.Name = "put the worker back to " + st.Version
		}
		var sr SwapResult
		readJSON(filepath.Join(w.cfg.SwapDir, SwapResultFile), &sr)
		if sr.Action != "back" || !sr.OK || version.Version != st.Version {
			if sr.Reason == "" || (sr.OK && version.Version != st.Version) {
				sr.Reason = "factory-worker " + version.Version + " runs, not " + st.Version
			}
			res.Outcome, res.Log, res.Rescue = "fail", "factory-swap did not put the previous worker back: "+sr.Reason, "factory-swap --status"
			w.endStep(&st, res)
			w.finishRelease(ctx, &st, "failure", "Going back stopped before the hub: the worker could not go back first.", res.Rescue)
			return nil
		}
		res.Outcome, res.Log = "pass", "factory-worker "+version.Version+" runs again"
		w.endStep(&st, res)
		if rc == nil {
			w.finishRelease(ctx, &st, "failure", "The worker went back, but no recipe matches the project any more.", "")
			return nil
		}
		w.goBackSteps(ctx, &st, rc, fills{version: st.Version, commit: st.Commit, previous: st.Version, repo: repo})
		return nil
	}
	summary := "The worker stopped during the release"
	rescue := ""
	if st.Running != "" {
		summary += fmt.Sprintf(", in the step %q, so its result is not known", st.Running)
		if rc != nil {
			for _, s := range append(append([]Step{}, rc.Steps...), rc.Rollback...) {
				if s.Name == st.Running || "go back: "+s.Name == st.Running {
					rescue = fills{version: st.Version, commit: st.Commit, previous: st.Previous, repo: repo}.apply(s.Rescue)
				}
			}
		}
	}
	w.finishRelease(ctx, &st, "failure", summary+". Check what runs before you release again.", rescue)
	return nil
}

// resumeUpdate is the start after a swap. The new worker checks that it
// is good (RL-23); the old one, put back, reports why the new one was not.
func (w *Worker) resumeUpdate(ctx context.Context, st *releaseState, rc *Recipe, repo string) error {
	done := fmt.Sprintf("Released %s and deployed it; every check passed.", st.Version)
	res := StepResult{Name: st.Running, StartedAt: w.clk.Now().UTC().Format(time.RFC3339)}
	if res.Name == "" {
		res.Name = "update the worker to " + st.Version
	}
	st.Running = ""
	rescue := ""
	if rc != nil {
		rescue = w.fill(rc.Rescue, st, repo)
	}
	if version.Version != st.Version {
		var sr SwapResult
		readJSON(filepath.Join(w.cfg.SwapDir, SwapResultFile), &sr)
		why := sr.Reason
		if why == "" {
			why = "factory-swap gave no reason"
		}
		res.Outcome, res.Log, res.Rescue = "fail", "factory-worker "+version.Version+" runs again: "+why, rescue
		w.endStep(st, res)
		w.finishRelease(ctx, st, "success", done+" The new worker was not good, so factory-swap put "+version.Version+" back: "+why, rescue)
		return nil
	}
	// This is the new worker. Good means: every box that was ready is
	// ready, and the hub answers a claim with the new version.
	var notReady []string
	for _, id := range st.BoxesReady {
		if ck := w.boxChecks[id]; ck == nil || !ck.OK {
			why := "not checked"
			if ck != nil {
				why = ck.Problem
			}
			notReady = append(notReady, fmt.Sprintf("project %d: %s", id, why))
		}
	}
	if len(notReady) > 0 {
		reason := "boxes that were ready are not: " + strings.Join(notReady, "; ")
		w.logf("this new worker is not good: %s", reason)
		os.WriteFile(filepath.Join(w.cfg.SwapDir, SwapFailedFile), []byte(reason), 0o600)
		return ErrTrialFailed
	}
	deadline := time.Now().Add(trialWait)
	for {
		_, err := w.hub.claim(ctx, 0, w.workAsk())
		if err == nil {
			break
		}
		if ctx.Err() != nil || time.Now().After(deadline) {
			reason := "it could not reach the hub: " + cleanErr(err)
			os.WriteFile(filepath.Join(w.cfg.SwapDir, SwapFailedFile), []byte(reason), 0o600)
			return ErrTrialFailed
		}
		w.sleepReal(ctx, 5*time.Second)
	}
	if w.cfg.SwapTrial != "" {
		if err := os.WriteFile(w.cfg.SwapTrial, []byte(version.Version), 0o600); err != nil {
			w.logf("could not tell factory-swap that this worker is good: %v", err)
		}
	}
	w.logf("this new worker %s reached the hub and every box that was ready is ready", version.Version)
	res.Outcome, res.Log = "pass", fmt.Sprintf("factory-worker %s runs; it reached the hub and %d boxes are ready", version.Version, len(st.BoxesReady))
	w.endStep(st, res)
	w.finishRelease(ctx, st, "success", done+" The worker updated itself to "+st.Version+".", "")
	return nil
}

func (w *Worker) fill(v string, st *releaseState, repo string) string {
	return fills{version: st.Version, commit: st.Commit, previous: st.Previous, repo: repo}.apply(v)
}

// waitTestsIdle stops new test runs and waits for one that runs, so no
// other run goes on while the worker swaps (RL-20).
func (w *Worker) waitTestsIdle(ctx context.Context) {
	w.holdTests.Store(true)
	for w.testBusy.Load() && ctx.Err() == nil {
		w.sleepReal(ctx, time.Second)
	}
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func readJSON(path string, v any) bool {
	b, err := os.ReadFile(path)
	return err == nil && json.Unmarshal(b, v) == nil
}
