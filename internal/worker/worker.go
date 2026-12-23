package worker

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/clock"
)

// errLeaseLost ends a run's work when the hub refuses a renewal (WK-8).
var errLeaseLost = errors.New("lease lost")

// maxCorrections is how often Claude may correct a refused answer (WK-10).
const maxCorrections = 3

// signalWait is how long the worker waits for its own stop signal after
// Claude was killed by one it did not send.
const signalWait = 3 * time.Second

// Worker is one factory-worker.
type Worker struct {
	cfg Config
	clk clock.Clock
	hub *hub
	log *log.Logger

	gitFails    int
	claudeFails int
	// retryWait is when the worker may claim again after a git or a
	// passing Claude failure. It is not kept across a restart.
	retryWait time.Time
	pauseSeen time.Time
	// holdUntil is until when the worker claims only write tasks, as
	// last logged; zero while it claims every kind.
	holdUntil time.Time
	// mergeHold is until when the worker claims no merge tasks: it gave one
	// back because it needed Claude, which could not run (WK-50).
	mergeHold time.Time
	// mergeHoldLimit says the weekly pace or a cap caused mergeHold, so a
	// limit change may lift it (R12).
	mergeHoldLimit bool
	// limits are the hub's limits (R9, R10); only the main loop uses them.
	limits Limits

	// ctx ends when the worker is told to stop.
	ctx     context.Context
	leaseMu sync.Mutex
	leases  map[int64]time.Time

	// boxes are the box settings; boxChecks what the start check found
	// per project, and boxCaps the capabilities every box has (WK-37).
	boxes     *BoxSettings
	boxChecks map[int64]*boxCheck
	boxCaps   []string

	// recipes are the release recipes (RL-11). swapRequested ends Run so
	// factory-swap can swap workers; holdTests and testBusy keep test runs
	// from going on meanwhile (RL-20).
	recipes       *Recipes
	swapRequested bool
	holdTests     atomic.Bool
	testBusy      atomic.Bool
}

// New returns a worker that logs to logger.
func New(cfg Config, clk clock.Clock, logger *log.Logger) *Worker {
	return &Worker{cfg: cfg, clk: clk, hub: newHub(cfg.HubURL, cfg.Token), log: logger, limits: DefaultLimits, ctx: context.Background(), boxes: cfg.Boxes, recipes: cfg.Recipes}
}

// Run runs a worker that logs to stderr until ctx ends.
func Run(ctx context.Context, cfg Config, clk clock.Clock) error {
	return New(cfg, clk, log.New(os.Stderr, "", log.LstdFlags)).Run(ctx)
}

func (w *Worker) logf(format string, args ...any) { w.log.Printf(format, args...) }

// Run checks the Claude login, then claims and works until ctx ends
// (WK-3, WK-6).
func (w *Worker) Run(ctx context.Context) error {
	w.ctx = ctx
	for _, d := range []string{"state", "repos"} {
		if err := os.MkdirAll(filepath.Join(w.cfg.Dir, d), 0o700); err != nil {
			return fmt.Errorf("%s: %w", EnvDir, err)
		}
	}
	w.sweepImages()
	login, err := CheckAuth(ctx, w.cfg)
	if err != nil {
		return err
	}
	w.logf("claude is logged in with %s, using the login in %s", login.Method, EnvClaudeConfigDir)
	switch login.Account {
	case "matches":
		w.logf("claude account matches %s (%s)", EnvAccount, login.Masked)
	case "unchecked":
		w.logf("claude reports no account email, so the account could not be checked against %s", EnvAccount)
	}
	w.checkBoxes(ctx)
	// RL-15, RL-23: a release kept across a restart or a swap goes first.
	if err := w.resumeRelease(ctx); err != nil {
		return err
	}
	var tests sync.WaitGroup
	testCtx, stopTests := context.WithCancel(ctx)
	defer stopTests()
	if w.canTest() {
		w.checkMemory("/proc/meminfo")
		tests.Add(1)
		go func() { defer tests.Done(); w.testLoop(testCtx) }()
	} else if w.boxes != nil {
		w.logf("no working box, so no test tasks")
	}

	var backoff time.Duration
	for ctx.Err() == nil && !w.swapRequested {
		w.resumePending(ctx)
		if ctx.Err() != nil {
			break
		}
		pz, paused := w.paused()
		if err := w.fetchLimits(ctx); err != nil && ctx.Err() == nil && !(paused && pz.Shown) {
			w.claimFailed(ctx, err, &backoff)
			continue
		} else if err == nil {
			if paused {
				pz, paused = w.recheckPause(pz)
			}
			w.recheckMergeHold()
		}
		if paused && pz.Shown {
			w.mergeInPause(ctx, pz)
			continue
		}
		if w.clk.Now().Before(w.retryWait) {
			w.sleepUntil(ctx, w.retryWait)
			continue
		}
		asked := time.Now()
		c, err := w.hub.claim(ctx, w.cfg.ClaimWait, w.claimAsk())
		if ctx.Err() != nil {
			break
		}
		if err != nil {
			w.claimFailed(ctx, err, &backoff)
			continue
		}
		backoff = 0
		w.takeLimits(c)
		if c != nil {
			w.setLeaseEnd(c.RunID, c.LeaseEnd)
		}
		if c == nil {
			// A hub that is shutting down answers at once; don't spin.
			if time.Since(asked) < time.Second {
				w.sleepReal(ctx, time.Second)
			}
			continue
		}
		if paused && c.Kind != "merge" && c.Kind != "release" {
			// A pause that began after a finished task: give back the next
			// task once, so the session shows why and until when.
			if pz, still := w.paused(); still {
				w.logf("claimed run %d during a pause", c.RunID)
				w.giveBack(c.RunID, pz.Reason, pz.Until)
				w.dropLease(c.RunID)
				pz.Shown = true
				w.save(pauseFile, pz)
				continue
			}
		}
		w.handle(ctx, c)
		w.dropLease(c.RunID)
	}
	stopTests()
	tests.Wait()
	if w.swapRequested {
		w.logf("stopped so factory-swap can swap workers")
		return ErrSwap
	}
	w.logf("stopped")
	return nil
}

