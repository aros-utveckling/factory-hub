package worker_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/store"
)

func TestC14_WriteIgnoresWeeklyPaceButNotTheCap(t *testing.T) {
	// The plan half of C14 is in planning_test.go (TestC23 and TestC14_WithinThePacePlanningIsClaimed).
	e := newEnv(t)
	now := e.clk.Now()
	weekReset := now.Add(84 * time.Hour) // half the week has passed
	past := &usage{FiveHour: 0.1, Week: 0.75, FiveReset: now.Add(4 * time.Hour).Unix(), WeekReset: weekReset.Unix(), Status: "allowed", OverageStatus: "rejected"}
	over := *past
	over.Week = 0.91
	e.script(run{Usage: past, Output: answer("One.")}, run{Usage: &over, Output: answer("Two.")}, run{Usage: &over, Output: answer("Three.")})
	e.send("First.")
	e.start(e.config())
	e.waitFor("the first reply", 5*time.Second, func() bool { return len(e.replies()) == 1 })

	// Weekly use 75% is more than 25 points past the pace of 45%, but
	// write tasks ignore the pace.
	e.send("Second.")
	e.waitFor("the second reply", 5*time.Second, func() bool { return len(e.replies()) == 2 })

	// Weekly use 91% is past the 90% cap: nothing starts.
	e.send("Third.")
	e.waitFor("the give back", 5*time.Second, func() bool { return e.lastRun().Outcome == "given_back" })
	r := e.lastRun()
	if !strings.Contains(r.GiveBackReason, "weekly usage is 91%") || store.ParseTime(r.AvailableAt).Unix() != weekReset.Unix() {
		t.Fatalf("give back: %q at %q, want the weekly reset %s", r.GiveBackReason, r.AvailableAt, weekReset)
	}
	if n := len(e.calls()); n != 2 {
		t.Fatalf("Claude ran %d times", n)
	}
}

func TestC15_UnknownUsageOneRunThenNoneForAnHour(t *testing.T) {
	e := newEnv(t)
	e.script(run{Output: answer("Answered, but no usage was reported.")})
	e.send("First.")
	e.start(e.config())
	e.waitFor("the first reply", 5*time.Second, func() bool { return len(e.replies()) == 1 })
	e.send("Second.")
	e.waitFor("the give back that shows the pause", 5*time.Second, func() bool { return e.lastRun().Outcome == "given_back" })
	e.advanceFor(59*time.Minute, time.Minute)
	if n := len(e.calls()); n != 1 {
		t.Fatalf("Claude ran %d times within the hour", n)
	}
	if !strings.Contains(e.log.String(), "usage could not be read") {
		t.Errorf("the pause is not logged:\n%s", e.log.String())
	}
	e.advanceUntil("the run after the hour", 30*time.Second, 3*time.Minute, func() bool { return len(e.calls()) == 2 })
}

func TestC16_LimitGivesBackAndPausesAcrossRestart(t *testing.T) {
	e := newEnv(t)
	reset := e.clk.Now().Add(2 * time.Hour)
	limited := &usage{FiveHour: 1, Week: 0.4, FiveReset: reset.Unix(), WeekReset: e.clk.Now().Add(72 * time.Hour).Unix(), Status: "rejected", OverageStatus: "rejected"}
	// is_error with subtype "success", as Claude reports a limit.
	e.script(run{Usage: limited, IsError: true, Result: "You've hit your limit · resets 11pm"},
		run{Usage: e.okUsage(), Output: answer("Back after the reset.")})
	e.send("Draft a boot requirement.")
	stop := e.start(e.config())
	e.waitFor("the give back", 5*time.Second, func() bool { return e.lastRun().Outcome == "given_back" })
	task, r := e.lastTask(), e.lastRun()
	if task.State != "ready" || task.FailedAttempts != 0 {
		t.Fatalf("task %s with %d failed attempts", task.State, task.FailedAttempts)
	}
	if r.GiveBackReason != "Claude usage limit reached" || store.ParseTime(r.AvailableAt).Unix() != reset.Unix() {
		t.Fatalf("give back: %q at %q, want %s", r.GiveBackReason, r.AvailableAt, reset)
	}

	stop()
	e.start(e.config()) // a restart keeps the pause
	e.advanceFor(115*time.Minute, 5*time.Minute)
	if n := len(e.runs(task.ID)); n != 1 {
		t.Fatalf("a task was claimed during the pause: %d runs", n)
	}
	e.advanceUntil("the reply after the reset", time.Minute, 10*time.Minute, func() bool { return len(e.replies()) == 1 })
	if n := len(e.calls()); n != 2 {
		t.Fatalf("Claude ran %d times", n)
	}
}

