package worker_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/store"
)

// writeRun sends a message and lets the worker answer with the drafts.
func (e *env) writeDrafts(drafts ...draft) {
	e.t.Helper()
	e.script(run{Usage: e.okUsage(), Output: answer("Drafted.", drafts...)})
	e.send("Please write it down.")
	e.start(e.config())
	e.waitFor("the reply", 10*time.Second, func() bool { return len(e.replies()) == 1 })
}

func (e *env) setSteps(steps ...string) {
	e.t.Helper()
	if err := e.st.SetAutoSteps(e.pid, steps, store.UserActor(1)); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) req(n int64) store.Requirement {
	e.t.Helper()
	r, err := e.st.Requirement(e.pid, n)
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

// approvedByHand is R1: approved by the human, with a test.
func (e *env) approvedByHand() {
	e.t.Helper()
	n, err := e.st.SaveDraft(e.pid, store.RequirementInput{Title: "Saves", Text: "The game can be saved.", Priority: 4,
		Tests: []store.TestInput{{Title: "Save", How: "save", Expected: "saved", Kind: "automatic"}}}, store.UserActor(1))
	if err != nil {
		e.t.Fatal(err)
	}
	if err := e.st.ApproveDraft(e.pid, n, store.UserActor(1)); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) approvalWho(r store.Requirement, version int) string {
	e.t.Helper()
	evs, err := e.st.RequirementEvents(r.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, ev := range evs {
		if ev.Version == version && ev.Action == "approved" {
			return ev.Who
		}
	}
	return ""
}

func TestAutoStepsDrafts(t *testing.T) {
	change := draft{Number: 1, Title: "Saves", Text: "The game can be saved twice.", Priority: 4,
		Tests: []wtest{{Title: "Save", How: "save", Expected: "saved", Kind: "automatic"}}}

	t.Run("T152: worker drafts are approved", func(t *testing.T) {
		e := newEnv(t)
		e.approvedByHand()
		e.setSteps(store.StepApproveDrafts)
		e.writeDrafts(goodDraft, change)
		r1, r2 := e.req(1), e.req(2)
		if r1.Draft != nil || r1.Approved == nil || r1.Approved.Version != 2 {
			t.Fatalf("R1: draft %v approved %+v", r1.Draft, r1.Approved)
		}
		if r1.Versions[1].State != store.VersionReplaced {
			t.Errorf("old version is %s", r1.Versions[1].State)
		}
		if r2.Draft != nil || r2.Approved == nil {
			t.Fatalf("R2: draft %v approved %v", r2.Draft, r2.Approved)
		}
		if w := e.approvalWho(r1, 2); w != store.SettingActor {
			t.Errorf("R1 approved by %q", w)
		}
		if w := e.approvalWho(r2, 1); w != store.SettingActor {
			t.Errorf("R2 approved by %q", w)
		}
	})

	t.Run("T154: not ticked means waiting", func(t *testing.T) {
		e := newEnv(t)
		e.writeDrafts(goodDraft)
		if r := e.req(1); r.Draft == nil || r.Approved != nil {
			t.Fatalf("R1: draft %v approved %v", r.Draft, r.Approved)
		}
	})

	t.Run("a worker's draft without a test stays a draft", func(t *testing.T) {
		e := newEnv(t)
		e.setSteps(store.StepApproveDrafts)
		d := goodDraft
		d.Tests = nil
		e.writeDrafts(d, goodDraft)
		if r := e.req(1); r.Draft == nil || r.Approved != nil {
			t.Fatalf("R1 without test: draft %v approved %v", r.Draft, r.Approved)
		}
		if r := e.req(2); r.Approved == nil {
			t.Fatal("R2 with a test is not approved")
		}
		if tk := e.lastTask(); tk.State != store.TaskDone && len(e.replies()) != 1 {
			t.Fatalf("report not accepted: %s", tk.State)
		}
	})

	t.Run("a draft the human edited last waits, also when ticked later", func(t *testing.T) {
		e := newEnv(t)
		e.writeDrafts(goodDraft)
		in := store.RequirementInput{Title: "Boots", Text: "Edited by me.", Priority: 4,
			Tests: []store.TestInput{{Title: "Start", How: "start", Expected: "menu", Kind: "automatic"}}}
		in.Number = 1
		if _, err := e.st.SaveDraft(e.pid, in, store.UserActor(1)); err != nil {
			t.Fatal(err)
		}
		e.setSteps(store.StepApproveDrafts)
		if r := e.req(1); r.Draft == nil || r.Approved != nil {
			t.Fatalf("draft edited by the human was approved: %+v", r)
		}
	})

	t.Run("ticking approves waiting worker drafts and unticking undoes nothing", func(t *testing.T) {
		e := newEnv(t)
		e.writeDrafts(goodDraft)
		if r := e.req(1); r.Draft == nil {
			t.Fatal("no draft")
		}
		e.setSteps(store.StepApproveDrafts)
		if r := e.req(1); r.Approved == nil || e.approvalWho(r, 1) != store.SettingActor {
			t.Fatalf("not approved by the setting: %+v", r)
		}
		e.setSteps()
		if r := e.req(1); r.Approved == nil {
			t.Fatal("unticking undid the approval")
		}
	})
}

func TestAutoStepsHumanDraftWorkerEdit(t *testing.T) {
	e := newEnv(t)
	e.setSteps(store.StepApproveDrafts)
	if _, err := e.st.SaveDraft(e.pid, store.RequirementInput{Title: "Mine", Text: "By hand.", Priority: 3,
		Tests: []store.TestInput{{Title: "t", How: "h", Expected: "e", Kind: "automatic"}}}, store.UserActor(1)); err != nil {
		t.Fatal(err)
	}
	edit := draft{Number: 1, Title: "Mine", Text: "Worker edit.", Priority: 3,
		Tests: []wtest{{Title: "t", How: "h", Expected: "e", Kind: "automatic"}}}
	e.writeDrafts(edit)
	if r := e.req(1); r.Draft == nil || r.Approved != nil || r.Draft.Text != "Worker edit." {
		t.Fatalf("human's draft edited by a worker: %+v", r)
	}
}

// two epics, the second depending on the first.
func twoEpics() map[string]any {
	return map[string]any{"summary": "Two epics.", "not_covered": []any{}, "epics": []any{
		map[string]any{"key": "E1", "title": "Saving", "goal": "A game that saves", "criteria": "Saving works", "test_note": "n",
			"priority": 4, "requirements": []int{1}, "depends_on": []string{}},
		map[string]any{"key": "E2", "title": "Loading", "goal": "A game that loads", "criteria": "Loading works", "test_note": "n",
			"priority": 3, "requirements": []int{1}, "depends_on": []string{"E1"}}}}
}

func TestAutoStepsEpics(t *testing.T) {
	t.Run("T158: proposed epics go on by themselves", func(t *testing.T) {
		e := planningEnv(t)
		e.setSteps(store.StepApproveEpics)
		e.script(
			run{Usage: e.okUsage(), Output: twoEpics()},
			run{Usage: e.okUsage(), WaitFile: filepath.Join(e.home, "never"), Output: splitOut()},
		)
		stop := e.start(e.config())
		e.waitFor("two approved epics", 10*time.Second, func() bool {
			es := e.epics()
			return len(es) == 2 && es[0].State != store.EpicProposed && es[1].State != store.EpicProposed
		})
		stop()
		es := e.epics()
		var splits []store.Task
		for _, ep := range es {
			var mine []store.Task
			for _, tk := range e.tasksOfKind(store.KindSplit) {
				if tk.EpicID == ep.ID {
					mine = append(mine, tk)
				}
			}
			if len(mine) != 1 {
				t.Fatalf("epic E%d has %d split tasks", ep.Number, len(mine))
			}
			splits = append(splits, mine[0])
			evs, _ := e.st.EpicEvents(ep.ID)
			if len(evs) == 0 || evs[len(evs)-1].Who != store.SettingActor && evs[0].Who != store.SettingActor {
				t.Errorf("epic E%d events %+v", ep.Number, evs)
			}
			tevs, _ := e.st.TaskEvents(mine[0].ID)
			if len(tevs) == 0 || tevs[0].Who != store.SettingActor {
				t.Errorf("split of E%d events %+v", ep.Number, tevs)
			}
		}
		if splits[1].State != store.TaskWaiting {
			t.Fatalf("second split is %s, want waiting", splits[1].State)
		}
		if _, err := e.st.DB().Exec(`UPDATE epics SET state = 'done' WHERE id = ?`, es[0].ID); err != nil {
			t.Fatal(err)
		}
		if err := e.st.UpdateEpic(es[1].ID, store.EpicInput{Title: es[1].Title, Goal: es[1].Goal, Criteria: es[1].Criteria,
			TestNote: es[1].TestNote, Priority: es[1].Priority, Requirements: []int64{1}}, store.UserActor(1)); err != nil {
			t.Fatal(err)
		}
		tk, _ := e.st.Task(splits[1].ID)
		if tk.State != store.TaskReady {
			t.Fatalf("second split is %s once E1 is done, want ready", tk.State)
		}
	})

	t.Run("T159: not ticked means waiting", func(t *testing.T) {
		e := planningEnv(t)
		e.script(run{Usage: e.okUsage(), Output: planOut})
		e.start(e.config())
		e.waitFor("the epic", 5*time.Second, func() bool { return len(e.epics()) == 1 })
		if ep := e.epics()[0]; ep.State != store.EpicProposed {
			t.Fatalf("epic is %s", ep.State)
		}
		if n := len(e.tasksOfKind(store.KindSplit)); n != 0 {
			t.Fatalf("%d split tasks", n)
		}
	})

	t.Run("saving the same ticks again changes nothing", func(t *testing.T) {
		e := planningEnv(t)
		e.setSteps(store.StepApproveEpics)
		e.script(run{Usage: e.okUsage(), Output: planOut}, run{Usage: e.okUsage(), WaitFile: filepath.Join(e.home, "never"), Output: splitOut()})
		stop := e.start(e.config())
		e.waitFor("the approved epic", 10*time.Second, func() bool { es := e.epics(); return len(es) == 1 && es[0].State != store.EpicProposed })
		stop()
		before := len(e.tasksOfKind(store.KindSplit))
		evs, _ := e.st.EpicEvents(e.epics()[0].ID)
		e.setSteps(store.StepApproveEpics)
		after, _ := e.st.EpicEvents(e.epics()[0].ID)
		if len(e.tasksOfKind(store.KindSplit)) != before || len(after) != len(evs) {
			t.Fatal("saving again changed something")
		}
	})
}