// claimFailed logs a failed call to the hub and waits: a minute after a
// 401, else a growing time.
func (w *Worker) claimFailed(ctx context.Context, err error, backoff *time.Duration) {
	var r *refusal
	if errors.As(err, &r) && r.Status == 401 {
		w.logf("the hub refused this worker's token (401 %s): check %s on this machine; trying again in 1 minute", r.Code, EnvToken)
		w.sleep(ctx, time.Minute)
		return
	}
	*backoff = min(max(2**backoff, time.Second), w.cfg.MaxBackoff)
	w.logf("claim failed: %v; trying again in %s", err, *backoff)
	w.sleep(ctx, *backoff)
}

// mergePoll is how often a paused worker asks for a merge task and for the
// hub's limits; half a minute keeps a limit change within a minute (R12).
const mergePoll = 30 * time.Second

// mergeInPause asks once for a merge task, since one that needs no Claude
// is done also in a pause (WK-50), then waits a while or until the pause
// ends.
func (w *Worker) mergeInPause(ctx context.Context, pz pause) {
	if w.mayMerge() || w.recipes != nil {
		ask := claimAsk{Kinds: []string{"merge"}, Reason: pz.Reason, Until: pz.Until, Usage: w.usageReport()}
		if !w.mayMerge() {
			ask.Kinds = nil
		}
		if ids := w.recipes.projectIDs(); len(ids) > 0 {
			ask.Kinds, ask.Recipes = append([]string{"release"}, ask.Kinds...), ids
		}
		c, err := w.hub.claim(ctx, 0, ask)
		if err == nil && c != nil {
			w.takeLimits(c)
			w.setLeaseEnd(c.RunID, c.LeaseEnd)
			w.handle(ctx, c)
			w.dropLease(c.RunID)
			return
		}
	}
	until := w.clk.Now().Add(mergePoll)
	if pz.Until.Before(until) {
		until = pz.Until
	}
	w.sleepUntil(ctx, until)
}