func TestC16_ExtraUsageStopsClaudeAtOnce(t *testing.T) {
	e := newEnv(t)
	u := e.okUsage()
	u.UsingOverage = true
	e.script(run{Hang: true, Usage: u})
	e.send("Draft a boot requirement.")
	e.start(e.config())
	e.waitFor("the give back", 5*time.Second, func() bool { return e.lastRun().Outcome == "given_back" })
	if pid := e.claudePID(); alive(pid) {
		t.Fatal("Claude is still running")
	}
	r := e.lastRun()
	if !strings.Contains(r.GiveBackReason, "paid extra usage") || r.AvailableAt == "" {
		t.Fatalf("give back: %q at %q", r.GiveBackReason, r.AvailableAt)
	}
	if _, err := os.Stat(filepath.Join(e.dir, "state", "pause.json")); err != nil {
		t.Fatal("no pause saved")
	}
}

func TestExtraUsageTurnedOnPausesAnHourThenChecksAgain(t *testing.T) {
	e := newEnv(t)
	u := e.okUsage()
	u.OverageStatus = "allowed"
	e.script(run{Usage: u, Output: answer("One.")}, run{Usage: e.okUsage(), Output: answer("Two.")})
	e.send("First.")
	e.start(e.config())
	e.waitFor("the first reply", 5*time.Second, func() bool { return len(e.replies()) == 1 })
	e.waitFor("the pause", 5*time.Second, func() bool { return strings.Contains(e.log.String(), "paid extra usage is turned on") })
	e.send("Second.")
	e.waitFor("the give back that shows the pause", 5*time.Second, func() bool {
		return strings.Contains(e.lastRun().GiveBackReason, "paid extra usage is turned on")
	})
	e.advanceFor(59*time.Minute, time.Minute)
	if n := len(e.calls()); n != 1 {
		t.Fatalf("Claude ran %d times during the pause", n)
	}
	e.advanceUntil("the check run", 30*time.Second, 3*time.Minute, func() bool { return len(e.replies()) == 2 })
}

func TestLimitWithoutResetTimePausesAnHour(t *testing.T) {
	e := newEnv(t)
	e.script(run{IsError: true, Result: "Claude AI usage limit reached|1734567890"})
	e.send("Draft a boot requirement.")
	start := e.clk.Now()
	e.start(e.config())
	e.waitFor("the give back", 5*time.Second, func() bool { return e.lastRun().Outcome == "given_back" })
	if at := store.ParseTime(e.lastRun().AvailableAt); at.Sub(start) != time.Hour {
		t.Fatalf("available at %s, want 1 hour after %s", at, start)
	}
}

func TestOtherLimitsAreNormalFailures(t *testing.T) {
	for _, text := range []string{"Prompt is too long: context limit reached", "Claude's response exceeded the 32000 output token maximum limit", "Reached the turn limit"} {
		t.Run(text, func(t *testing.T) {
			e := newEnv(t)
			e.st.SetLimits(15, 1, 30)
			e.script(run{Usage: e.okUsage(), IsError: true, Result: text})
			e.send("Hello.")
			e.start(e.config())
			e.waitFor("the run to end", 5*time.Second, func() bool { o := e.lastRun().Outcome; return o != "" })
			if r := e.lastRun(); r.Outcome != "failure" || !strings.Contains(r.Summary, text) {
				t.Fatalf("want a failure naming the error, got %q: %q %q", r.Outcome, r.Summary, r.GiveBackReason)
			}
		})
	}
}

func TestC21_TemporaryErrorsAndExpiredLoginGiveBack(t *testing.T) {
	e := newEnv(t)
	errs := []run{
		{Usage: e.okUsage(), IsError: true, APIError: 529, Result: "API Error: 529 Overloaded"},
		{IsError: true, APIError: 401, Result: "OAuth token has expired. Please run /login"},
		{Usage: e.okUsage(), IsError: true, APIError: 429, Result: "API Error: 429 rate_limit_error"},
		{IsError: true, Result: "API Error: Connection error (ECONNREFUSED)"},
		{Usage: e.okUsage(), IsError: true, APIError: 500, Result: "API Error: 500 Internal server error"},
	}
	e.script(append(errs, run{Usage: e.okUsage(), Output: answer("Finally.")})...)
	e.send("Hello.")
	e.start(e.config())
	waits := []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 15 * time.Minute}
	for i, wait := range waits {
		e.advanceUntil(fmt.Sprintf("give back %d", i+1), 30*time.Second, 20*time.Minute, func() bool {
			return len(e.runs(e.lastTask().ID)) == i+1 && e.lastRun().Outcome == "given_back"
		})
		r, task := e.lastRun(), e.lastTask()
		if task.FailedAttempts != 0 || task.State != "ready" {
			t.Fatalf("try %d: task %s with %d failed attempts", i+1, task.State, task.FailedAttempts)
		}
		// The clock moves in 30-second steps while the worker acts.
		if got := store.ParseTime(r.AvailableAt).Sub(store.ParseTime(r.EndedAt)); (got - wait).Abs() > 30*time.Second {
			t.Fatalf("try %d: can work again after %s, want %s (%q)", i+1, got, wait, r.GiveBackReason)
		}
		login := strings.Contains(r.GiveBackReason, "must log in again")
		if login != (i == 1) {
			t.Fatalf("try %d: reason %q", i+1, r.GiveBackReason)
		}
		// Nothing is claimed before the time the worker gave.
		avail := store.ParseTime(r.AvailableAt)
		for e.clk.Now().Add(30 * time.Second).Before(avail) {
			e.clk.Advance(30 * time.Second)
			time.Sleep(15 * time.Millisecond)
		}
		if n := len(e.runs(task.ID)); n != i+1 {
			t.Fatalf("try %d: claimed again before the wait was over", i+1)
		}
	}
	e.advanceUntil("the reply", 30*time.Second, 2*time.Minute, func() bool { return len(e.replies()) == 1 })
	if task := e.lastTask(); task.FailedAttempts != 0 || task.State != "done" {
		t.Fatalf("task %s with %d failed attempts", task.State, task.FailedAttempts)
	}
}

