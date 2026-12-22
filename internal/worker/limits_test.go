package worker_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/store"
	"github.com/aros-utveckling/factory-hub/internal/worker"
)

// halfWeek is usage with half the week gone and the given weekly and
// 5-hour use: the weekly pace is 45% (0.9 * 1/2).
func (e *env) halfWeek(five, week float64) *usage {
	now := e.clk.Now()
	return &usage{FiveHour: five, Week: week, FiveReset: now.Add(3 * time.Hour).Unix(), WeekReset: now.Add(84 * time.Hour).Unix(),
		Status: "allowed", OverageStatus: "rejected"}
}

// firstWrite lets a write run report the usage, then ends the session.
func (e *env) firstWrite() {
	e.t.Helper()
	e.send("First.")
	e.waitFor("the first reply", 5*time.Second, func() bool { return len(e.replies()) == 1 })
	if err := e.st.CloseSession(e.sid, "user:1"); err != nil {
		e.t.Fatal(err)
	}
}

// reopen opens a new writing session and sends a message in it.
func (e *env) reopen(text string) {
	e.t.Helper()
	sid, err := e.st.OpenSession(e.pid, e.wid)
	if err != nil {
		e.t.Fatal(err)
	}
	e.sid = sid
	e.send(text)
}

func (e *env) readyPlan() {
	e.t.Helper()
	n, err := e.st.SaveDraft(e.pid, store.RequirementInput{Title: "Saves", Text: "The game can be saved.", Priority: 4,
		Tests: []store.TestInput{{Title: "Save and load", How: "save, quit, load", Expected: "same state", Kind: "automatic"}}}, "user:1")
	if err != nil {
		e.t.Fatal(err)
	}
	if err := e.st.ApproveDraft(e.pid, n, "user:1"); err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.st.StartPlanning(e.pid, []int64{n}, "user:1"); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) pauseSaved() bool {
	_, err := os.Stat(filepath.Join(e.dir, "state", "pause.json"))
	return err == nil
}

func (e *env) planHeldBy(reason string) {
	e.t.Helper()
	e.waitFor("a claim held back by "+reason, 5*time.Second, func() bool {
		w, err := e.st.Worker(e.wid)
		return err == nil && !strings.Contains(w.ClaimKinds, "plan") && strings.Contains(w.KindsReason, reason)
	})
}