// handle works on one claimed task, from the usage check to the report.
func (w *Worker) handle(ctx context.Context, c *Claim) {
	w.logf("claimed run %d: %s task %d in project %q (%d earlier runs)", c.RunID, c.Kind, c.TaskID, c.Project.Name, len(c.EarlierRuns))
	if !c.complete() {
		w.giveBack(c.RunID, "this worker cannot do "+c.Kind+" tasks", w.clk.Now().Add(time.Hour))
		return
	}
	if c.Kind == "release" {
		// RL-5: no Claude, so no usage gate.
		runCtx, lose := context.WithCancelCause(ctx)
		defer lose(nil)
		stopLease := w.keepLease(runCtx, lose, c.RunID, c.LeaseEnd)
		defer stopLease()
		w.handleRelease(ctx, runCtx, c)
		return
	}
	if c.Kind == "merge" {
		// A merge decides itself whether it needs Claude (WK-50).
		runCtx, lose := context.WithCancelCause(ctx)
		defer lose(nil)
		stopLease := w.keepLease(runCtx, lose, c.RunID, c.LeaseEnd)
		defer stopLease()
		w.handleMerge(runCtx, c)
		return
	}
	var us usageState
	if _, err := w.load(usageFile, &us); err != nil {
		w.logf("usage file unreadable, treating usage as unknown: %v", err)
	}
	if until, why, why2 := gate(c.Kind, us.Usage, w.limits, w.clk.Now()); !until.IsZero() {
		// A pace refusal saves no pause: it would stop write tasks too (WK-19).
		if why2 != causePace {
			w.setPause(until, why, true, why2)
		}
		w.giveBack(c.RunID, why, until)
		return
	}

	runCtx, lose := context.WithCancelCause(ctx)
	defer lose(nil)
	stopLease := w.keepLease(runCtx, lose, c.RunID, c.LeaseEnd)
	defer stopLease()

	if c.Kind == "build" || c.Kind == "fix" {
		w.handleBuild(runCtx, c)
		return
	}
	if c.Kind == "review" {
		w.handleReview(runCtx, c)
		return
	}
	dir, err := w.updateClone(runCtx, c)
	if err != nil {
		if w.ended(runCtx, c.RunID) {
			return
		}
		w.gitFails++
		w.retryWait = w.clk.Now().Add(retryAfter(w.gitFails))
		w.logf("repo update for project %q failed: %s", c.Project.Name, cleanErr(err))
		w.giveBack(c.RunID, "could not update the project's repo: "+cleanErr(err), w.retryWait)
		return
	}
	w.gitFails = 0

	p := &pending{RunID: c.RunID, ProjectID: c.Project.ID, ProjectName: c.Project.Name, Kind: c.Kind, Session: newUUID(), RepoURL: c.Project.RepoURL}
	if c.Kind == "write" || c.hasFeedbackImages() || c.hasPictures() {
		w.sweepImages()
		if c.Kind == "write" && c.hasImages() {
			defer w.dropRunImages(c.Project.ID, c.RunID)
			p.Images = append(p.Images, w.fetchClaimImages(runCtx, c, dir)...)
		}
		if c.hasFeedbackImages() {
			defer w.dropRunImages(c.Project.ID, c.RunID)
			p.Images = append(p.Images, w.fetchFeedbackImages(runCtx, c, dir)...)
		}
		if c.hasPictures() {
			defer w.dropRunImages(c.Project.ID, c.RunID)
			p.Images = append(p.Images, w.fetchPictures(runCtx, c, dir)...)
		}
		if len(p.Images) > 0 && runCtx.Err() != nil {
			w.ended(runCtx, c.RunID)
			return
		}
	}
	w.logf("run %d: starting Claude in %s", c.RunID, dir)
	prompt := specOf(c.Kind).prompt(c)
	if c.Kind == "plan" || c.Kind == "split" || c.Kind == "check" {
		// RL-33: planning knows both lists, so it plans around them.
		if rules := protectRules(w.boxes.boxFor(c.Project.ID, c.Project.RepoURL), c.Kind); rules != "" {
			prompt += "\n# Protected files\n\nThe human keeps two lists of protected paths for this project.\n" + rules
		}
	}
	if c.Kind == "plan" {
		prompt += planImageAdvice
		if w.drawBox(p) != nil {
			prompt += planDrawAdvice
		}
	}
	if c.Kind == "write" {
		prompt += imageReplyAdvice
		if w.drawBox(p) != nil {
			prompt += drawAdvice
		}
	}
	res, err := w.runClaude(runCtx, dir, w.claudeArgs(p.Session, false, p.ProjectName, w.argKind(p)), prompt)
	w.finish(runCtx, p, dir, res, err)
}

// ended handles a run whose context ended: the worker is stopping, or the
// hub took the run away. It reports whether that was so.
func (w *Worker) ended(ctx context.Context, runID int64) bool {
	if ctx.Err() == nil {
		return false
	}
	if errors.Is(context.Cause(ctx), errLeaseLost) {
		w.logf("run %d: dropped; the hub no longer lets this worker hold it", runID)
		return true
	}
	w.giveBack(runID, "the worker is stopping", time.Time{})
	return true
}

