package worker_test

import (
	"strings"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/store"
)

// round2Review is a round 2 review answer with these verdicts.
func round2Review(vs []map[string]any, findings ...map[string]any) map[string]any {
	r := fullReview(findings...)
	r["review_verdicts"] = vs
	return r
}

func nums(fs []store.ReviewFinding) []string {
	var out []string
	for _, f := range fs {
		out = append(out, f.Text)
	}
	return out
}

func TestFixRoundsTwo(t *testing.T) {
	needSocket(t)
	build := run{Sh: commit("a.txt", "a", "add a"), Output: doneAnswer("test -f a.txt")}
	fix := run{Sh: commit("fix.txt", "f", "fix"), Output: doneAnswer("test -f fix.txt")}

	t.Run("T24: after two rounds it comes to the human anyway", func(t *testing.T) {
		fa := finding("blocking", "problem A", "run-a", "RESULT-A-1")
		fb := finding("blocking", "problem B still", "run-b", "RESULT-B-2")
		r2 := round2Review([]map[string]any{{"finding": 1, "solved": false, "note": "still broken"}}, fb)
		b := newStandInEnv(t, build, run{Output: fullReview(fa)}, fix, run{Output: r2})
		eid, _ := b.epic("epic/e1-t24", "First")
		b.start(b.boxConfig())
		b.waitReviewsDone(eid, 2)
		b.waitFor("the epic to reach review", 60*time.Second, func() bool {
			e, _ := b.st.Epic(eid)
			return e.State == store.EpicReview
		})
		calls := b.boxCalls()
		if len(calls) != 4 {
			t.Fatalf("%d Claude calls, want 4\n%s", len(calls), b.log.String())
		}
		for _, want := range []string{"problem A", "run-a", "RESULT-A-1"} {
			if !strings.Contains(calls[3].Stdin, want) {
				t.Errorf("the round 2 claim lacks %q", want)
			}
		}
		if n := len(b.fixTasks(eid)); n != 1 {
			t.Errorf("%d fix tasks, want 1 (none after round 2)", n)
		}
		rr, err := b.st.EpicReview(eid)
		if err != nil || rr.Round != 2 {
			t.Fatalf("review: round %d, err %v", rr.Round, err)
		}
		left := nums(rr.Left)
		if len(left) != 2 || left[0] != "problem A" || left[1] != "problem B still" {
			t.Errorf("left = %v, want problem A and problem B still", left)
		}
	})

	t.Run("T25: send back restarts the rounds", func(t *testing.T) {
		fa := finding("blocking", "problem A", "run-a", "RESULT-A-1")
		fb := finding("blocking", "problem B", "run-b", "RESULT-B-2")
		fc := finding("blocking", "problem C", "run-c", "RESULT-C-3")
		r2 := round2Review([]map[string]any{{"finding": 1, "solved": false, "note": "no"}}, fb)
		build3 := run{Sh: commit("c.txt", "c", "add c"), Output: doneAnswer("test -f c.txt")}
		b := newStandInEnv(t, build, run{Output: fullReview(fa)}, fix, run{Output: r2}, build3, run{Output: fullReview(fc)}, fix)
		eid, _ := b.epic("epic/e1-t25", "First")
		b.start(b.boxConfig())
		b.waitReviewsDone(eid, 2)
		b.waitFor("the epic to reach review", 60*time.Second, func() bool {
			e, _ := b.st.Epic(eid)
			return e.State == store.EpicReview
		})
		if n := len(b.fixTasks(eid)); n != 1 {
			t.Fatalf("%d fix tasks after two rounds, want 1", n)
		}
		// The new split task would be claimed at once: keep it out, as the
		// test inserts the new build task itself.
		if _, err := b.st.ExecLocked(`CREATE TRIGGER t25_no_split AFTER UPDATE ON tasks WHEN NEW.kind = 'split' AND NEW.state <> 'cancelled'
			BEGIN UPDATE tasks SET state = 'cancelled' WHERE id = NEW.id; END`); err != nil {
			t.Fatal(err)
		}
		if _, err := b.st.ExecLocked(`CREATE TRIGGER t25_no_split_ins AFTER INSERT ON tasks WHEN NEW.kind = 'split' AND NEW.state <> 'cancelled'
			BEGIN UPDATE tasks SET state = 'cancelled' WHERE id = NEW.id; END`); err != nil {
			t.Fatal(err)
		}
		if err := b.st.SendBackEpic(eid, "do it again", "user:1"); err != nil {
			t.Fatal(err)
		}
		if _, err := b.st.ExecLocked(`UPDATE epics SET state = 'active' WHERE id = ?`, eid); err != nil {
			t.Fatal(err)
		}
		b.addTask(eid, "Again")
		b.waitFor("a new fix task", 90*time.Second, func() bool { return len(b.fixTasks(eid)) == 2 })
		if e, _ := b.st.Epic(eid); e.State != store.EpicActive {
			t.Errorf("the epic is %s, want active", e.State)
		}
		// The list's order is not the creation order: find the new one.
		found := false
		for _, f := range b.fixTasks(eid) {
			if strings.Contains(f.Brief, "problem C") && strings.Contains(f.Brief, "RESULT-C-3") {
				found = true
			}
		}
		if !found {
			t.Errorf("no fix brief holds the new finding")
		}
	})

	t.Run("T29: what was fixed and what is left", func(t *testing.T) {
		fa := finding("blocking", "problem A", "run-a", "RESULT-A-1")
		fb := finding("blocking", "problem B", "run-b", "RESULT-B-2")
		r2 := round2Review([]map[string]any{
			{"finding": 1, "solved": true, "note": "A is gone"},
			{"finding": 2, "solved": false, "note": "B remains"},
		})
		b := newStandInEnv(t, build, run{Output: fullReview(fa, fb)}, fix, run{Output: r2})
		eid, _ := b.epic("epic/e1-t29", "First")
		b.start(b.boxConfig())
		b.waitReviewsDone(eid, 2)
		b.waitFor("the epic to reach review", 60*time.Second, func() bool {
			e, _ := b.st.Epic(eid)
			return e.State == store.EpicReview
		})
		// What the review page lists under fixed and left is this report.
		rr, err := b.st.EpicReview(eid)
		if err != nil {
			t.Fatal(err)
		}
		if f := nums(rr.Fixed); len(f) != 1 || f[0] != "problem A" {
			t.Errorf("fixed = %v, want problem A", f)
		}
		if l := nums(rr.Left); len(l) != 1 || l[0] != "problem B" {
			t.Errorf("left = %v, want problem B", l)
		}
		if len(rr.Fixed) == 1 && rr.Fixed[0].Note != "A is gone" {
			t.Errorf("fixed note %q", rr.Fixed[0].Note)
		}
		if len(rr.Left) == 1 && rr.Left[0].Note != "B remains" {
			t.Errorf("left note %q", rr.Left[0].Note)
		}
	})
}
