package worker_test

import (
	"strings"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/store"
)

// fixTasks are the epic's fix build tasks.
func (b *boxEnv) fixTasks(eid int64) []store.Task {
	b.t.Helper()
	var out []store.Task
	for _, tk := range b.allTasks() {
		if tk.Kind == store.KindBuild && tk.EpicID == eid && strings.HasPrefix(tk.Title, "Fix review findings") {
			out = append(out, tk)
		}
	}
	return out
}

// waitReviewsDone waits until n review tasks of the epic are done.
func (b *boxEnv) waitReviewsDone(eid int64, n int) {
	b.t.Helper()
	b.waitFor("review tasks to be done", 90*time.Second, func() bool {
		c := 0
		for _, tk := range b.allTasks() {
			if tk.Kind == store.KindReview && tk.EpicID == eid && tk.State == store.TaskDone {
				c++
			}
		}
		return c >= n
	})
}

func TestFixRoundsWorker(t *testing.T) {
	needSocket(t)
	build := run{Sh: commit("a.txt", "a", "add a"), Output: doneAnswer("test -f a.txt")}

	t.Run("T22: blocking findings become one build task", func(t *testing.T) {
		fa := finding("blocking", "first problem", "go test ./a", "FAIL-A-4711")
		fb := finding("blocking", "second problem", "go test ./b", "FAIL-B-4712")
		fm := finding("minor", "just a nit", "", "")
		b := newStandInEnv(t, build, run{Output: fullReview(fa, fb, fm)}, run{Sh: commit("fix.txt", "f", "fix"), Output: doneAnswer("test -f fix.txt")})
		eid, ids := b.epic("epic/e1-t22", "First")
		b.start(b.boxConfig())
		b.waitState(ids[0], 60*time.Second, store.TaskDone, store.TaskFailed)
		b.waitReviewsDone(eid, 1)
		fixes := b.fixTasks(eid)
		if len(fixes) != 1 {
			t.Fatalf("%d fix tasks, want 1\n%s", len(fixes), b.log.String())
		}
		for _, want := range []string{"first problem", "go test ./a", "FAIL-A-4711", "second problem", "go test ./b", "FAIL-B-4712"} {
			if !strings.Contains(fixes[0].Brief, want) {
				t.Errorf("the fix brief lacks %q:\n%s", want, fixes[0].Brief)
			}
		}
		if strings.Contains(fixes[0].Brief, "just a nit") {
			t.Errorf("the fix brief holds the minor finding:\n%s", fixes[0].Brief)
		}
		if e, _ := b.st.Epic(eid); e.State != store.EpicActive {
			t.Errorf("the epic is %s, want active", e.State)
		}
		// The worker claims the fix task, and its prompt shows the findings.
		b.waitState(fixes[0].ID, 60*time.Second, store.TaskDone, store.TaskFailed)
		calls := b.boxCalls()
		if len(calls) < 3 {
			t.Fatalf("%d Claude calls, want at least 3\n%s", len(calls), b.log.String())
		}
		p := calls[2].Stdin
		for _, want := range []string{"Review findings to fix", "first problem", "FAIL-A-4711", "second problem", "FAIL-B-4712", "finding_answers"} {
			if !strings.Contains(p, want) {
				t.Errorf("the fix prompt lacks %q", want)
			}
		}
		if strings.Contains(p, "just a nit") {
			t.Errorf("the fix prompt holds the minor finding")
		}
	})

	t.Run("T23: no blocking finding goes to the human", func(t *testing.T) {
		fm := finding("minor", "just a nit", "", "")
		b := newStandInEnv(t, build, run{Output: fullReview(fm)})
		eid, _, rt := b.buildAndReview("epic/e1-t23")
		if rt.State != store.TaskDone {
			t.Fatalf("review task is %s\n%s", rt.State, b.log.String())
		}
		if n := len(b.fixTasks(eid)); n != 0 {
			t.Errorf("%d fix tasks, want none", n)
		}
		if e, _ := b.st.Epic(eid); e.State != store.EpicReview {
			t.Errorf("the epic is %s, want review", e.State)
		}
	})

	t.Run("T35: the fix task's answer reaches the next review", func(t *testing.T) {
		fa := finding("blocking", "problem A", "run-a", "RESULT-A-1")
		fb := finding("blocking", "problem B", "run-b", "RESULT-B-2")
		fix := run{Sh: commit("fix.txt", "f", "fix"), Output: map[string]any{"outcome": "done", "summary": "fixed A", "test_command": "test -f fix.txt",
			"finding_answers": []map[string]any{{"finding": 2, "answer": "B is wrong: MARKER-ANSWER-9"}}}}
		r2 := fullReview()
		r2["review_verdicts"] = []map[string]any{{"finding": 1, "solved": true, "note": "ok"}, {"finding": 2, "solved": true, "note": "agreed"}}
		b := newStandInEnv(t, build, run{Output: fullReview(fa, fb)}, fix, run{Output: r2})
		eid, _ := b.epic("epic/e1-t35", "First")
		b.start(b.boxConfig())
		b.waitReviewsDone(eid, 2)
		calls := b.boxCalls()
		if len(calls) != 4 {
			t.Fatalf("%d Claude calls, want 4\n%s", len(calls), b.log.String())
		}
		p := calls[3].Stdin
		for _, want := range []string{"problem A", "RESULT-A-1", "problem B", "RESULT-B-2", "MARKER-ANSWER-9"} {
			if !strings.Contains(p, want) {
				t.Errorf("the round 2 prompt lacks %q:\n%s", want, p)
			}
		}
		if strings.Contains(p, "fixed A") {
			t.Errorf("the round 2 prompt holds the builder's summary")
		}
		rr, err := b.st.EpicReview(eid)
		if err != nil || rr.Round != 2 {
			t.Errorf("review: round %d, err %v", rr.Round, err)
		}
	})
}