// finish turns Claude's result into a report, lets Claude correct it when
// it is refused, and sends it (WK-9, WK-10, WK-11).
func (w *Worker) finish(ctx context.Context, p *pending, dir string, res claudeResult, err error) {
	for {
		if w.stopped(ctx, p, res, err) {
			return
		}
		rep, problems := buildReport(p.Kind, res, w.cfg.RunLimit)
		if len(problems) == 0 {
			var over bool
			if rep, problems, over = w.attachImages(ctx, p, dir, res, rep); over {
				return
			}
		}
		if len(problems) == 0 {
			p.Report = rep
			if err := w.save(pendingFile, p); err != nil {
				w.logf("run %d: could not save the report: %v", p.RunID, err)
			}
			if problems = w.send(ctx, p); problems == nil {
				return
			}
		}
		if p.Corrections >= maxCorrections {
			w.logf("run %d: the answer was still refused after %d corrections", p.RunID, maxCorrections)
			p.Report = failureReport(fmt.Sprintf("The answer was still refused after %d corrections: %s", maxCorrections, strings.Join(problems, "; ")))
			w.save(pendingFile, p)
			if w.send(ctx, p) != nil {
				w.logf("run %d: the failure report was refused too; dropping it", p.RunID)
				w.remove(pendingFile)
			}
			return
		}
		p.Corrections++
		note := w.refreshImages(ctx, p)
		if p.Report != nil {
			w.save(pendingFile, p)
		}
		w.logf("run %d: asking Claude for correction %d of %d: %s", p.RunID, p.Corrections, maxCorrections, strings.Join(problems, "; "))
		res, err = w.runClaude(ctx, dir, w.claudeArgs(p.Session, true, p.ProjectName, w.argKind(p)), correctionPrompt(problems)+note)
	}
}

// stopped handles every way a Claude run can end without an answer to
// send: stopping, a lost lease, a usage limit. It also keeps the usage.
func (w *Worker) stopped(ctx context.Context, p *pending, res claudeResult, err error) bool {
	if err != nil {
		w.logf("run %d: %v", p.RunID, err)
		if w.ended(ctx, p.RunID) {
			return true
		}
		p.Report = failureReport("Claude could not start: " + cleanErr(err))
		w.save(pendingFile, p)
		w.send(ctx, p)
		return true
	}
	if res.Stopped == "" && res.Signal != "" && ctx.Err() == nil {
		// Someone else killed Claude. When systemd stops the service it
		// signals every process at once, and Claude may die before the
		// worker has seen its own signal: wait a moment for it.
		w.sleepReal(ctx, signalWait)
	}
	if res.Stopped == "" && ctx.Err() != nil {
		// Claude ended while the worker stops: give back, don't report.
		res.Stopped = "stopped"
		if errors.Is(context.Cause(ctx), errLeaseLost) {
			res.Stopped = "lease lost"
		}
	}
	w.logf("run %d: Claude ended: %s", p.RunID, describe(res))
	trouble := ""
	if res.Stopped == "" && !res.Limited() {
		trouble = res.trouble()
	}
	if res.Stopped != "stopped" && res.Stopped != "lease lost" && res.Stopped != "unsafe" && (trouble == "" || res.Usage != nil) {
		w.noteUsage(res.Usage)
	}
	now := w.clk.Now()
	if trouble == "" {
		w.claudeFails = 0
	}
	switch {
	case res.Stopped == "lease lost" || res.Stopped == "stopped":
		w.remove(pendingFile)
		w.ended(ctx, p.RunID)
		return true
	case res.Stopped == "unsafe":
		// The worker machine's Claude setup is at fault, not the task.
		until := now.Add(unsafePause)
		reason := "The worker stopped Claude before it did anything: " + res.Unsafe +
			". This is not the task's fault. Fix Claude's setup on the worker machine; the worker tries again in an hour."
		w.remove(pendingFile)
		w.setPause(until, reason, true, causeNone)
		w.giveBack(p.RunID, reason, until)
		return true
	case res.Stopped == "extra usage" || res.Limited():
		until := limitReset(res.Usage, now)
		if until.IsZero() {
			until = now.Add(unknownUsagePause)
		}
		reason := "Claude usage limit reached"
		if res.Stopped == "extra usage" {
			reason = "Claude began to use paid extra usage, so the worker stopped it"
		}
		w.remove(pendingFile)
		w.setPause(until, reason, true, causeClaude)
		w.giveBack(p.RunID, reason, until)
		return true
	case res.Stopped == "" && res.Signal != "":
		// Not the task's fault, so no failed attempt; wait longer each
		// time in a row, in case it keeps happening.
		w.claudeFails++
		until := now.Add(retryAfter(w.claudeFails))
		w.retryWait = until
		w.remove(pendingFile)
		w.giveBack(p.RunID, "Claude was killed by "+res.Signal+" from outside the worker; the worker will try again", until)
		return true
	case trouble != "":
		w.claudeFails++
		until := now.Add(retryAfter(w.claudeFails))
		w.retryWait = until
		reason := "Claude had a temporary error (" + clip(res.Text, 120) + "); the worker will try again"
		if trouble == "login" {
			reason = "Claude's login on the worker machine has expired or is invalid. The human must log in again there: run claude auth login, or set a new " + EnvOAuthToken + "."
		}
		w.remove(pendingFile)
		w.giveBack(p.RunID, reason, until)
		return true
	}
	return false
}

