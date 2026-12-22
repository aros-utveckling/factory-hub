package worker_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

)

func (e *env) pausePath() string { return filepath.Join(e.dir, "state", "pause.json") }

// savedPause is the pause on disk as a map; nil when there is none.
func (e *env) savedPause() map[string]any {
	b, err := os.ReadFile(e.pausePath())
	if err != nil {
		return nil
	}
	var m map[string]any
	if json.Unmarshal(b, &m) != nil {
		return nil
	}
	return m
}

func (e *env) starts() int { return strings.Count(e.log.String(), "claude is logged in") }

// capPaused runs a worker to a saved 5-hour cap pause: use 75%, cap 70%.
// It returns the function that stops the worker.
func (e *env) capPaused(second run) func() {
	e.t.Helper()
	u := e.halfWeek(0.75, 0.2)
	e.script(run{Usage: u, Output: answer("One.")}, second)
	e.mustSetLimits("", "", "70")
	stop := e.start(e.config())
	e.send("First.")
	e.waitFor("the first reply", 5*time.Second, func() bool { return len(e.replies()) == 1 })
	e.send("Second.")
	e.waitFor("a saved cap pause", 5*time.Second, func() bool {
		p := e.savedPause()
		return p != nil && p["cause"] == "5-hour cap" && p["shown"] == true
	})
	return stop
}

func (e *env) secondRuns() {
	e.t.Helper()
	took := e.advanceUntil("the second run", 5*time.Second, 55*time.Second, func() bool { return len(e.calls()) == 2 })
	if took > time.Minute {
		e.t.Fatalf("took %s of the fake clock", took)
	}
	if e.pauseSaved() {
		e.t.Fatal("the pause is still saved")
	}
}

func TestPauseEndsWithLimitChange(t *testing.T) {
	t.Run("T54: raising a cap ends holding back within a minute", func(t *testing.T) {
		e := newEnv(t)
		e.capPaused(run{Usage: e.halfWeek(0.75, 0.2), Output: answer("Two.")})
		e.mustSetLimits("", "", "85")
		e.secondRuns()
		if e.starts() != 1 || !strings.Contains(e.log.String(), "pause ended because the hub's limits changed") {
			t.Fatalf("log:\n%s", e.log.String())
		}
	})

	t.Run("T53: raising the pace ends holding back within a minute", func(t *testing.T) {
		e := newEnv(t)
		e.script(run{Usage: e.halfWeek(0.1, 0.6), Output: answer("One.")}, run{Usage: e.halfWeek(0.1, 0.6), Output: planOut})
		e.mustSetLimits("5", "", "")
		e.start(e.config())
		e.firstWrite()
		e.readyPlan()
		e.planHeldBy("weekly pace")
		e.mustSetLimits("25", "", "")
		took := e.advanceUntil("the plan task", 5*time.Second, 55*time.Second, func() bool { return len(e.epics()) == 1 })
		if e.starts() != 1 {
			t.Fatalf("took %s; %d starts\n%s", took, e.starts(), e.log.String())
		}
	})
}

func TestCapPauseSavedAcrossARestart(t *testing.T) {
	e := newEnv(t)
	stop := e.capPaused(run{Usage: e.halfWeek(0.75, 0.2), Output: answer("Two.")})
	stop()
	e.mustSetLimits("", "", "85")
	e.start(e.config())
	e.secondRuns()
	if e.starts() != 2 {
		t.Fatalf("starts: %d", e.starts())
	}
}

func TestCapPauseWithoutACause(t *testing.T) {
	e := newEnv(t)
	stop := e.capPaused(run{Usage: e.halfWeek(0.75, 0.2), Output: answer("Two.")})
	stop()
	p := e.savedPause()
	delete(p, "cause")
	p["reason"] = "Claude 5-hour usage is 75%, at or over the cap of 70%"
	b, _ := json.Marshal(p)
	if err := os.WriteFile(e.pausePath(), b, 0o600); err != nil {
		t.Fatal(err)
	}
	e.mustSetLimits("", "", "85")
	e.start(e.config())
	e.secondRuns()
}

