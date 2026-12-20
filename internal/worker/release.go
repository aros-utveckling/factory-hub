package worker

// Release tasks (req-release.md). No Claude runs here (RL-5). This file
// is on factory-hub's never list: the factory must not change it.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// ReleaseClaim is a release claim's content: nothing else from the hub
// reaches a step (RL-8).
type ReleaseClaim struct {
	Version   string `json:"version"`
	Commit    string `json:"commit"`
	GoingBack bool   `json:"going_back"`
}

// StepResult is one step's result in a release report (RL-25).
type StepResult struct {
	Name      string `json:"name"`
	Outcome   string `json:"outcome"` // pass, fail or skipped
	Log       string `json:"log,omitempty"`
	Rescue    string `json:"rescue,omitempty"`
	StartedAt string `json:"started_at,omitempty"`
	EndedAt   string `json:"ended_at,omitempty"`
}

// State files of releases.
const (
	releaseFile  = "release.json"  // the release in progress (RL-15)
	deployedFile = "deployed.json" // what this worker last deployed, per project (RL-17)
)

// Release phases kept in releaseFile.
const (
	phaseSteps  = "steps"         // running the recipe's steps
	phaseUpdate = "worker-update" // the swap program starts the new worker (RL-23)
	phaseBack   = "worker-back"   // going back: the worker first (RL-18)
)

// releaseState is a release in progress. It is written before each step,
// so a restart knows how far it got (RL-15).
type releaseState struct {
	RunID       int64        `json:"run_id"`
	ProjectID   int64        `json:"project_id"`
	ProjectName string       `json:"project_name"`
	Repo        string       `json:"repo"`
	Version     string       `json:"version"`
	Commit      string       `json:"commit"`
	Previous    string       `json:"previous"`
	GoingBack   bool         `json:"going_back"`
	Phase       string       `json:"phase"`
	Running     string       `json:"running,omitempty"` // the step that runs now
	Steps       []StepResult `json:"steps"`
	Outcome     string       `json:"outcome,omitempty"`
	Summary     string       `json:"summary,omitempty"`
	Rescue      string       `json:"rescue,omitempty"`
	// PreviousCommit is the commit of Previous, for going back.
	PreviousCommit string `json:"previous_commit,omitempty"`
	// BoxesReady are the projects whose box was ready before the worker
	// updated itself; the new one must have them all ready (RL-23).
	BoxesReady []int64 `json:"boxes_ready,omitempty"`
	// OldVersion is the version that asked for the update.
	OldVersion string `json:"old_version,omitempty"`
}

// deployedProject is what this worker last deployed of a project.
type deployedProject struct {
	Version  string `json:"version"`
	Previous string `json:"previous"`  // the release before it, for going back
	WentBack bool   `json:"went_back"` // reached by going back: no further (RL-17)
}

var (
	versionRe = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)
	commitRe  = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// maxStepLog caps one step's log in the report.
const maxStepLog = 60 << 10

// handleRelease runs a release task: checks, then the recipe's steps, with
// the rollback after a failed deploy, then the worker's own update.
func (w *Worker) handleRelease(ctx, runCtx context.Context, c *Claim) {
	rc := w.recipes.recipeFor(c.Project.ID, c.Project.RepoURL)
	st := &releaseState{RunID: c.RunID, ProjectID: c.Project.ID, ProjectName: c.Project.Name, Repo: c.Project.RepoURL}
	if c.Release != nil {
		st.Version, st.Commit, st.GoingBack = c.Release.Version, c.Release.Commit, c.Release.GoingBack
	}
	if rc == nil {
		w.finishRelease(ctx, st, "failure", "This worker has no recipe that matches this project's ID and repo, so nothing ran.", "")
		return
	}
	repo, err := w.updateClone(runCtx, c)
	if err == nil {
		err = w.git(runCtx, repo, "fetch", "--no-recurse-submodules", "origin", "+refs/tags/*:refs/tags/*")
	}
	if err != nil {
		if w.ended(runCtx, c.RunID) {
			return
		}
		w.giveBack(c.RunID, "could not update the project's repo: "+cleanErr(err), w.clk.Now().Add(15*time.Minute))
		return
	}
	if why := w.checkRelease(runCtx, repo, c, st); why != "" {
		w.logf("run %d: release refused: %s", c.RunID, why)
		w.finishRelease(ctx, st, "failure", "Nothing changed: "+why, "")
		return
	}
	st.Phase = phaseSteps
	w.save(releaseFile, st)
	f := fills{version: st.Version, commit: st.Commit, previous: st.Previous, repo: repo}
	if st.GoingBack {
		if rc.UpdateWorker {
			// RL-18: the worker goes back first, then the hub; never to a
			// worker older than the target.
			switch w.workerForGoingBack(ctx, st, rc, repo) {
			case "back":
				w.requestBack(ctx, st, rc)
				return
			case "stop":
				return
			}
		}
		w.goBackSteps(ctx, st, rc, f)
		return
	}
	if !w.releaseSteps(ctx, st, rc, f, repo) {
		return
	}
	w.setDeployed(st.ProjectID, deployedProject{Version: st.Version, Previous: st.Previous})
	if rc.UpdateWorker {
		w.updateSelf(ctx, st, rc, repo)
		return
	}
	w.finishRelease(ctx, st, "success", fmt.Sprintf("Released %s and deployed it; every check passed.", st.Version), "")
}