func TestLimitsFromTheHub(t *testing.T) {
	t.Run("T40: a stricter pace from the hub", func(t *testing.T) {
		e := newEnv(t)
		e.script(run{Usage: e.halfWeek(0.1, 0.6), Output: answer("One.")}, run{Usage: e.halfWeek(0.1, 0.6), Output: answer("Two.")}, run{Usage: e.halfWeek(0.1, 0.6), Output: planOut})
		e.mustSetLimits("5", "", "")
		e.start(e.config(worker.EnvPaceAhead, "25"))
		e.firstWrite()
		e.readyPlan()
		e.planHeldBy("weekly pace")
		time.Sleep(300 * time.Millisecond)
		if len(e.calls()) != 1 || e.tasksOfKind("plan")[0].State != store.TaskReady {
			t.Fatalf("the plan task started: %d Claude calls", len(e.calls()))
		}
		e.reopen("Second.")
		e.waitFor("the write task", 5*time.Second, func() bool { return len(e.replies()) == 1 })
		if len(e.tasksOfKind("plan")) != 1 || e.tasksOfKind("plan")[0].State != store.TaskReady {
			t.Fatal("the plan task must still wait")
		}
	})

	t.Run("T41: a looser pace from the hub", func(t *testing.T) {
		e := newEnv(t)
		e.script(run{Usage: e.halfWeek(0.1, 0.6), Output: answer("One.")}, run{Usage: e.halfWeek(0.1, 0.6), Output: planOut})
		e.mustSetLimits("25", "", "")
		e.start(e.config(worker.EnvPaceAhead, "5"))
		e.firstWrite()
		e.readyPlan()
		e.waitFor("the epic", 5*time.Second, func() bool { return len(e.epics()) == 1 })
	})

	t.Run("T74: empty means the default of 25", func(t *testing.T) {
		e := newEnv(t)
		e.script(run{Usage: e.halfWeek(0.1, 0.6), Output: answer("One.")}, run{Usage: e.halfWeek(0.1, 0.6), Output: planOut})
		e.mustSetLimits("5", "", "")
		e.mustSetLimits("", "", "")
		if page := e.workerPage(); !strings.Contains(page, "Empty: the default of 25 points applies") {
			t.Fatalf("the page does not show the default:\n%s", page)
		}
		e.start(e.config(worker.EnvPaceAhead, "5"))
		e.firstWrite()
		e.readyPlan()
		e.waitFor("the epic", 5*time.Second, func() bool { return len(e.epics()) == 1 })
	})

	t.Run("T43: a stricter cap from the hub", func(t *testing.T) {
		e := newEnv(t)
		e.script(run{Usage: e.halfWeek(0.1, 0.85), Output: answer("One.")}, run{Usage: e.halfWeek(0.1, 0.85), Output: answer("Two.")})
		e.mustSetLimits("", "80", "")
		e.start(e.config(worker.EnvCapWeek, "90"))
		e.send("First.")
		e.waitFor("the first reply", 5*time.Second, func() bool { return len(e.replies()) == 1 })
		e.send("Second.")
		e.waitFor("the give back", 5*time.Second, func() bool { return e.lastRun().Outcome == "given_back" })
		if r := e.lastRun().GiveBackReason; !strings.Contains(r, "weekly cap of 80%") {
			t.Fatalf("give back reason %q", r)
		}
		if len(e.calls()) != 1 {
			t.Fatalf("Claude ran %d times", len(e.calls()))
		}
	})

	t.Run("T75: a looser cap from the hub", func(t *testing.T) {
		e := newEnv(t)
		e.script(run{Usage: e.halfWeek(0.92, 0.2), Output: answer("One.")}, run{Usage: e.halfWeek(0.92, 0.2), Output: answer("Two.")})
		e.mustSetLimits("", "", "95") // accepted although the local cap is 70%
		e.start(e.config(worker.EnvCap5h, "70"))
		e.send("First.")
		e.waitFor("the first reply", 5*time.Second, func() bool { return len(e.replies()) == 1 })
		e.send("Second.")
		e.waitFor("the second reply", 5*time.Second, func() bool { return len(e.replies()) == 2 })
	})

	t.Run("T76: empty means the default of 90 percent", func(t *testing.T) {
		for _, c := range []struct {
			name       string
			five, week float64
			start      bool
			reason     string
		}{{"85 percent in 5 hours", 0.85, 0.2, true, ""}, {"92 percent in 5 hours", 0.92, 0.2, false, "5-hour cap of 90%"}, {"92 percent in the week", 0.1, 0.92, false, "weekly cap of 90%"}} {
			t.Run(c.name, func(t *testing.T) {
				e := newEnv(t)
				u := e.halfWeek(c.five, c.week)
				e.script(run{Usage: u, Output: answer("One.")}, run{Usage: u, Output: answer("Two.")})
				if page := e.workerPage(); strings.Count(page, "Empty: the default of 90% applies") != 2 {
					t.Fatalf("the page does not show both defaults:\n%s", page)
				}
				e.start(e.config(worker.EnvCap5h, "70", worker.EnvCapWeek, "70"))
				e.send("First.")
				e.waitFor("the first reply", 5*time.Second, func() bool { return len(e.replies()) == 1 })
				e.send("Second.")
				if c.start {
					e.waitFor("the second reply", 5*time.Second, func() bool { return len(e.replies()) == 2 })
					return
				}
				e.waitFor("the give back", 5*time.Second, func() bool { return e.lastRun().Outcome == "given_back" })
				if r := e.lastRun().GiveBackReason; !strings.Contains(r, c.reason) {
					t.Fatalf("give back reason %q, want %q", r, c.reason)
				}
				if len(e.calls()) != 1 {
					t.Fatalf("Claude ran %d times", len(e.calls()))
				}
			})
		}
	})

	t.Run("T47: a change while the worker runs", func(t *testing.T) {
		e := newEnv(t)
		u := e.halfWeek(0.1, 0.6)
		e.script(run{Usage: u, Output: answer("One.")}, run{Usage: u, Output: planOut}, run{Usage: u, Output: answer("Two.")})
		e.start(e.config()) // one worker; it is never restarted
		e.firstWrite()
		e.readyPlan()
		e.waitFor("the epic", 5*time.Second, func() bool { return len(e.epics()) == 1 })
		e.mustSetLimits("", "50", "")
		e.reopen("Second.")
		e.waitFor("the give back", 5*time.Second, func() bool { return e.lastRun().Outcome == "given_back" })
		if r := e.lastRun().GiveBackReason; !strings.Contains(r, "weekly cap of 50%") {
			t.Fatalf("give back reason %q", r)
		}
		if len(e.calls()) != 2 || strings.Count(e.log.String(), "claude is logged in") != 1 {
			t.Fatalf("Claude ran %d times", len(e.calls()))
		}
	})
}

