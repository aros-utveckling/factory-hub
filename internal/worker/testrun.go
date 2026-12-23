package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// TestClaim is a test claim's content (RQ-13): the command and the
// numbers of the tests to report.
type TestClaim struct {
	Command string  `json:"command"`
	Tests   []int64 `json:"tests"`
}

// canTest says whether the worker can run test tasks: it needs a box
// that passed the start check (WK-53).
func (w *Worker) canTest() bool {
	if w.cfg.Self == "" {
		return false
	}
	for _, ck := range w.boxChecks {
		if ck.OK {
			return true
		}
	}
	return false
}

// testLoop claims and runs test tasks beside the work loop, also while
// usage is spent (WK-25, TQ-12). It ends when ctx ends.
func (w *Worker) testLoop(ctx context.Context) {
	var backoff time.Duration
	for ctx.Err() == nil {
		if w.holdTests.Load() {
			// RL-20: the worker is about to swap; start no test run.
			w.sleepReal(ctx, time.Second)
			continue
		}
		asked := time.Now()
		c, err := w.hub.claim(ctx, w.cfg.ClaimWait, claimAsk{Kinds: []string{"test"}})
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			backoff = min(max(2*backoff, time.Second), w.cfg.MaxBackoff)
			w.logf("test claim failed: %v; trying again in %s", err, backoff)
			w.sleep(ctx, backoff)
			continue
		}
		backoff = 0
		if c == nil {
			if time.Since(asked) < time.Second {
				w.sleepReal(ctx, time.Second)
			}
			continue
		}
		w.setLeaseEnd(c.RunID, c.LeaseEnd)
		if w.holdTests.Load() {
			w.testGiveBack(c.RunID, "the worker is about to update itself", time.Minute)
			w.dropLease(c.RunID)
			continue
		}
		// No wait after a give back: the hub holds that task back until
		// its time, and hands out other projects' test tasks meanwhile.
		w.testBusy.Store(true)
		w.handleTest(ctx, c)
		w.testBusy.Store(false)
		w.dropLease(c.RunID)
	}
}

// handleTest runs one test task: the test command on the newest commit
// of the base branch, in a fresh box without Claude (WK-53). If the repo
// can't be fetched or the box can't start, the task is given back
// (WK-54), with the time the hub may hand it out again.
func (w *Worker) handleTest(ctx context.Context, c *Claim) {
	w.logf("claimed run %d: test task %d in project %q", c.RunID, c.TaskID, c.Project.Name)
	if c.Kind != "test" || c.Test == nil {
		w.testGiveBack(c.RunID, "this worker cannot do "+c.Kind+" tasks in its test slot", time.Hour)
		return
	}
	runCtx, lose := context.WithCancelCause(ctx)
	defer lose(nil)
	stopLease := w.keepLease(runCtx, lose, c.RunID, c.LeaseEnd)
	defer stopLease()

	pb, why := w.workingBox(c)
	if pb == nil {
		w.testGiveBack(c.RunID, why+", so it can't run the tests", time.Hour)
		return
	}
	repo, err := w.updateCloneAt(runCtx, c, filepath.Join(w.cfg.Dir, "repos", strconv.FormatInt(c.Project.ID, 10)+"-test"))
	if err != nil {
		if w.ended(runCtx, c.RunID) {
			return
		}
		w.logf("run %d: repo update for project %q failed: %s", c.RunID, c.Project.Name, cleanErr(err))
		w.testGiveBack(c.RunID, "could not update the project's repo: "+cleanErr(err), 15*time.Minute)
		return
	}
	commit, err := w.gitOut(runCtx, repo, "rev-parse", "--verify", "refs/remotes/origin/"+c.readBranch()+"^{commit}")
	if err != nil {
		if w.ended(runCtx, c.RunID) {
			return
		}
		w.testGiveBack(c.RunID, "could not find the base branch: "+cleanErr(err), 15*time.Minute)
		return
	}
	run := &suiteRun{w: w, pb: pb, repo: repo, runID: c.RunID, dir: filepath.Join(w.cfg.Dir, "b", strconv.FormatInt(c.RunID, 10)+"-test")}
	defer run.cleanup()
	limit := w.boxes.Limits.testRunLimit
	w.logf("run %d: testing %s: %s", c.RunID, short(commit), c.Test.Command)
	files, end, err := run.run(runCtx, commit, c.Test.Command, limit)
	if err != nil {
		if w.ended(runCtx, c.RunID) {
			return
		}
		w.logf("run %d: %v", c.RunID, err)
		w.testGiveBack(c.RunID, "the test box could not run: "+cleanErr(err), 15*time.Minute)
		return
	}
	results := testResults(c.Test.Tests, files, end)
	counts := map[string]int{}
	for _, r := range results {
		counts[r.Result]++
	}
	summary := fmt.Sprintf("Ran %q on %s: %d pass, %d fail, %d blocked.", c.Test.Command, short(commit), counts[resultPass], counts[resultFail], counts[resultBlocked])
	if n := end.note(); n != "" {
		summary += " " + n
	}
	w.logf("run %d: %s", c.RunID, summary)
	body, _ := json.Marshal(testReport{Outcome: "success", Summary: summary, Commit: commit, Results: results})
	w.sendTestReport(runCtx, c.RunID, body)
}