// checkRelease does the checks of RL-9 and RL-17 in the worker's own
// fetch, and finds {previous}. It returns why the release must not run.
func (w *Worker) checkRelease(ctx context.Context, repo string, c *Claim, st *releaseState) string {
	if c.Release == nil || !versionRe.MatchString(st.Version) {
		return fmt.Sprintf("the version %q is not X.Y.Z with whole numbers", st.Version)
	}
	if !commitRe.MatchString(st.Commit) {
		return fmt.Sprintf("the commit %q is not a full commit ID", st.Commit)
	}
	tags, err := w.releaseTags(ctx, repo)
	if err != nil {
		return "could not read the repo's tags: " + cleanErr(err)
	}
	dep := w.deployed()[st.ProjectID]
	rc := w.recipes.recipeFor(st.ProjectID, st.Repo)
	if st.GoingBack {
		switch {
		case dep == nil:
			return "this worker has not deployed a release of this project, so it does not know what runs; going back needs the terminal"
		case dep.WentBack:
			return fmt.Sprintf("%s was reached by going back already; going back further needs the terminal", dep.Version)
		case dep.Previous != st.Version:
			return fmt.Sprintf("only %s, the release just before %s, can be deployed again from the hub; %s needs the terminal", dep.Previous, dep.Version, st.Version)
		case !tags[st.Version]:
			return fmt.Sprintf("the tag %s is not in the repo", st.Version)
		}
		if sha, err := w.gitOut(ctx, repo, "rev-parse", "--verify", "refs/tags/"+st.Version+"^{commit}"); err != nil || sha != st.Commit {
			return fmt.Sprintf("the tag %s is not on commit %s", st.Version, st.Commit)
		}
		running, _, why := w.runningVersion(ctx, st, rc, repo)
		if why != "" {
			return why
		}
		if running != dep.Version {
			return fmt.Sprintf("%s runs now, not %s, which this worker deployed; going back needs the terminal", running, dep.Version)
		}
		st.Previous = st.Version
		return ""
	}
	if tags[st.Version] {
		return fmt.Sprintf("the tag %s exists already; a release never moves a tag", st.Version)
	}
	if out, err := w.gitOut(ctx, repo, "ls-remote", "--tags", "origin", "refs/tags/"+st.Version); err != nil || strings.TrimSpace(out) != "" {
		return fmt.Sprintf("the tag %s exists already on the remote, or the remote could not be asked", st.Version)
	}
	base := c.readBranch()
	if _, err := w.gitOut(ctx, repo, "merge-base", "--is-ancestor", st.Commit, "refs/remotes/origin/"+base); err != nil {
		return fmt.Sprintf("the commit %s is not on the base branch %s", st.Commit, base)
	}
	running, sha, why := w.runningVersion(ctx, st, rc, repo)
	if why != "" {
		return why
	}
	if !lessVersion(running, st.Version) {
		return fmt.Sprintf("%s is not newer than %s, which runs now", st.Version, running)
	}
	if _, err := w.gitOut(ctx, repo, "merge-base", "--is-ancestor", sha, st.Commit); err != nil {
		return fmt.Sprintf("the commit %s does not contain %s (%s), which runs now: releasing it would deploy older code", short(st.Commit), running, short(sha))
	}
	st.Previous, st.PreviousCommit = running, sha
	return ""
}