// noteUsage keeps the usage a run reported, and pauses when it could not
// be read (WK-20) or when extra usage is turned on (WK-22).
func (w *Worker) noteUsage(u *Usage) {
	now := w.clk.Now()
	if u == nil || !u.Complete {
		if u != nil {
			w.logf("usage: a window is missing (5-hour reset %s, weekly reset %s); usage counts as unknown", stamp(u.FiveReset), stamp(u.WeekReset))
		}
		w.remove(usageFile)
		w.setPause(now.Add(unknownUsagePause), "Claude's usage could not be read; one task will check again after this pause", false, causeNone)
		if u == nil {
			return
		}
	} else {
		if err := w.save(usageFile, usageState{Usage: u}); err != nil {
			w.logf("could not save usage: %v", err)
		}
		w.logf("usage: 5-hour %s (resets %s), weekly %s (resets %s), status %s, extra usage %s",
			pct(u.FiveHour), stamp(u.FiveReset), pct(u.Week), stamp(u.WeekReset), u.Status, u.OverageStatus)
	}
	if u.OverageStatus == "allowed" {
		w.setPause(now.Add(unknownUsagePause), "paid extra usage is turned on for this Claude account; turn it off on claude.ai. One task will check again after this pause", false, causeNone)
	}
}

// send sends a saved report until the hub accepts or refuses it. It
// returns the problems when the hub refuses the content (WK-9).
func (w *Worker) send(ctx context.Context, p *pending) []string {
	var backoff time.Duration
	for {
		err := w.hub.report(ctx, p.RunID, p.Report)
		if err == nil {
			w.logf("run %d: report accepted", p.RunID)
			w.remove(pendingFile)
			return nil
		}
		var r *refusal
		if errors.As(err, &r) {
			if r.Status == 400 {
				w.logf("run %d: the hub refused the report: %v", p.RunID, r)
				p.refusedComments = r.Comments
				if len(r.Problems) == 0 {
					return []string{r.Reason}
				}
				return r.Problems
			}
			w.logf("run %d: the hub refused the report (%d %s); dropping it", p.RunID, r.Status, r.Code)
			w.remove(pendingFile)
			return nil
		}
		if ctx.Err() != nil {
			w.stopWithReport(ctx, p)
			return nil
		}
		backoff = min(max(2*backoff, time.Second), w.cfg.MaxBackoff)
		w.logf("run %d: sending the report failed: %v; trying again in %s", p.RunID, err, backoff)
		w.sleep(ctx, backoff)
	}
}

// stopWithReport is for a worker that stops while a report waits: send it
// if that is quick, else give back. If neither works, the report stays on
// disk for the next start (WK-3, WK-9).
func (w *Worker) stopWithReport(ctx context.Context, p *pending) {
	if errors.Is(context.Cause(ctx), errLeaseLost) {
		w.logf("run %d: dropped the report; the hub no longer lets this worker hold the run", p.RunID)
		w.remove(pendingFile)
		return
	}
	quick, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := w.hub.report(quick, p.RunID, p.Report)
	var r *refusal
	if err == nil || errors.As(err, &r) {
		w.logf("run %d: report sent while stopping (error: %v)", p.RunID, err)
		w.remove(pendingFile)
		return
	}
	if w.giveBack(p.RunID, "the worker is stopping", time.Time{}) {
		w.remove(pendingFile)
		return
	}
	w.logf("run %d: the hub can't be reached; the report stays saved for the next start", p.RunID)
}