func TestPauseAfterATaskIsShownOnTheNextTask(t *testing.T) {
	e := newEnv(t)
	e.script(run{Output: answer("Answered, but no usage was reported.")}, run{Usage: e.okUsage(), Output: answer("After the pause.")})
	e.send("First.")
	start := e.clk.Now()
	e.start(e.config())
	e.waitFor("the first reply", 5*time.Second, func() bool { return len(e.replies()) == 1 })

	e.send("Second.")
	e.waitFor("the give back", 5*time.Second, func() bool { return e.lastRun().Outcome == "given_back" })
	r := e.lastRun()
	if !strings.Contains(r.GiveBackReason, "usage could not be read") || store.ParseTime(r.AvailableAt).Sub(start) != time.Hour {
		t.Fatalf("give back: %q at %q", r.GiveBackReason, r.AvailableAt)
	}
	task := e.lastTask()
	e.advanceFor(59*time.Minute, time.Minute)
	if n := len(e.runs(task.ID)); n != 1 {
		t.Fatalf("claimed %d times during the pause", n)
	}
	e.advanceUntil("the reply after the pause", 30*time.Second, 3*time.Minute, func() bool { return len(e.replies()) == 2 })
}

func TestGiveBackIsRetriedWhileTheHubIsDown(t *testing.T) {
	e := newEnv(t)
	reset := e.clk.Now().Add(2 * time.Hour)
	limited := &usage{FiveHour: 1, Week: 0.4, FiveReset: reset.Unix(), WeekReset: e.clk.Now().Add(72 * time.Hour).Unix(), Status: "rejected", OverageStatus: "rejected"}
	e.script(run{WaitFile: e.gate(), Usage: limited, IsError: true, Result: "You've hit your limit · resets 11pm"})
	e.send("Hello.")
	e.start(e.config())
	e.waitFor("Claude to start", 5*time.Second, e.claudeStarted)
	e.down()
	e.release()
	e.waitFor("a failed give back", 5*time.Second, func() bool { return strings.Contains(e.log.String(), "give back failed") })
	e.up()
	e.advanceUntil("the give back", time.Second, 2*time.Minute, func() bool { return e.lastRun().Outcome == "given_back" })
	r, task := e.lastRun(), e.lastTask()
	if r.GiveBackReason != "Claude usage limit reached" || task.FailedAttempts != 0 || task.State != "ready" {
		t.Fatalf("give back %q, task %s with %d failed attempts", r.GiveBackReason, task.State, task.FailedAttempts)
	}
}

func TestGiveBackStopsWhenTheLeaseHasEnded(t *testing.T) {
	e := newEnv(t)
	e.script(run{WaitFile: e.gate(), IsError: true, Result: "You've hit your limit · resets 11pm"})
	e.send("Hello.")
	e.start(e.config())
	e.waitFor("Claude to start", 5*time.Second, e.claudeStarted)
	e.down()
	e.release()
	e.waitFor("a failed give back", 5*time.Second, func() bool { return strings.Contains(e.log.String(), "give back failed") })
	e.advanceUntil("the worker to give up", 30*time.Second, 20*time.Minute, func() bool {
		return strings.Contains(e.log.String(), "the lease has ended")
	})
}

func TestMissingUsageWindowMeansUnknownUsage(t *testing.T) {
	e := newEnv(t)
	half := e.okUsage()
	half.OmitWeek = true
	e.script(run{Usage: half, Output: answer("Only the 5-hour window was reported.")})
	e.send("First.")
	e.start(e.config())
	e.waitFor("the first reply", 5*time.Second, func() bool { return len(e.replies()) == 1 })
	e.send("Second.")
	e.waitFor("the give back", 5*time.Second, func() bool {
		return e.lastRun().Outcome != "" && e.lastRun().Outcome != "success" || len(e.replies()) == 2
	})
	if r := e.lastRun(); r.Outcome != "given_back" || !strings.Contains(r.GiveBackReason, "usage could not be read") {
		t.Fatalf("want the task given back for unknown usage, got %q %q", r.Outcome, r.GiveBackReason)
	}
	if _, err := os.Stat(filepath.Join(e.dir, "state", "usage.json")); err == nil {
		t.Fatal("half the usage was saved as known")
	}
}