// holdsWhole tells whether out holds want as a whole: a version in want
// never matches a longer one, so "ok 0.6.1" is not in "ok 0.6.10" nor in
// "ok 0.6.1.0".
func holdsWhole(out, want string) bool {
	word := func(c byte) bool {
		return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
	}
	for from := 0; ; {
		i := strings.Index(out[from:], want)
		if i < 0 {
			return false
		}
		i += from
		end := i + len(want)
		before := i == 0 || !word(want[0]) || !word(out[i-1]) && !(out[i-1] == '.' && i > 1 && word(out[i-2]))
		after := end == len(out) || !word(want[len(want)-1]) || !word(out[end]) && !(out[end] == '.' && end+1 < len(out) && word(out[end+1]))
		if before && after {
			return true
		}
		from = i + 1
	}
}

// releaseTags are the repo's tags that are versions.
func (w *Worker) releaseTags(ctx context.Context, repo string) (map[string]bool, error) {
	out, err := w.gitOut(ctx, repo, "tag", "--list")
	if err != nil {
		return nil, err
	}
	tags := map[string]bool{}
	for _, t := range strings.Fields(out) {
		if versionRe.MatchString(t) {
			tags[t] = true
		}
	}
	return tags, nil
}

// runningVersion runs the recipe's running step and returns the version
// that runs now with its tag's commit, or why it can't be known (RL-12).
// It never guesses.
func (w *Worker) runningVersion(ctx context.Context, st *releaseState, rc *Recipe, repo string) (string, string, string) {
	if rc == nil || rc.Running == nil {
		return "", "", "the recipe has no running step, so the worker can't tell which version runs now"
	}
	s := *rc.Running
	if s.Name == "" {
		s.Name = "which version runs"
	}
	res := w.runStep(ctx, st, s, fills{version: st.Version, commit: st.Commit, repo: repo})
	if res.Outcome != "pass" {
		return "", "", fmt.Sprintf("the step %q could not tell which version runs now", s.Name)
	}
	found := map[string]bool{}
	for _, m := range versionInText.FindAllStringSubmatch(res.Log, -1) {
		found[m[1]] = true
	}
	if len(found) != 1 {
		return "", "", fmt.Sprintf("the step %q must name exactly one version that runs now; it named %d", s.Name, len(found))
	}
	var running string
	for v := range found {
		running = v
	}
	sha, err := w.gitOut(ctx, repo, "rev-parse", "--verify", "refs/tags/"+running+"^{commit}")
	if err != nil {
		return "", "", fmt.Sprintf("%s runs now, but it has no tag in the repo, so nothing could go back to it", running)
	}
	return running, sha, ""
}

// versionInText finds X.Y.Z versions in a step's output.
var versionInText = regexp.MustCompile(`(?:^|[^0-9.])((?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*))(?:$|[^0-9.])`)

func lessVersion(a, b string) bool {
	ma, mb := versionRe.FindStringSubmatch(a), versionRe.FindStringSubmatch(b)
	if ma == nil || mb == nil {
		return false
	}
	for i := 1; i <= 3; i++ {
		x, _ := strconv.Atoi(ma[i])
		y, _ := strconv.Atoi(mb[i])
		if x != y {
			return x < y
		}
	}
	return false
}

// releaseSteps runs a new release's steps, with the tag before the first
// deploy step (RL-13) and the rollback after a failed deploy (RL-14). It
// reports whether every step passed; if not, it has reported.
func (w *Worker) releaseSteps(ctx context.Context, st *releaseState, rc *Recipe, f fills, repo string) bool {
	tagAt := 0
	for i, s := range rc.Steps {
		if s.Deploy || s.AfterTag {
			tagAt = i
			break
		}
	}
	deployed := false
	for i, s := range rc.Steps {
		if i == tagAt {
			if res := w.tagStep(ctx, st, repo); res.Outcome != "pass" {
				w.finishRelease(ctx, st, "failure", "The tag could not be made, so nothing was deployed: "+clip(res.Log, 300), "")
				return false
			}
		}
		deployed = deployed || s.Deploy
		res := w.runStep(ctx, st, s, f)
		if res.Outcome == "pass" {
			continue
		}
		if res.Outcome == "stopped" {
			return false
		}
		if !deployed {
			w.finishRelease(ctx, st, "failure", fmt.Sprintf("The step %q failed before anything was deployed; %s still runs.", s.Name, st.Previous), res.Rescue)
			return false
		}
		back := f
		back.previous = st.Previous
		w.logf("run %d: step %q failed after the deploy; going back to %s", st.RunID, s.Name, st.Previous)
		ok, rb := w.runSteps(ctx, st, rc.Rollback, back, "go back: ")
		if rb.Outcome == "stopped" {
			return false
		}
		if ok {
			w.finishRelease(ctx, st, "failure", fmt.Sprintf("The step %q failed, so the worker went back to %s by itself, and its checks passed.", s.Name, st.Previous), res.Rescue)
		} else {
			w.finishRelease(ctx, st, "failure", fmt.Sprintf("The step %q failed, and going back to %s failed too, at %q. What runs now is not known.", s.Name, st.Previous, rb.Name), firstNonEmpty(rb.Rescue, res.Rescue))
		}
		return false
	}
	return true
}