// resumePending sends a report saved before a restart (WK-9).
func (w *Worker) resumePending(ctx context.Context) {
	var p pending
	ok, err := w.load(pendingFile, &p)
	if !ok {
		return
	}
	if err != nil || p.RunID == 0 || len(p.Report) == 0 {
		w.logf("the saved report is unreadable; removing it: %v", err)
		w.remove(pendingFile)
		return
	}
	w.logf("run %d: sending the report saved before the restart", p.RunID)
	defer w.dropRunImages(p.ProjectID, p.RunID)
	runCtx, lose := context.WithCancelCause(ctx)
	defer lose(nil)
	stopLease := w.keepLease(runCtx, lose, p.RunID, time.Time{})
	defer stopLease()
	problems := w.send(runCtx, &p)
	if problems == nil {
		return
	}
	if p.Kind == "release" {
		w.logf("run %d: the hub refused the release report: %s", p.RunID, strings.Join(problems, "; "))
		w.remove(pendingFile)
		return
	}
	if p.Kind == "build" || p.Kind == "fix" {
		// The box with Claude's session is gone; the work is on the rescue
		// branch, so the next run continues from it.
		w.remove(pendingFile)
		w.giveBack(p.RunID, "the worker restarted before its report was taken; the next run continues from the rescue branch", time.Time{})
		return
	}
	if p.Kind == "review" {
		// The review's box is gone and nothing of it is kept: a new run
		// reviews again.
		w.remove(pendingFile)
		w.giveBack(p.RunID, "the worker restarted before its review report was taken; the review starts again", time.Time{})
		return
	}
	dir := filepath.Join(w.cfg.Dir, "repos", strconv.FormatInt(p.ProjectID, 10))
	if p.Corrections >= maxCorrections {
		p.Report = failureReport(fmt.Sprintf("The answer was still refused after %d corrections: %s", maxCorrections, strings.Join(problems, "; ")))
		w.save(pendingFile, &p)
		if w.send(runCtx, &p) != nil {
			w.remove(pendingFile)
		}
		return
	}
	p.Corrections++
	note := w.refreshImages(runCtx, &p)
	w.save(pendingFile, &p)
	res, err := w.runClaude(runCtx, dir, w.claudeArgs(p.Session, true, p.ProjectName, w.argKind(&p)), correctionPrompt(problems)+note)
	w.finish(runCtx, &p, dir, res, err)
}

// keepLease renews the run's lease four times per lease length until
// stopped (WK-7). A refused renewal ends ctx with errLeaseLost (WK-8). A
// zero leaseEnd renews at once.
func (w *Worker) keepLease(ctx context.Context, lose context.CancelCauseFunc, runID int64, leaseEnd time.Time) func() {
	done, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		every := time.Duration(0)
		if !leaseEnd.IsZero() {
			every = leaseEnd.Sub(w.clk.Now()) / 4
		}
		next := w.clk.Now().Add(every)
		for {
			if w.clk.Now().Before(next) {
				select {
				case <-done:
					return
				case <-ctx.Done():
					return
				case <-time.After(w.cfg.Tick):
				}
				continue
			}
			end, err := w.hub.renew(ctx, runID)
			var r *refusal
			switch {
			case errors.As(err, &r):
				w.logf("run %d: renewal refused (%d %s); stopping its work", runID, r.Status, r.Code)
				lose(errLeaseLost)
				return
			case err != nil:
				if ctx.Err() != nil {
					return
				}
				w.logf("run %d: renewal failed: %v; trying again", runID, err)
				next = w.clk.Now().Add(max(every/4, w.cfg.Tick))
			default:
				w.setLeaseEnd(runID, end)
				every = end.Sub(w.clk.Now()) / 4
				next = w.clk.Now().Add(every)
			}
		}
	}()
	return func() { close(done); <-stopped }
}

// giveBack returns the run's task to the queue (TQ-61). When the hub
// can't be reached it tries again until the hub accepts or refuses, or the
// lease has ended. While the worker stops it tries for StopGrace at most
// (WK-3). It reports whether the hub accepted.
func (w *Worker) giveBack(runID int64, reason string, at time.Time) bool {
	leaseEnd := w.leaseEnd(runID)
	stopBy := time.Time{}
	var backoff time.Duration
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		err := w.hub.giveBack(ctx, runID, reason, at)
		cancel()
		var r *refusal
		switch {
		case err == nil:
			if at.IsZero() {
				w.logf("run %d: gave back: %s", runID, reason)
			} else {
				w.logf("run %d: gave back: %s; can work again at %s", runID, reason, stamp(at))
			}
			return true
		case errors.As(err, &r):
			w.logf("run %d: give back refused: %v", runID, r)
			return false
		case !w.clk.Now().Before(leaseEnd):
			w.logf("run %d: give back failed: %v; the lease has ended, so the hub will hand the task out again", runID, err)
			return false
		}
		if w.ctx.Err() != nil {
			if stopBy.IsZero() {
				stopBy = time.Now().Add(w.cfg.StopGrace)
			}
			if time.Now().After(stopBy) {
				w.logf("run %d: give back failed: %v; stopping without it", runID, err)
				return false
			}
		}
		backoff = min(max(2*backoff, time.Second), w.cfg.MaxBackoff)
		w.logf("run %d: give back failed: %v; trying again in %s", runID, err, backoff)
		if w.ctx.Err() != nil {
			w.sleepReal(context.Background(), min(backoff, time.Until(stopBy)))
		} else {
			w.sleep(w.ctx, backoff)
		}
	}
}