// testGiveBack gives a test task back, to be tried again after wait.
func (w *Worker) testGiveBack(runID int64, reason string, wait time.Duration) {
	w.giveBack(runID, reason, w.clk.Now().Add(wait))
}

type testReport struct {
	Outcome string       `json:"outcome"`
	Summary string       `json:"summary"`
	Commit  string       `json:"commit"`
	Results []TestResult `json:"results"`
}

// sendTestReport sends the report, trying again while the hub can't be
// reached. A test report is not saved to disk: after a restart the task
// is run again.
func (w *Worker) sendTestReport(ctx context.Context, runID int64, body json.RawMessage) {
	var backoff time.Duration
	for {
		err := w.hub.report(ctx, runID, body)
		if err == nil {
			w.logf("run %d: test report accepted", runID)
			return
		}
		var r *refusal
		if errors.As(err, &r) {
			w.logf("run %d: the hub refused the test report: %v", runID, r)
			if r.Status == 400 {
				w.testGiveBack(runID, "the hub refused the test report: "+r.Error(), time.Hour)
			}
			return
		}
		if ctx.Err() != nil {
			w.ended(ctx, runID)
			return
		}
		backoff = min(max(2*backoff, time.Second), w.cfg.MaxBackoff)
		w.logf("run %d: sending the test report failed: %v; trying again in %s", runID, err, backoff)
		w.sleep(ctx, backoff)
	}
}

// suiteRun runs a project's whole test command in a fresh box and takes
// its result files (WK-52, WK-53). Fix runs use it too (WK-57).
type suiteRun struct {
	w     *Worker
	pb    *ProjectBox
	repo  string
	runID int64
	dir   string
	n     int
	// noNet starts no proxy and mounts no socket: the box has no network
	// at all (drawings, draw.go).
	noNet bool
}

func (s *suiteRun) logf(format string, args ...any) {
	s.w.logf("run %d: "+format, append([]any{s.runID}, args...)...)
}

func (s *suiteRun) refs() string { return "refs/fh/s" + strconv.FormatInt(s.runID, 10) }