// goBackSteps deploys the release before the one that runs: the rollback
// steps with {previous} set to it (RL-17).
func (w *Worker) goBackSteps(ctx context.Context, st *releaseState, rc *Recipe, f fills) {
	f.previous = st.Version
	if ok, rb := w.runSteps(ctx, st, rc.Rollback, f, "go back: "); !ok {
		if rb.Outcome == "stopped" {
			return
		}
		w.finishRelease(ctx, st, "failure", fmt.Sprintf("Going back to %s failed at %q. What runs now is not known.", st.Version, rb.Name), rb.Rescue)
		return
	}
	w.setDeployed(st.ProjectID, deployedProject{Version: st.Version, WentBack: true})
	w.finishRelease(ctx, st, "success", fmt.Sprintf("Went back to %s; its checks passed.", st.Version), "")
}

// runSteps runs steps until one fails. It returns the failed one's result.
func (w *Worker) runSteps(ctx context.Context, st *releaseState, steps []Step, f fills, prefix string) (bool, StepResult) {
	for _, s := range steps {
		s.Name = prefix + s.Name
		if res := w.runStep(ctx, st, s, f); res.Outcome != "pass" {
			return false, res
		}
	}
	return true, StepResult{}
}

// tagStep makes and pushes the annotated tag on exactly the checked
// commit, never moving one (RL-13).
func (w *Worker) tagStep(ctx context.Context, st *releaseState, repo string) StepResult {
	res := w.beginStep(st, "tag "+st.Version)
	err := w.gitEnvRun(ctx, repo, commitEnv, "tag", "-a", st.Version, "-m", "Release "+st.Version, st.Commit)
	if err == nil {
		err = w.safeGit(ctx, repo, "push", "--no-verify", "origin", "refs/tags/"+st.Version)
	}
	if err != nil {
		res.Outcome, res.Log = "fail", cleanErr(err)
	} else {
		res.Outcome, res.Log = "pass", "pushed tag "+st.Version+" on "+st.Commit
	}
	return w.endStep(st, res)
}

func (w *Worker) gitEnvRun(ctx context.Context, repo string, env []string, args ...string) error {
	_, err := w.gitEnv(ctx, repo, env, args...)
	return err
}

func (w *Worker) beginStep(st *releaseState, name string) StepResult {
	st.Running = name
	w.save(releaseFile, st)
	w.logf("run %d: release step %q", st.RunID, name)
	return StepResult{Name: name, StartedAt: w.clk.Now().UTC().Format(time.RFC3339)}
}

func (w *Worker) endStep(st *releaseState, res StepResult) StepResult {
	res.EndedAt = w.clk.Now().UTC().Format(time.RFC3339)
	if len(res.Log) > maxStepLog {
		res.Log = "…" + res.Log[len(res.Log)-maxStepLog:]
	}
	st.Running = ""
	st.Steps = append(st.Steps, res)
	if err := w.save(releaseFile, st); err != nil {
		w.logf("run %d: could not save the release state: %v", st.RunID, err)
	}
	w.logf("run %d: release step %q: %s", st.RunID, res.Name, res.Outcome)
	return res
}