// setLeaseEnd and leaseEnd keep each held run's lease end, as the claim
// and the renewals gave it.
func (w *Worker) setLeaseEnd(runID int64, end time.Time) {
	w.leaseMu.Lock()
	defer w.leaseMu.Unlock()
	if w.leases == nil {
		w.leases = map[int64]time.Time{}
	}
	w.leases[runID] = end
}

// leaseEnd is the run's lease end; unknown, it is one default lease
// length (15 minutes) from now.
func (w *Worker) leaseEnd(runID int64) time.Time {
	w.leaseMu.Lock()
	defer w.leaseMu.Unlock()
	if end, ok := w.leases[runID]; ok {
		return end
	}
	return w.clk.Now().Add(15 * time.Minute)
}

func (w *Worker) dropLease(runID int64) {
	w.leaseMu.Lock()
	defer w.leaseMu.Unlock()
	delete(w.leases, runID)
}

// setPause stops AI tasks until the given time, also across restarts
// (WK-20, WK-21). shown says a give back already told the human; why is the
// cap that caused it, if any. A later pause already set is kept, except
// that a cap pause never replaces a running pause of another cause, and a
// pause of another cause replaces a cap pause.
func (w *Worker) setPause(until time.Time, reason string, shown bool, why cause) {
	next := pause{Until: until, Reason: reason, Shown: shown, Cause: why}
	var cur pause
	if ok, _ := w.load(pauseFile, &cur); ok {
		switch {
		case !cur.Until.After(w.clk.Now()):
		case cur.capPause() == next.capPause():
			if cur.Until.After(until) {
				return
			}
		case next.capPause():
			return
		}
	}
	if err := w.save(pauseFile, next); err != nil {
		w.logf("could not save the pause: %v", err)
	}
}

// recheckPause looks again at a pause that a cap caused, after the hub's
// limits were fetched (R12): it ends if the saved usage no longer reaches a
// limit, and otherwise takes the new end, reason and cause. A pause with
// another cause, or without readable usage, is left as it is.
func (w *Worker) recheckPause(pz pause) (pause, bool) {
	if !pz.capPause() {
		return pz, true
	}
	var us usageState
	if ok, err := w.load(usageFile, &us); !ok || err != nil || us.Usage == nil {
		return pz, true
	}
	until, why, why2 := gate("write", us.Usage, w.limits, w.clk.Now())
	if until.IsZero() {
		w.remove(pauseFile)
		w.logf("pause ended because the hub's limits changed; claiming again")
		return pause{}, false
	}
	if !until.Equal(pz.Until) || why != pz.Reason || why2 != pz.Cause {
		pz.Until, pz.Reason, pz.Cause = until, why, why2
		if err := w.save(pauseFile, pz); err != nil {
			w.logf("could not save the pause: %v", err)
		}
		w.paused() // logs the new end and reason
	}
	return pz, true
}

// paused returns a pause still running, and logs it once.
func (w *Worker) paused() (pause, bool) {
	var p pause
	if ok, err := w.load(pauseFile, &p); !ok || err != nil {
		return pause{}, false
	}
	if !w.clk.Now().Before(p.Until) {
		w.remove(pauseFile)
		w.logf("pause over; claiming again")
		return pause{}, false
	}
	if !p.Until.Equal(w.pauseSeen) {
		w.pauseSeen = p.Until
		w.logf("paused until %s: %s", stamp(p.Until), p.Reason)
	}
	return p, true
}

// sleepUntil waits until the clock reaches t or ctx ends.
func (w *Worker) sleepUntil(ctx context.Context, t time.Time) {
	for w.clk.Now().Before(t) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(w.cfg.Tick):
		}
	}
}

func (w *Worker) sleep(ctx context.Context, d time.Duration) { w.sleepUntil(ctx, w.clk.Now().Add(d)) }