// run runs command on commit for at most limit. An error means the box
// could not run, not that tests failed.
func (s *suiteRun) run(ctx context.Context, commit, command string, limit time.Duration) ([]resultFile, testRunEnd, error) {
	w := s.w
	s.n++
	n := strconv.Itoa(s.n)
	end := testRunEnd{Limit: limit.String()}
	for _, d := range []struct {
		name string
		mode os.FileMode
	}{{"", 0o700}, {"in", 0o755}, {"sock", 0o755}} {
		if d.name == "sock" && s.noNet {
			continue
		}
		p := filepath.Join(s.dir, d.name)
		if err := os.MkdirAll(p, d.mode); err != nil {
			return nil, end, err
		}
		os.Chmod(p, d.mode)
	}
	ref := s.refs() + "/start"
	if err := w.safeGit(ctx, s.repo, "update-ref", ref, commit); err != nil {
		return nil, end, err
	}
	bundle := filepath.Join(s.dir, "in", "suite-"+n+".bundle")
	os.Remove(bundle)
	if err := w.safeGit(ctx, s.repo, "bundle", "create", "-q", bundle, ref); err != nil {
		return nil, end, err
	}
	os.Chmod(bundle, 0o644)
	sockDir := ""
	if !s.noNet {
		sock := filepath.Join(s.dir, "sock", "p.sock")
		os.Remove(sock)
		proxy, err := startProxy(sock, s.pb.AllowHosts, w.cfg.HubURL, s.logf)
		if err != nil {
			return nil, end, fmt.Errorf("the test box's network limit could not be set up: %w", err)
		}
		defer proxy.Close()
		sockDir = "sock"
	}
	name := fmt.Sprintf("fw-%s-r%d-s%s", w.boxLabel()[len("factory-worker="):], s.runID, n)
	b, err := w.startBox(name, w.boxArgs(name, boxTestRun, s.pb, s.dir, sockDir, limit), boxStart{Bundle: boxIn + "/suite-" + n + ".bundle", Commit: commit, Command: command, Timeout: limit.String()})
	if err != nil {
		return nil, end, err
	}
	defer b.close()
	tctx, cancel := context.WithTimeout(ctx, limit+3*time.Minute)
	defer cancel()
	var files []resultFile
	total := 0
	for {
		e, err := b.next(tctx, nil)
		if err != nil {
			if ctx.Err() != nil {
				// The worker is stopping: the box does not read its input
				// while the command runs, so it is removed (WK-3).
				b.kill()
				return nil, end, err
			}
			if tctx.Err() != nil {
				b.kill()
				end.TimedOut = true
				end.Problems = append(end.Problems, "The test box did not end in time and was removed.")
				return files, end, nil
			}
			return nil, end, fmt.Errorf("the test box: %w", err)
		}
		switch e.Event {
		case "result_file":
			// box-init keeps to the limits, but it runs in the box: check
			// them again (WK-52).
			switch {
			case len(files) >= maxResultFiles:
				end.Problems = append(end.Problems, e.Name+" was refused: too many result files")
			case len(e.Data) > maxResultFileBytes || total+len(e.Data) > maxResultBytes:
				end.Problems = append(end.Problems, e.Name+" was refused: over the size limit")
			default:
				total += len(e.Data)
				files = append(files, resultFile{Name: clip(e.Name, 200), Data: []byte(e.Data)})
			}
		case "result_skipped":
			end.Problems = append(end.Problems, clip(e.Name, 200)+" was refused: "+clip(e.Error, 200))
		case "test_done":
			end.TimedOut, end.OOM, end.DiskFull, end.Exit, end.Output = e.TimedOut, e.OOM, e.DiskFull, e.Exit, e.Output
			s.logf("test command ended: exit %d, %d result files%s", e.Exit, len(files), map[bool]string{true: ", time ran out"}[e.TimedOut])
			return files, end, nil
		}
	}
}

func (s *suiteRun) cleanup() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if out, err := s.w.gitOut(ctx, s.repo, "for-each-ref", "--format=%(refname)", s.refs()+"/"); err == nil {
		for _, ref := range strings.Fields(out) {
			s.w.safeGit(ctx, s.repo, "update-ref", "-d", ref)
		}
	}
	os.RemoveAll(s.dir)
}