// runStep runs one recipe step: its program with fixed arguments, in the
// recipe's folder, with an environment built from nothing (RL-12).
func (w *Worker) runStep(ctx context.Context, st *releaseState, s Step, f fills) StepResult {
	res := w.beginStep(st, s.Name)
	rc := w.recipes.recipeFor(st.ProjectID, st.Repo)
	args := make([]string, len(s.Run))
	for i, a := range s.Run {
		args[i] = f.apply(a)
	}
	env := stepEnv(os.Getenv, rc.PassEnv)
	for k, v := range s.Env {
		env = append(env, k+"="+f.apply(v))
	}
	expect := f.apply(s.Expect)
	deadline := time.Now().Add(s.retryFor)
	var log bytes.Buffer
	for try := 1; ; try++ {
		out, err := runProgram(ctx, rc.Dir, env, s.timeout, args)
		ok := err == nil && (expect == "" || holdsWhole(out, expect))
		if try > 1 {
			fmt.Fprintf(&log, "\n--- try %d ---\n", try)
		}
		log.WriteString(out)
		if err != nil {
			fmt.Fprintf(&log, "\n%v", err)
		} else if !ok {
			fmt.Fprintf(&log, "\nthe output does not hold %q", expect)
		}
		if ok {
			res.Outcome = "pass"
			break
		}
		if ctx.Err() != nil {
			// The worker stops: the step's result is not known. The state
			// keeps it as running, and the next start reports it (RL-15).
			res.Outcome = "stopped"
			w.logf("run %d: release step %q stopped: the worker is stopping", st.RunID, s.Name)
			return res
		}
		final := false
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			for _, c := range s.StopOnExit {
				final = final || ee.ExitCode() == c
			}
		}
		if final {
			fmt.Fprintf(&log, "\nexit code %d means this step failed for good: no more tries", ee.ExitCode())
		}
		if final || !time.Now().Before(deadline) {
			res.Outcome = "fail"
			res.Rescue = f.apply(s.Rescue)
			break
		}
		w.sleepReal(ctx, 5*time.Second)
	}
	res.Log = log.String()
	return w.endStep(st, res)
}

// stepEnv is a step's environment: enough to find programs, plus the
// names the recipe passes. Never the worker's secrets.
func stepEnv(getenv func(string) string, pass []string) []string {
	var env []string
	for _, k := range append([]string{"HOME", "PATH", "LANG", "TZ", "USER"}, pass...) {
		if v := getenv(k); v != "" && !secretEnv[k] {
			env = append(env, k+"="+v)
		}
	}
	return env
}

// runProgram runs a program in its own process group and kills the group
// at the time limit or when ctx ends. It returns the combined output.
func runProgram(ctx context.Context, dir string, env []string, limit time.Duration, args []string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir, cmd.Env = dir, env
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return "", err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return out.String(), err
	case <-ctx.Done():
		syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			<-done
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return out.String(), fmt.Errorf("stopped after the time limit of %s", limit)
		}
		return out.String(), errors.New("stopped: the worker is stopping")
	}
}

// finishRelease saves the outcome and sends the report; it stays saved
// until the hub takes it, also across a restart (RL-15).
func (w *Worker) finishRelease(ctx context.Context, st *releaseState, outcome, summary, rescue string) {
	st.Outcome, st.Summary, st.Rescue, st.Running = outcome, summary, rescue, ""
	w.logf("run %d: release %s: %s", st.RunID, outcome, summary)
	steps := st.Steps
	if steps == nil {
		steps = []StepResult{}
	}
	rep := report{Outcome: outcome, Summary: summary, Steps: steps, Rescue: rescue}
	if outcome == "success" && !st.GoingBack {
		rep.Previous, rep.PreviousCommit = st.Previous, st.PreviousCommit
	}
	b, _ := json.Marshal(rep)
	p := &pending{RunID: st.RunID, ProjectID: st.ProjectID, ProjectName: st.ProjectName, Kind: "release", Report: b}
	if err := w.save(pendingFile, p); err != nil {
		w.logf("run %d: could not save the report: %v", st.RunID, err)
	}
	w.remove(releaseFile)
	// A lost lease must not drop the report: the hub keeps a late one
	// (RL-10). Send with the worker's own context, not the run's.
	if w.send(ctx, p) != nil {
		w.remove(pendingFile)
	}
}

func (w *Worker) deployed() map[int64]*deployedProject {
	m := map[int64]*deployedProject{}
	w.load(deployedFile, &m)
	return m
}

func (w *Worker) setDeployed(projectID int64, d deployedProject) {
	m := w.deployed()
	m[projectID] = &d
	if err := w.save(deployedFile, m); err != nil {
		w.logf("could not save what was deployed: %v", err)
	}
}

func firstNonEmpty(vs ...string) string {
	for _, v := range vs {
		if v != "" {
			return v
		}
	}
	return ""
}
