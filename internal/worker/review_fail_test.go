package worker_test

import (
	"strings"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/store"
)

func TestReviewFail(t *testing.T) {
	needSocket(t)

	t.Run("T30: a failed review goes to the human marked as not reviewed", func(t *testing.T) {
		b := newStandInEnv(t, run{Sh: commit("a.txt", "a", "add a"), Output: doneAnswer("test -f a.txt")},
			run{IsError: true, Subtype: "error_during_execution", Result: "REVIEWFAIL-4711 something broke"})
		if err := b.st.SetLimits(15, 1, 30); err != nil {
			t.Fatal(err)
		}
		eid, ids := b.epic("epic/e1-t30", "First")
		b.start(b.boxConfig())
		if bt := b.waitState(ids[0], 60*time.Second, store.TaskDone, store.TaskFailed); bt.State != store.TaskDone {
			t.Fatalf("build task is %s\n%s", bt.State, b.log.String())
		}
		rid := b.waitReviewTask(eid)
		if rt := b.waitState(rid, 60*time.Second, store.TaskFailed, store.TaskDone); rt.State != store.TaskFailed {
			t.Fatalf("review task is %s, want failed\n%s", rt.State, b.log.String())
		}
		b.waitFor("the epic to reach review", 60*time.Second, func() bool {
			e, _ := b.st.Epic(eid)
			return e.State == store.EpicReview
		})
		if n := len(b.runs(rid)); n != 1 {
			t.Errorf("%d review attempts, want 1", n)
		}
		if n := len(b.boxCalls()); n != 2 {
			t.Errorf("%d Claude calls, want 2 (build, review)\n%s", n, b.log.String())
		}
		rr, err := b.st.EpicReview(eid)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(rr.NotReviewed, "review failed: ") || !strings.Contains(rr.NotReviewed, "REVIEWFAIL-4711") {
			t.Errorf("not reviewed is %q", rr.NotReviewed)
		}
		w, err := b.st.EpicWork(eid)
		if err != nil {
			t.Fatal(err)
		}
		if err := b.st.AcceptEpic(eid, w.LastCommit, "user:1"); err != nil {
			t.Fatalf("accept: %v", err)
		}
		ts, err := b.st.Tasks(b.pid)
		if err != nil {
			t.Fatal(err)
		}
		merges := 0
		for _, tk := range ts {
			if tk.Kind == store.KindMerge && tk.EpicID == eid {
				merges++
			}
		}
		if merges != 1 {
			t.Errorf("%d merge tasks, want 1", merges)
		}
	})
}
