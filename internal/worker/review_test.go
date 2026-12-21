package worker_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/store"
	"github.com/aros-utveckling/factory-hub/internal/worker"
)

// fullReview is a fake Claude review answer that says something in every
// area and has no findings.
func fullReview(findings ...map[string]any) map[string]any {
	if findings == nil {
		findings = []map[string]any{}
	}
	return map[string]any{"summary": "reviewed", "findings": findings, "tried": map[string]string{
		"untested_cases": "odd inputs", "false_passes": "a failing run", "weakened_tests": "read the test diffs",
		"broken_rules": "read reqs/", "outside_changes": "read the diff against base", "upgrade": "an old database"}}
}

// reviewTask is the epic's review task.
func (b *boxEnv) reviewTask(eid int64) store.Task {
	b.t.Helper()
	ts, err := b.st.Tasks(b.pid)
	if err != nil {
		b.t.Fatal(err)
	}
	for _, t := range ts {
		if t.Kind == store.KindReview && t.EpicID == eid {
			return t
		}
	}
	b.t.Fatal("the epic has no review task")
	return store.Task{}
}

// buildAndReview builds the epic's one task and waits until the review
// is in and the epic is in the human's review.
func (b *boxEnv) buildAndReview(branch string) (int64, []int64, store.Task) {
	b.t.Helper()
	eid, ids := b.epic(branch, "First")
	b.start(b.boxConfig())
	b.waitState(ids[0], 60*time.Second, store.TaskDone, store.TaskFailed)
	b.waitFor("the epic to reach review", 60*time.Second, func() bool {
		e, _ := b.st.Epic(eid)
		return e.State == store.EpicReview
	})
	return eid, ids, b.reviewTask(eid)
}

func hasArg(args []string, a string) bool { return slices.Contains(args, a) }

func TestReviewRun(t *testing.T) {
	needSocket(t)

	t.Run("T16: the reviewer is a new session", func(t *testing.T) {
		b := newStandInEnv(t, run{Sh: commit("a.txt", "a", "add a"), Output: doneAnswer("test -f a.txt")}, run{Output: fullReview()})
		_, _, rt := b.buildAndReview("epic/e1-t16")
		if rt.State != store.TaskDone {
			t.Fatalf("review task is %s\n%s", rt.State, b.log.String())
		}
		calls := b.boxCalls()
		if len(calls) != 2 {
			t.Fatalf("%d Claude calls, want 2 (build, review)\n%s", len(calls), b.log.String())
		}
		build, review := calls[0], calls[1]
		if hasArg(review.Args, "--resume") || hasArg(review.Args, "--continue") || hasArg(review.Args, "-c") || hasArg(review.Args, "-r") {
			t.Errorf("the review resumed a session: %v", review.Args)
		}
		id := review.arg("--session-id")
		if id == "" || id == build.arg("--session-id") {
			t.Errorf("review session %q, build session %q: want a new one", id, build.arg("--session-id"))
		}
	})

	t.Run("T31: the reviewer runs with opus", func(t *testing.T) {
		b := newStandInEnv(t, run{Sh: commit("a.txt", "a", "add a"), Output: doneAnswer("test -f a.txt")}, run{Output: fullReview()})
		eid, ids := b.epic("epic/e1-t31", "First")
		b.start(b.boxConfig(worker.EnvModel, "haiku"))
		b.waitState(ids[0], 60*time.Second, store.TaskDone, store.TaskFailed)
		b.waitState(b.waitReviewTask(eid), 60*time.Second, store.TaskDone, store.TaskFailed)
		calls := b.boxCalls()
		if len(calls) != 2 {
			t.Fatalf("%d Claude calls, want 2\n%s", len(calls), b.log.String())
		}
		if got := calls[0].arg("--model"); got != "haiku" {
			t.Errorf("the build used model %q, want haiku", got)
		}
		if got := calls[1].arg("--model"); got != "opus" {
			t.Errorf("the review used model %q, want opus", got)
		}
		if strings.Contains(strings.Join(calls[1].Args, " "), "haiku") {
			t.Errorf("haiku is in the review's args: %v", calls[1].Args)
		}
	})

	t.Run("T19: the prompt names every area", func(t *testing.T) {
		b := newStandInEnv(t, run{Sh: commit("a.txt", "a", "add a"), Output: doneAnswer("test -f a.txt")}, run{Output: fullReview()})
		_, _, rt := b.buildAndReview("epic/e1-t19")
		if rt.State != store.TaskDone {
			t.Fatalf("review task is %s\n%s", rt.State, b.log.String())
		}
		prompt := b.boxCalls()[1].Stdin
		for _, area := range []string{"cases the tests don't cover", "results that say pass when they shouldn't", "weakened tests",
			"broken rules from reqs/", "changes outside the epic", "upgrading from the previous version"} {
			if !strings.Contains(strings.ToLower(prompt), area) {
				t.Errorf("the prompt lacks the area %q", area)
			}
		}
	})

	t.Run("T17: commits and files from a review are thrown away", func(t *testing.T) {
		b := newStandInEnv(t, run{Sh: commit("a.txt", "a", "add a"), Output: doneAnswer("test -f a.txt")},
			run{Sh: "printf changed >> README.md && printf new > extra.txt && git add -A && git commit -qm 'review edit' && printf more > loose.txt", Output: fullReview()})
		eid, ids := b.epic("epic/e1-t17", "First")
		b.start(b.boxConfig())
		b.waitState(ids[0], 60*time.Second, store.TaskDone, store.TaskFailed)
		b.waitFor("the build's rescue branch to go", 20*time.Second, func() bool { return b.branchTip("factory/t"+itoa(ids[0])) == "" })
		epicTip := b.branchTip("epic/e1-t17")
		base := b.branchTip("main")
		rid := b.waitReviewTask(eid)
		rt := b.waitState(rid, 60*time.Second, store.TaskDone, store.TaskFailed)
		if rt.State != store.TaskDone {
			t.Fatalf("review task is %s\n%s", rt.State, b.log.String())
		}
		if got := b.branchTip("epic/e1-t17"); got != epicTip {
			t.Errorf("the epic branch moved from %s to %s", epicTip, got)
		}
		if got := b.branchTip("main"); got != base {
			t.Errorf("the base branch moved from %s to %s", base, got)
		}
		time.Sleep(time.Second) // a late rescue push would show by now
		if tip := b.branchTip("factory/t" + itoa(rid)); tip != "" {
			t.Errorf("a rescue branch exists for the review: %s", tip)
		}
		if rr, err := b.st.EpicReview(eid); err != nil || rr.Tried == nil {
			t.Errorf("the hub has no review report: %+v %v", rr, err)
		}
	})
}

// waitReviewTask waits for the epic's review task to exist and returns its id.
func (b *boxEnv) waitReviewTask(eid int64) int64 {
	b.t.Helper()
	var id int64
	b.waitFor("the review task", 60*time.Second, func() bool {
		ts, _ := b.st.Tasks(b.pid)
		for _, t := range ts {
			if t.Kind == store.KindReview && t.EpicID == eid {
				id = t.ID
				return true
			}
		}
		return false
	})
	return id
}
