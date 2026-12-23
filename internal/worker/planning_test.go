package worker_test

import (
	"strings"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/store"
)

const week = 7 * 24 * time.Hour

// stamp is how the worker's log writes a time.
func stamp(t time.Time) string { return t.UTC().Format("2006-01-02 15:04 UTC") }

// planningEnv is an env whose worker has no writing session, with one
// approved requirement (R1, test T1) and a plan task for it.
func planningEnv(t *testing.T, runs ...run) *env {
	e := newEnv(t, runs...)
	if err := e.st.CloseSession(e.sid, "user:1"); err != nil {
		t.Fatal(err)
	}
	addPlan(e)
	return e
}

// addPlan approves a requirement (R1, test T1) and queues a plan task for it.
func addPlan(e *env) {
	t := e.t
	n, err := e.st.SaveDraft(e.pid, store.RequirementInput{Title: "Saves", Text: "The game can be saved.", Priority: 4,
		Tests: []store.TestInput{{Title: "Save and load", How: "save, quit, load", Expected: "same state", Kind: "automatic"}}}, "user:1")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.ApproveDraft(e.pid, n, "user:1"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.StartPlanning(e.pid, []int64{n}, "user:1"); err != nil {
		t.Fatal(err)
	}
}

func (e *env) epics() []store.Epic {
	e.t.Helper()
	es, err := e.st.Epics(e.pid)
	if err != nil {
		e.t.Fatal(err)
	}
	return es
}

func (e *env) tasksOfKind(kind string) []store.Task {
	ts, _ := e.st.Tasks(e.pid)
	var out []store.Task
	for _, t := range ts {
		if t.Kind == kind {
			out = append(out, t)
		}
	}
	return out
}

var planOut = map[string]any{"summary": "One epic.", "not_covered": []any{}, "epics": []any{map[string]any{
	"key": "E1", "title": "Saving", "goal": "A game that saves", "criteria": "Saving works", "test_note": "Builds T1 as a unit test",
	"priority": 4, "requirements": []int{1}, "depends_on": []string{}}}}

func splitOut(answers ...map[string]any) map[string]any {
	if answers == nil {
		answers = []map[string]any{}
	}
	return map[string]any{"summary": "Two tasks.", "approach": "One Go package with a save file.", "answers": answers, "tasks": []any{
		map[string]any{"key": "D1", "title": "Skeleton", "brief": "Make it run", "criteria": "It starts", "tests": "start test", "priority": 4, "depends_on": []string{}, "capabilities": []string{}},
		map[string]any{"key": "D2", "title": "Save", "brief": "Save the game", "criteria": "State survives", "tests": "TestT1_SaveAndLoad", "priority": 3, "depends_on": []string{"D1"}, "capabilities": []string{}},
	}}
}

func checkOut(findings []map[string]any, verdicts ...map[string]any) map[string]any {
	if findings == nil {
		findings = []map[string]any{}
	}
	if verdicts == nil {
		verdicts = []map[string]any{}
	}
	return map[string]any{"summary": "Checked.", "findings": findings, "verdicts": verdicts}
}

// WK-29: a plan, split and check run end to end against the hub, each in
// a read-only Claude with its own role and schema.
func TestWK29_PlanSplitCheckRunEndToEnd(t *testing.T) {
	e := planningEnv(t)
	blocking := []map[string]any{{"severity": "blocking", "about": "D2", "text": "D2 does not name T1 in its test."}}
	e.script(
		run{Usage: e.okUsage(), Output: planOut},
		run{Usage: e.okUsage(), Output: splitOut()},
		run{Usage: e.okUsage(), Output: checkOut(blocking)},
		run{Usage: e.okUsage(), Output: splitOut(map[string]any{"finding": 1, "answer": "D2 now names TestT1_SaveAndLoad."})},
		run{Usage: e.okUsage(), Output: checkOut(nil, map[string]any{"finding": 1, "solved": true, "note": "fixed"})},
	)
	e.start(e.config())
	e.waitFor("the proposed epic", 5*time.Second, func() bool { return len(e.epics()) == 1 })
	ep := e.epics()[0]
	if ep.State != store.EpicProposed || ep.Goal != "A game that saves" || ep.Title != "Saving" {
		t.Fatalf("epic %+v", ep)
	}
	if err := e.st.ApproveEpic(ep.ID, "user:1"); err != nil {
		t.Fatal(err)
	}
	e.waitFor("the build tasks", 10*time.Second, func() bool { return len(e.tasksOfKind("build")) == 2 })
	if st := e.epics()[0].State; st != store.EpicActive {
		t.Fatalf("epic is %s", st)
	}

	calls := e.calls()
	if len(calls) != 5 {
		t.Fatalf("Claude ran %d times, want 5", len(calls))
	}
	roles := []string{"You plan the project", "You break down one approved epic", "fresh reviewer", "You break down one approved epic", "fresh reviewer"}
	for i, c := range calls {
		if c.arg("--tools") != "Read,Glob,Grep" || !c.has("--restricted") || c.arg("--permission-prompts") != "none" {
			t.Errorf("run %d is not read-only: %v", i+1, c.Args)
		}
		if !strings.Contains(c.arg("--append-system-prompt"), roles[i]) {
			t.Errorf("run %d has the wrong role: %.80s", i+1, c.arg("--append-system-prompt"))
		}
	}
	if !strings.Contains(calls[1].Stdin, "E1 (approved): Saving") {
		t.Errorf("split prompt lacks the epic's title:\n%s", calls[1].Stdin)
	}
	if !strings.Contains(calls[0].Stdin, "R1, version 1: Saves") || !strings.Contains(calls[0].Stdin, "T1 Save and load") {
		t.Errorf("plan prompt lacks the requirement and its test:\n%s", calls[0].Stdin)
	}
	if !strings.Contains(calls[3].Stdin, "F1 (blocking, about D2") || !strings.Contains(calls[3].Stdin, "Findings you must answer") {
		t.Errorf("round 2 split prompt lacks the finding:\n%s", calls[3].Stdin)
	}
	if !strings.Contains(calls[4].Stdin, "say for each whether it is solved") || !strings.Contains(calls[4].Stdin, "fresh session") {
		t.Errorf("round 2 check prompt lacks the finding to judge:\n%s", calls[4].Stdin)
	}
}

// User decision for this slice: split and check prompts give the latest
// breakdown in full, and only findings and answers from earlier ones.
func TestWK29_PromptGivesOnlyTheLatestBreakdownInFull(t *testing.T) {
	e := planningEnv(t)
	first := splitOut()
	first["approach"] = "FIRST APPROACH"
	e.script(
		run{Usage: e.okUsage(), Output: planOut},
		run{Usage: e.okUsage(), Output: first},
		run{Usage: e.okUsage(), Output: checkOut([]map[string]any{{"severity": "blocking", "about": "breakdown", "text": "EARLIER FINDING"}})},
		run{Usage: e.okUsage(), Output: splitOut(map[string]any{"finding": 1, "answer": "EARLIER ANSWER"})},
		run{Usage: e.okUsage(), Output: checkOut(nil, map[string]any{"finding": 1, "solved": true, "note": ""})},
	)
	e.start(e.config())
	e.waitFor("the epic", 5*time.Second, func() bool { return len(e.epics()) == 1 })
	e.st.ApproveEpic(e.epics()[0].ID, "user:1")
	e.waitFor("five runs", 10*time.Second, func() bool { return len(e.calls()) == 5 })
	check2 := e.calls()[4].Stdin
	if strings.Contains(check2, "FIRST APPROACH") {
		t.Errorf("the earlier version's approach is in the prompt")
	}
	for _, want := range []string{"EARLIER FINDING", "EARLIER ANSWER", "One Go package with a save file.", "Breakdown version 2 (latest)", "Breakdown version 1 (earlier: findings and answers only)"} {
		if !strings.Contains(check2, want) {
			t.Errorf("round 2 check prompt lacks %q", want)
		}
	}
}

func TestC23_PastThePaceOnlyWriteIsClaimed(t *testing.T) {
	e := newEnv(t)
	now := e.clk.Now()
	weekStart := now.Add(84*time.Hour - week) // half the week has passed
	past := &usage{FiveHour: 0.1, Week: 0.75, FiveReset: now.Add(4 * time.Hour).Unix(), WeekReset: weekStart.Add(week).Unix(), Status: "allowed", OverageStatus: "rejected"}
	e.script(run{Usage: past, Output: answer("One.")}, run{Usage: past, Output: planOut})
	e.send("First.")
	e.start(e.config())
	e.waitFor("the reply", 5*time.Second, func() bool { return len(e.replies()) == 1 })

	// Now a plan task is ready and the worker has no session.
	e.st.CloseSession(e.sid, "user:1")
	n, _ := e.st.SaveDraft(e.pid, store.RequirementInput{Title: "Saves", Text: "x", Priority: 3,
		Tests: []store.TestInput{{Title: "t", How: "h", Expected: "e", Kind: "automatic"}}}, "user:1")
	e.st.ApproveDraft(e.pid, n, "user:1")
	if _, err := e.st.StartPlanning(e.pid, []int64{n}, "user:1"); err != nil {
		t.Fatal(err)
	}
	// The pace plus 25 points reaches 75% when 5/9 of the week has passed.
	until := weekStart.Add(week * 5 / 9)
	e.waitFor("a write-only claim with the pace as reason", 5*time.Second, func() bool {
		w, err := e.st.Worker(e.wid)
		return err == nil && w.ClaimKinds == "write,merge" && strings.Contains(w.KindsReason, "more than 25 points ahead of the weekly pace") &&
			store.ParseTime(w.KindsUntil).Sub(until).Abs() < time.Second
	})
	time.Sleep(500 * time.Millisecond)
	if len(e.calls()) != 1 {
		t.Fatalf("Claude ran %d times; the plan task must not start past the pace", len(e.calls()))
	}
	if p := e.tasksOfKind("plan")[0]; p.State != store.TaskReady {
		t.Fatalf("plan task is %s", p.State)
	}
	started := "holding back until " + stamp(until) + ": Claude weekly usage is 75%, more than 25 points ahead of the weekly pace of 45%; claiming only write tasks, and merges that need no Claude"
	if got := strings.Count(e.log.String(), "holding back until"); got != 1 || !strings.Contains(e.log.String(), started) {
		t.Fatalf("want one line %q, got %d:\n%s", started, got, e.log.String())
	}

	// When the pace has caught up, the worker says so and plans.
	e.clk.Advance(until.Sub(e.clk.Now()) - time.Minute)
	time.Sleep(1500 * time.Millisecond) // a claim that waits ends in the meantime
	if len(e.calls()) != 1 {
		t.Fatal("the plan run started before the pace caught up")
	}
	e.clk.Advance(2 * time.Minute)
	e.waitFor("the plan run", 5*time.Second, func() bool { return len(e.calls()) == 2 })
	if !strings.Contains(e.log.String(), "stopped holding back: Claude weekly usage is 75%, within 25 points of the weekly pace of 50%; claiming every kind") {
		t.Fatalf("the end of holding back is not logged:\n%s", e.log.String())
	}
}

// C14's plan half: within 25 points of the pace a worker claims every
// kind, so plan work is not held back early in the week.
func TestC14_WithinTheSlackPlanningIsClaimed(t *testing.T) {
	e := newEnv(t)
	now := e.clk.Now()
	half := &usage{FiveHour: 0.1, Week: 0.5, FiveReset: now.Add(4 * time.Hour).Unix(), WeekReset: now.Add(84 * time.Hour).Unix(), Status: "allowed", OverageStatus: "rejected"}
	e.script(run{Usage: half, Output: answer("One.")}, run{Usage: half, Output: planOut})
	e.send("First.")
	e.start(e.config())
	e.waitFor("the reply", 5*time.Second, func() bool { return len(e.replies()) == 1 })

	e.st.CloseSession(e.sid, "user:1")
	n, _ := e.st.SaveDraft(e.pid, store.RequirementInput{Title: "Saves", Text: "x", Priority: 3,
		Tests: []store.TestInput{{Title: "t", How: "h", Expected: "e", Kind: "automatic"}}}, "user:1")
	e.st.ApproveDraft(e.pid, n, "user:1")
	if _, err := e.st.StartPlanning(e.pid, []int64{n}, "user:1"); err != nil {
		t.Fatal(err)
	}
	e.waitFor("the epic", 5*time.Second, func() bool { return len(e.epics()) == 1 })
	if strings.Contains(e.log.String(), "holding back") {
		t.Fatalf("the worker held back at 50%% with half the week gone:\n%s", e.log.String())
	}
}

// C14's plan half: within the pace a worker claims every kind.
func TestC14_WithinThePacePlanningIsClaimed(t *testing.T) {
	e := planningEnv(t)
	e.script(run{Usage: e.okUsage(), Output: planOut})
	e.start(e.config())
	e.waitFor("the epic", 5*time.Second, func() bool { return len(e.epics()) == 1 })
	w, _ := e.st.Worker(e.wid)
	if w.ClaimKinds != "write,triage,plan,split,check,merge" || w.KindsReason != "" {
		t.Fatalf("claim kinds %q, reason %q", w.ClaimKinds, w.KindsReason)
	}
}