func TestOtherPausesAreNotShortened(t *testing.T) {
	for _, reason := range []string{
		"Claude usage limit reached",
		"Claude's usage could not be read; one task will check again after this pause",
		"Claude began to use paid extra usage, so the worker stopped it",
		"The worker stopped Claude before it did anything: unsafe setup. This is not the task's fault.",
	} {
		t.Run(reason[:12], func(t *testing.T) {
			e := newEnv(t)
			e.script(run{Usage: e.halfWeek(0.1, 0.2), Output: answer("One.")}, run{Usage: e.halfWeek(0.1, 0.2), Output: answer("Two.")})
			stop := e.start(e.config())
			e.send("First.")
			e.waitFor("the first reply", 5*time.Second, func() bool { return len(e.replies()) == 1 })
			stop()
			until := e.clk.Now().Add(3 * time.Hour)
			e.pauseShown(until, reason)
			e.mustSetLimits("100", "100", "100")
			e.start(e.config())
			e.send("Second.")
			for i := 0; i < 12; i++ {
				e.clk.Advance(10 * time.Second)
				time.Sleep(30 * time.Millisecond)
			}
			time.Sleep(1500 * time.Millisecond)
			if len(e.calls()) != 1 || !e.pauseSaved() {
				t.Fatalf("%d Claude calls; pause saved: %v\n%s", len(e.calls()), e.pauseSaved(), e.log.String())
			}
		})
	}
}

func TestAnotherCapStillBlocks(t *testing.T) {
	e := newEnv(t)
	u := e.halfWeek(0.75, 0.85)
	e.script(run{Usage: u, Output: answer("One.")}, run{Usage: u, Output: answer("Two.")})
	e.mustSetLimits("", "80", "70")
	e.start(e.config())
	e.send("First.")
	e.waitFor("the first reply", 5*time.Second, func() bool { return len(e.replies()) == 1 })
	e.send("Second.")
	e.waitFor("a saved cap pause", 5*time.Second, func() bool { p := e.savedPause(); return p != nil && p["cause"] == "5-hour cap" })
	e.mustSetLimits("", "80", "85")
	e.advanceUntil("the pause to name the weekly cap", 5*time.Second, 55*time.Second, func() bool {
		p := e.savedPause()
		return p != nil && p["cause"] == "weekly cap"
	})
	p := e.savedPause()
	if !strings.Contains(p["reason"].(string), "weekly cap of 80%") || p["shown"] != true {
		t.Fatalf("pause: %v", p)
	}
	want := time.Unix(u.WeekReset, 0).UTC()
	if got, _ := time.Parse(time.RFC3339Nano, p["until"].(string)); got.Sub(want).Abs() > time.Second {
		t.Fatalf("pause until %v, want %v", p["until"], want)
	}
	if len(e.calls()) != 1 {
		t.Fatalf("Claude ran %d times", len(e.calls()))
	}
}

func TestHeldMergeIsClaimedAfterACapRaise(t *testing.T) {
	e := newEnv(t)
	e.script(run{Usage: e.halfWeek(0.75, 0.2), Output: answer("One.")})
	e.mustSetLimits("", "", "70")
	e.start(e.config())
	e.send("First.")
	e.waitFor("the first reply", 5*time.Second, func() bool { return len(e.replies()) == 1 })
	if err := e.st.CloseSession(e.sid, "user:1"); err != nil {
		t.Fatal(err)
	}
	m := setUpMerge(e)
	m.commitOn("main", "save.js", "other\n")
	e.waitFor("the merge to be held", 10*time.Second, func() bool {
		return strings.Contains(e.log.String(), "claiming no merge tasks until") && len(e.runs(m.mergeID)) == 1 && e.runs(m.mergeID)[0].EndedAt != ""
	})
	if !strings.Contains(e.runs(m.mergeID)[0].GiveBackReason, "5-hour cap") {
		t.Fatalf("reason: %q", e.runs(m.mergeID)[0].GiveBackReason)
	}
	e.mustSetLimits("", "", "85")
	e.advanceUntil("the merge to be claimed again", 5*time.Second, 55*time.Second, func() bool { return len(e.runs(m.mergeID)) == 2 })
	if !strings.Contains(e.log.String(), "merge tasks are claimed again because the hub's limits changed") {
		t.Fatalf("log:\n%s", e.log.String())
	}
}
