package web

import (
	"net/url"
	"strings"
	"testing"

	"github.com/aros-utveckling/factory-hub/internal/fakeworker"
	"github.com/aros-utveckling/factory-hub/internal/store"
)

func blocking(text string) fakeworker.ReviewFinding {
	return fakeworker.ReviewFinding{Severity: "blocking", Text: text, Proof: &fakeworker.ReviewProof{Command: "go test " + text, Result: "FAIL " + text}}
}

// builtActive finishes the epic's three build tasks.
func (s planSetup) builtActive(tag string) store.Epic {
	e, _ := s.activeEpic("Snake")
	for i := 0; i < 3; i++ {
		s.accepted(s.claimBuild(), done(tag+itoa(int64(i))))
	}
	return e
}

// fixTasks lists the epic's fix build tasks.
func (s planSetup) fixTasks(e store.Epic) []store.Task {
	var out []store.Task
	for _, t := range s.tasksOf(e.ID, store.KindBuild) {
		if strings.HasPrefix(t.Title, "Fix review findings") {
			out = append(out, t)
		}
	}
	return out
}

// Unnumbered hub tests for fix rounds (R6).
func TestFixRounds(t *testing.T) {
	t.Run("a blocking finding makes one fix task and keeps the epic active", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		e := s.builtActive("aa00")
		rep := fullReview()
		rep.ReviewFindings = []fakeworker.ReviewFinding{blocking("ONE"), {Severity: "minor", Text: "MINORTEXT"}, blocking("TWO")}
		s.accepted(s.claimReview(), rep)
		if got := s.epic(e.ID); got.State != store.EpicActive {
			t.Fatalf("epic %s", got.State)
		}
		fx := s.fixTasks(e)
		if len(fx) != 1 || fx[0].Title != "Fix review findings (round 1)" || fx[0].State != store.TaskReady || fx[0].Priority != 4 {
			t.Fatalf("fix tasks %+v", fx)
		}
		for _, w := range []string{"Finding 1: ONE", "go test ONE", "FAIL ONE", "Finding 3: TWO", "FAIL TWO"} {
			if !strings.Contains(fx[0].Brief, w) {
				t.Errorf("brief lacks %q", w)
			}
		}
		if strings.Contains(fx[0].Brief, "MINORTEXT") {
			t.Error("a minor finding is in the brief")
		}
		c := s.claimBuild()
		bp := buildPart(t, c)
		fs, _ := bp["review_findings"].([]any)
		if len(fs) != 2 || fs[1].(map[string]any)["number"].(float64) != 3 || fs[0].(map[string]any)["proof_result"] != "FAIL ONE" {
			t.Errorf("claim review_findings %v", bp["review_findings"])
		}
	})

	t.Run("only minor findings go to the human", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		e := s.builtActive("bb00")
		rep := fullReview()
		rep.ReviewFindings = []fakeworker.ReviewFinding{{Severity: "minor", Text: "nit"}, {Severity: "blocking", Text: "no proof"}}
		s.accepted(s.claimReview(), rep)
		if got := s.epic(e.ID); got.State != store.EpicReview || len(s.fixTasks(e)) != 0 {
			t.Fatalf("epic %s, %d fix tasks", got.State, len(s.fixTasks(e)))
		}
	})

	t.Run("answers, round 2 claim, verdicts and the limit", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		e := s.builtActive("cc00")
		rep := fullReview()
		rep.ReviewFindings = []fakeworker.ReviewFinding{blocking("A"), blocking("B")}
		s.accepted(s.claimReview(), rep)

		c := s.claimBuild()
		bad := done("cc10")
		for name, ans := range map[string][]fakeworker.FindingAnswer{
			"other": {{Finding: 7, Answer: "x"}}, "empty": {{Finding: 1, Answer: " "}}, "twice": {{Finding: 1, Answer: "x"}, {Finding: 1, Answer: "y"}},
		} {
			bad.FindingAnswers = ans
			if r := s.refused(c, bad); !strings.Contains(string(r.Body), "finding_answers") {
				t.Errorf("%s: reason %s", name, r.Body)
			}
		}
		ok := done("cc11")
		ok.FindingAnswers = []fakeworker.FindingAnswer{{Finding: 2, Answer: "MARKER B is wrong"}}
		s.accepted(c, ok)

		c = s.claimReview()
		rv := decode(t, c.Review)
		if rv["round"].(float64) != 2 {
			t.Fatalf("round %v", rv["round"])
		}
		if ef := rv["earlier_findings"].([]any); len(ef) != 2 || ef[1].(map[string]any)["proof_result"] != "FAIL B" {
			t.Errorf("earlier_findings %v", ef)
		}
		if fa := rv["fix_answers"].([]any); len(fa) != 1 || !strings.Contains(fa[0].(map[string]any)["answer"].(string), "MARKER") {
			t.Errorf("fix_answers %v", fa)
		}
		two := fullReview()
		two.ReviewFindings = []fakeworker.ReviewFinding{blocking("C")}
		two.ReviewVerdicts = []fakeworker.ReviewVerdict{{Finding: 1, Solved: true, Note: "ok"}}
		if r := s.refused(c, two); !strings.Contains(string(r.Body), "no verdict for blocking finding 2") {
			t.Errorf("reason %s", r.Body)
		}
		two.ReviewVerdicts = append(two.ReviewVerdicts, fakeworker.ReviewVerdict{Finding: 2, Solved: false, Note: "still"})
		s.accepted(c, two)
		if got := s.epic(e.ID); got.State != store.EpicReview || len(s.fixTasks(e)) != 1 {
			t.Fatalf("epic %s, %d fix tasks", got.State, len(s.fixTasks(e)))
		}
		rr, err := s.st.EpicReview(e.ID)
		if err != nil || rr.Round != 2 || len(rr.Fixed) != 1 || rr.Fixed[0].Text != "A" || rr.Fixed[0].Note != "ok" || len(rr.Left) != 2 || rr.Left[0].Text != "B" || rr.Left[1].Text != "C" {
			t.Fatalf("review %+v %v", rr, err)
		}

		// A send back restarts the rounds.
		s.mustPost("/epics/"+itoa(e.ID)+"/send-back", url.Values{"feedback": {"again"}})
		cycle := s.epic(e.ID).Cycle
		if _, err := s.st.DB().Exec(`UPDATE epics SET state = 'active' WHERE id = ?`, e.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := s.st.DB().Exec(`UPDATE tasks SET state = 'cancelled' WHERE epic_id = ? AND kind IN ('split', 'check') AND cycle = ?`, e.ID, cycle); err != nil {
			t.Fatal(err)
		}
		nb := s.addBuildTask(e, "Again")
		if _, err := s.st.DB().Exec(`UPDATE tasks SET cycle = ? WHERE id = ?`, cycle, nb.ID); err != nil {
			t.Fatal(err)
		}
		s.accepted(s.claimBuild(), done("cc20"))
		var last store.Task
		for _, rt := range s.tasksOf(e.ID, store.KindReview) {
			if rt.ID > last.ID {
				last = rt
			}
		}
		if last.Round != 1 || last.Cycle != cycle {
			t.Fatalf("review task %+v", last)
		}
		again := fullReview()
		again.ReviewFindings = []fakeworker.ReviewFinding{blocking("D")}
		s.accepted(s.claimReview(), again)
		if got := s.epic(e.ID); got.State != store.EpicActive || len(s.fixTasks(e)) != 2 {
			t.Fatalf("epic %s, %d fix tasks", got.State, len(s.fixTasks(e)))
		}
	})

	t.Run("round 1 report with verdicts and other builds with answers are refused", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		s.builtActive("dd00")
		rep := fullReview()
		rep.ReviewVerdicts = []fakeworker.ReviewVerdict{{Finding: 1, Solved: true}}
		c := s.claimReview()
		if r := s.refused(c, rep); !strings.Contains(string(r.Body), "review_verdicts") {
			t.Errorf("reason %s", r.Body)
		}
		s2 := newPlanSetup(t, 0)
		s2.activeEpic("Snake")
		b := done("dd10")
		b.FindingAnswers = []fakeworker.FindingAnswer{{Finding: 1, Answer: "x"}}
		if r := s2.refused(s2.claimBuild(), b); !strings.Contains(string(r.Body), "finding_answers") {
			t.Errorf("reason %s", r.Body)
		}
	})
}