func (w *Worker) sleepReal(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// report is the body of a report (docs/doc-worker-api.md).
type report struct {
	Outcome string        `json:"outcome"`
	Summary string        `json:"summary"`
	Reply   string        `json:"reply,omitempty"`
	Drafts  []Draft       `json:"drafts,omitempty"`
	Images  []reportImage `json:"images,omitempty"`
	Choice  *Choice       `json:"choice,omitempty"`
	// plan
	Epics      []reportEpic `json:"epics,omitempty"`
	NotCovered []NotCovered `json:"not_covered,omitempty"`
	// split
	Approach string         `json:"approach,omitempty"`
	Tasks    []DraftTask    `json:"tasks,omitempty"`
	Answers  []FindingReply `json:"answers,omitempty"`
	// check
	Findings []Finding    `json:"findings,omitempty"`
	Verdicts []verdictOut `json:"verdicts,omitempty"`
	// build
	Commit         string          `json:"commit,omitempty"`
	SkipReason     string          `json:"skip_reason,omitempty"`
	CommentAnswers []CommentAnswer `json:"comment_answers,omitempty"`
	FindingAnswers []FindingAnswer `json:"finding_answers,omitempty"`
	TaskChange     *TaskChange     `json:"task_change,omitempty"`
	NewTasks       []NewTask       `json:"new_tasks,omitempty"`
	TestCommand    *string         `json:"test_command,omitempty"`
	TrySteps       string          `json:"try_steps,omitempty"`
	// triage
	Fixes    []FixOut   `json:"fixes,omitempty"`
	AddTo    []AddTo    `json:"add_to,omitempty"`
	NotFixed []NotFixed `json:"not_fixed,omitempty"`
	// fix
	ChangedTests  []ChangedTest `json:"changed_tests,omitempty"`
	NeedsPlanning string        `json:"needs_planning,omitempty"` // RL-32
	// build (RL-29)
	AskFiles []AskFile `json:"ask_files,omitempty"`
	// release (RL-25, RL-27)
	Steps          []StepResult `json:"steps,omitempty"`
	Rescue         string       `json:"rescue,omitempty"`
	Previous       string       `json:"previous,omitempty"`
	PreviousCommit string       `json:"previous_commit,omitempty"`
	// review (R5)
	Tried          *ReviewTried    `json:"tried,omitempty"`
	ReviewFindings []ReviewFinding `json:"review_findings,omitempty"`
	Changes        string          `json:"changes,omitempty"`
	Found          string          `json:"found,omitempty"`
	Fixed          string          `json:"fixed,omitempty"`
	Left           string          `json:"left,omitempty"`
	CheckYourself  string          `json:"check_yourself,omitempty"`
	// review (E16): the pictures are image IDs from the hub.
	Screenshots    []ReportScreenshot `json:"screenshots,omitempty"`
	NoScreenshots  string             `json:"no_screenshots,omitempty"`
	AskFileNotes   []AskFileNote      `json:"ask_file_notes,omitempty"`
	ReviewVerdicts []ReviewVerdict    `json:"review_verdicts,omitempty"`
}

// AskFile is an ask file the epic branch changes, with its diff (RL-29).
type AskFile struct {
	Path string `json:"path"`
	Diff string `json:"diff"`
}

func failureReport(summary string) json.RawMessage {
	b, _ := json.Marshal(report{Outcome: "failure", Summary: summary})
	return b
}

// buildReport makes the report for a Claude run that ended by itself or
// ran out of time. Problems mean Claude should correct its answer.
func buildReport(kind string, res claudeResult, limit time.Duration) (json.RawMessage, []string) {
	switch {
	case res.Stopped == "time limit":
		return failureReport(fmt.Sprintf("Claude ran past the run time limit of %s and was stopped.", limit)), nil
	case res.IsError || res.Subtype != "success":
		return failureReport(fmt.Sprintf("Claude ended with an error (%s): %s", res.Subtype, clip(res.Text+" "+res.Stderr, 300))), nil
	case len(res.Output) == 0 || string(res.Output) == "null":
		return failureReport("Claude ended without an answer."), nil
	}
	rep, p := specOf(kind).build(res.Output)
	if len(p) > 0 {
		return nil, p
	}
	b, _ := json.Marshal(rep)
	return b, nil
}

func describe(r claudeResult) string {
	s := fmt.Sprintf("result %q, error %v, exit %d", r.Subtype, r.IsError, r.ExitCode)
	if r.Stopped != "" {
		s += ", stopped: " + r.Stopped
	}
	if r.Signal != "" {
		s += ", killed by " + r.Signal
	}
	if r.Usage == nil {
		s += ", no usage reported"
	}
	return s
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

func stamp(t time.Time) string {
	if t.IsZero() {
		return "unknown"
	}
	return t.UTC().Format("2006-01-02 15:04 UTC")
}

func newUUID() string {
	var b [16]byte
	rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