func TestLimitsNotSentByAnOlderHub(t *testing.T) {
	e := newEnv(t)
	e.script(run{Usage: e.halfWeek(0.1, 0.6), Output: answer("One.")}, run{Usage: e.halfWeek(0.1, 0.6), Output: planOut})
	e.mustSetLimits("1", "1", "1") // the older hub does not send them
	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := httptest.NewRecorder()
		e.hub.Handler().ServeHTTP(rec, r)
		body := withoutLimits(rec.Body.Bytes())
		for k, v := range rec.Header() {
			if k != "Content-Length" {
				w.Header()[k] = v
			}
		}
		w.WriteHeader(rec.Code)
		w.Write(body)
	}))
	defer old.Close()
	cfg := e.config(worker.EnvPaceAhead, "5")
	cfg.HubURL = old.URL
	e.start(cfg)
	e.firstWrite() // 60% use is over the hub's 1% cap, but this hub sends no limits: the defaults apply
	e.readyPlan()
	e.waitFor("the epic", 5*time.Second, func() bool { return len(e.epics()) == 1 })
}

func TestCapLoweredWhileAClaimWaits(t *testing.T) {
	e := newEnv(t)
	u := e.halfWeek(0.1, 0.85)
	e.script(run{Usage: u, Output: answer("One.")}, run{Usage: u, Output: answer("Two.")})
	e.start(e.config())
	e.send("First.")
	e.waitFor("the first reply", 5*time.Second, func() bool { return len(e.replies()) == 1 })
	time.Sleep(300 * time.Millisecond) // a claim is waiting
	e.mustSetLimits("", "80", "")
	e.send("Second.")
	e.waitFor("the give back", 5*time.Second, func() bool { return e.lastRun().Outcome == "given_back" })
	if r := e.lastRun().GiveBackReason; !strings.Contains(r, "weekly cap of 80%") {
		t.Fatalf("give back reason %q", r)
	}
	if len(e.calls()) != 1 || !e.pauseSaved() {
		t.Fatalf("Claude ran %d times; pause saved: %v", len(e.calls()), e.pauseSaved())
	}
}

func TestPaceLoweredWhileAClaimWaits(t *testing.T) {
	e := newEnv(t)
	u := e.halfWeek(0.1, 0.6)
	e.script(run{Usage: u, Output: answer("One.")}, run{Usage: u, Output: answer("Two.")})
	e.start(e.config())
	e.firstWrite()
	time.Sleep(300 * time.Millisecond) // a claim for every kind is waiting
	e.mustSetLimits("5", "", "")
	e.readyPlan()
	e.waitFor("the give back", 5*time.Second, func() bool { return e.lastRun().Outcome == "given_back" })
	if r := e.lastRun().GiveBackReason; !strings.Contains(r, "weekly pace") {
		t.Fatalf("give back reason %q", r)
	}
	if e.pauseSaved() {
		t.Fatal("a pace refusal saved a pause")
	}
	e.reopen("Second.")
	e.waitFor("the write task", 5*time.Second, func() bool { return len(e.replies()) == 1 })
}

func TestStricterLimitDoesNotStopARun(t *testing.T) {
	e := newEnv(t)
	e.script(run{WaitFile: e.gate(), Usage: e.okUsage(), Output: answer("Done.")})
	e.start(e.config())
	e.send("First.")
	e.waitFor("Claude", 5*time.Second, e.claudeStarted)
	e.mustSetLimits("0", "1", "1")
	time.Sleep(1200 * time.Millisecond) // the worker asks for its limits again
	e.release()
	e.waitFor("the reply", 5*time.Second, func() bool { return len(e.replies()) == 1 })
	if e.lastRun().Outcome == "given_back" {
		t.Fatal("the run was given back")
	}
}

// withoutLimits drops the "limits" key of a JSON object, as an older hub
// does not send it.
func withoutLimits(b []byte) []byte {
	var m map[string]json.RawMessage
	if json.Unmarshal(b, &m) != nil {
		return b
	}
	delete(m, "limits")
	out, _ := json.Marshal(m)
	return out
}
