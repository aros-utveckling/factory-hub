package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/aros-utveckling/factory-hub/internal/fakeworker"
	"github.com/aros-utveckling/factory-hub/internal/store"
)

// claimBuild claims with build among the kinds and wants a build task.
func (s planSetup) claimBuild() *fakeworker.Claim {
	s.t.Helper()
	c, r, err := s.wk.ClaimKinds(0, buildKinds, "", "")
	if err != nil || c == nil || c.Kind != "build" {
		s.t.Fatalf("build claim: %+v %v %v", c, r, err)
	}
	return c
}

// buildPart decodes a build claim's content.
func buildPart(t *testing.T, c *fakeworker.Claim) map[string]any { return decode(t, c.Build) }

func done(commit string) fakeworker.Report {
	return fakeworker.Report{Outcome: "success", Summary: "built", Commit: commit}
}

// A3: a build report may change its task's brief only with a reason, and
// the old text stays readable.
func TestA3_BriefChangeNeedsReason(t *testing.T) {
	s := newPlanSetup(t, 0)
	s.activeEpic("Snake")
	c := s.claimBuild()
	rep := done("abc123")
	rep.TaskChange = &fakeworker.TaskChange{Brief: "Make it run, with a score", Criteria: "It starts"}
	s.refused(c, rep)
	rep.TaskChange.Reason = "the comment asked for a score"
	s.accepted(c, rep)
	page := s.get("/tasks/" + itoa(c.TaskID)).Body.String()
	for _, want := range []string{"Make it run, with a score", "Make it run", "the comment asked for a score"} {
		if !strings.Contains(page, want) {
			t.Errorf("task page lacks %q", want)
		}
	}
	if s.task(c.TaskID).Brief != "Make it run, with a score" {
		t.Error("the brief did not change")
	}
}

// A15: a build success without a commit, and a failure without a summary,
// are refused.
func TestA15_BuildSuccessNeedsCommit(t *testing.T) {
	s := newPlanSetup(t, 0)
	s.activeEpic("Snake")
	c := s.claimBuild()
	s.refused(c, fakeworker.Report{Outcome: "success", Summary: "built"})
	s.refused(c, fakeworker.Report{Outcome: "failure"})
	s.accepted(c, done("abc123"))
}

// A16 (build part): a skip with a reason ends the lease and the task is
// skipped. The merge part waits for slice 3B.
func TestA16_SkipEndsLease(t *testing.T) {
	s := newPlanSetup(t, 0)
	s.activeEpic("Snake")
	c := s.claimBuild()
	s.accepted(c, fakeworker.Report{Outcome: "success", Summary: "not needed", SkipReason: "the skeleton exists already"})
	if st := s.task(c.TaskID).State; st != store.TaskSkipped {
		t.Fatalf("task is %s, want skipped", st)
	}
	if r, _ := s.wk.Renew(c.RunID); r.Status != http.StatusConflict {
		t.Errorf("renewal after the skip: %d, want 409", r.Status)
	}
}

// A28: pausing an epic leaves the running task alone, but nothing else
// in it can be claimed until it is resumed.
func TestA28_PauseStopsNewClaims(t *testing.T) {
	s := newPlanSetup(t, 0)
	e, _ := s.activeEpic("Snake")
	c := s.claimBuild()
	s.mustPost("/epics/"+itoa(e.ID)+"/pause", nil)
	if r, _ := s.wk.Renew(c.RunID); r.Status != http.StatusOK {
		t.Fatalf("renew in a paused epic: %d", r.Status)
	}
	s.accepted(c, done("abc123"))
	if c2, _, _ := s.wk.ClaimKinds(0, buildKinds, "", ""); c2 != nil {
		t.Fatalf("got %s task %d from a paused epic", c2.Kind, c2.TaskID)
	}
	s.mustPost("/epics/"+itoa(e.ID)+"/resume", nil)
	s.claimBuild()
}

// A29: an epic gets its review once all its build tasks are finished, then
// goes to the human; one
// with a failed task stays active.
func TestA29_EpicToReviewWhenFinished(t *testing.T) {
	s := newPlanSetup(t, 0)
	e, tasks := s.activeEpic("Snake")
	// Two tasks finished already: one skipped, one done.
	s.setState(states2id(tasks, "Saving"), store.TaskSkipped)
	s.setState(states2id(tasks, "Menu"), store.TaskDone)
	f, ftasks := s.activeEpic("Other")
	s.setState(states2id(ftasks, "Saving"), store.TaskFailed)
	s.setState(states2id(ftasks, "Menu"), store.TaskDone)

	c := s.claimBuild()
	if c.TaskID != states2id(tasks, "Skeleton") {
		t.Fatalf("claimed task %d", c.TaskID)
	}
	s.accepted(c, done("abc123"))
	if st := s.epic(e.ID).State; st != store.EpicActive || len(s.tasksOf(e.ID, store.KindReview)) != 1 {
		t.Errorf("first epic is %s, want active with its review task", st)
	}
	s.finishReview(e)
	c = s.claimBuild()
	s.accepted(c, done("def456"))
	if st := s.epic(f.ID).State; st != store.EpicActive {
		t.Errorf("second epic is %s, want active", st)
	}
}

// A31: a build report adds tasks; tasks that depend on the reporter wait
// for them too. A new task without a brief refuses the whole report.
func TestA31_ReportAddsTasks(t *testing.T) {
	s := newPlanSetup(t, 0)
	e, tasks := s.activeEpic("Snake")
	c := s.claimBuild() // Skeleton; Saving and Menu depend on it
	bad := fakeworker.Report{Outcome: "success", Summary: "x", SkipReason: "split up",
		NewTasks: []fakeworker.NewTask{{DraftTask: fakeworker.DraftTask{Key: "N1", Title: "Grid", Criteria: "grid shows", Priority: 3}}}}
	s.refused(c, bad)
	if n := len(s.tasksOf(e.ID, "build")); n != 3 {
		t.Fatalf("the refused report added tasks: %d", n)
	}
	rep := fakeworker.Report{Outcome: "success", Summary: "split it", SkipReason: "too big; split into two",
		NewTasks: []fakeworker.NewTask{
			{DraftTask: fakeworker.DraftTask{Key: "N1", Title: "Grid", Brief: "Draw the grid", Criteria: "grid shows", Priority: 3}},
			{DraftTask: fakeworker.DraftTask{Key: "N2", Title: "Loop", Brief: "Tick", Criteria: "it ticks", Priority: 3, DependsOn: []string{"N1"}}}}}
	r, err := s.wk.Report(c.RunID, rep)
	if err != nil || r.Status != http.StatusOK {
		t.Fatalf("report: %v %v", r, err)
	}
	var ans struct {
		NewTasks map[string]int64 `json:"new_task_ids"`
	}
	r.Decode(&ans)
	saving := states2id(tasks, "Saving")
	for _, key := range []string{"N1", "N2"} {
		if st := s.task(saving).State; st != store.TaskWaiting {
			t.Fatalf("Saving is %s before %s is done, want waiting", st, key)
		}
		c := s.claimBuild()
		if c.TaskID != ans.NewTasks[key] {
			t.Fatalf("claimed %d, want %s (%d)", c.TaskID, key, ans.NewTasks[key])
		}
		s.accepted(c, done("c-"+key))
	}
	if st := s.task(saving).State; st != store.TaskReady {
		t.Errorf("Saving is %s after both new tasks, want ready", st)
	}
	detail, _ := s.st.TaskDetail(saving)
	deps := map[int64]bool{}
	for _, d := range detail.DependsOn {
		deps[d.ID] = true
	}
	if !deps[ans.NewTasks["N1"]] || !deps[ans.NewTasks["N2"]] || !deps[c.TaskID] {
		t.Errorf("Saving depends on %v, want the reporter and both new tasks", deps)
	}
}

// A34 (build part): a build claim holds all that TQ-34 lists for it.
func TestA34_BuildClaimContent(t *testing.T) {
	s := newPlanSetup(t, 0)
	_, tasks := s.activeEpic("Snake")
	skeleton := states2id(tasks, "Skeleton")
	saving := states2id(tasks, "Saving")
	// The dependency was skipped with a reason; the task failed once and
	// has a comment.
	c := s.claimBuild()
	s.accepted(c, fakeworker.Report{Outcome: "success", Summary: "skipped skeleton", SkipReason: "already there"})
	if _, err := s.st.AddComment(saving, "Keep saves small.", "user:1"); err != nil {
		t.Fatal(err)
	}
	c = s.claimBuild()
	if c.TaskID != saving && c.TaskID != states2id(tasks, "Menu") {
		t.Fatalf("claimed %d", c.TaskID)
	}
	if c.TaskID != saving {
		s.accepted(c, done("aaa"))
		c = s.claimBuild()
	}
	s.accepted(c, fakeworker.Report{Outcome: "failure", Summary: "tests broke"})
	c = s.claimBuild()
	b := buildPart(t, c)
	if len(c.EarlierRuns) != 1 || c.EarlierRuns[0].Summary != "tests broke" {
		t.Errorf("earlier runs: %+v", c.EarlierRuns)
	}
	epic := b["epic"].(map[string]any)
	if epic["branch"] == "" || b["approach"] != "Small Go program." || b["brief"] != "Save state" || b["criteria"] != "State survives" {
		t.Errorf("claim: %v", b)
	}
	if reqs := b["requirements"].([]any); len(reqs) != 1 || len(reqs[0].(map[string]any)["versions"].([]any)[0].(map[string]any)["tests"].([]any)) != 1 {
		t.Errorf("requirements: %v", b["requirements"])
	}
	cs := b["comments"].([]any)
	if len(cs) != 1 || cs[0].(map[string]any)["text"] != "Keep saves small." {
		t.Errorf("comments: %v", cs)
	}
	deps := b["dependencies"].([]any)
	if len(deps) != 1 || deps[0].(map[string]any)["task_id"].(float64) != float64(skeleton) ||
		deps[0].(map[string]any)["skip_reasons"].([]any)[0] != "already there" ||
		deps[0].(map[string]any)["summaries"].([]any)[0] != "skipped skeleton" {
		t.Errorf("dependencies: %v", deps)
	}
}

// A46: a claim returns the comments so far; a renewal returns the ones
// added since.
func TestA46_RenewalBringsNewComments(t *testing.T) {
	s := newPlanSetup(t, 0)
	_, tasks := s.activeEpic("Snake")
	skeleton := states2id(tasks, "Skeleton")
	s.st.AddComment(skeleton, "First.", "user:1")
	c := s.claimBuild()
	if cs := buildPart(t, c)["comments"].([]any); len(cs) != 1 {
		t.Fatalf("claim comments: %v", cs)
	}
	s.mustPost("/tasks/"+itoa(skeleton)+"/comments", url.Values{"body": {"Second."}})
	r, _ := s.wk.Renew(c.RunID)
	var rn struct {
		Comments []struct {
			Text string `json:"text"`
		} `json:"comments"`
	}
	r.Decode(&rn)
	if len(rn.Comments) != 1 || rn.Comments[0].Text != "Second." {
		t.Fatalf("renewal comments: %s", r.Body)
	}
	r, _ = s.wk.Renew(c.RunID)
	r.Decode(&rn)
	if len(rn.Comments) != 0 {
		t.Errorf("a second renewal repeats comments: %s", r.Body)
	}
}

// A47: a report that leaves out a comment it has not got is refused and
// returns it; answering both is accepted and the answers show.
func TestA47_ReportMustAnswerComments(t *testing.T) {
	s := newPlanSetup(t, 0)
	_, tasks := s.activeEpic("Snake")
	skeleton := states2id(tasks, "Skeleton")
	first, _ := s.st.AddComment(skeleton, "Use plain scripts.", "user:1")
	c := s.claimBuild()
	second, _ := s.st.AddComment(skeleton, "Add a README line.", "user:1")
	rep := done("abc123")
	rep.CommentAnswers = []fakeworker.CommentAnswer{{Comment: first, Answer: "Done: no modules."}}
	r := s.refused(c, rep)
	var refusal struct {
		Comments []struct {
			ID int64 `json:"id"`
		} `json:"comments"`
	}
	json.Unmarshal(r.Body, &refusal)
	if len(refusal.Comments) != 1 || refusal.Comments[0].ID != second {
		t.Fatalf("refusal comments: %s", r.Body)
	}
	rep.CommentAnswers = append(rep.CommentAnswers, fakeworker.CommentAnswer{Comment: second, Answer: "Added it."})
	s.accepted(c, rep)
	page := s.get("/tasks/" + itoa(skeleton)).Body.String()
	for _, want := range []string{"Done: no modules.", "Added it."} {
		if !strings.Contains(page, want) {
			t.Errorf("task page lacks the answer %q", want)
		}
	}
}

// A48: a skip needs a reason, which the task page then shows.
func TestA48_SkipNeedsReason(t *testing.T) {
	s := newPlanSetup(t, 0)
	_, tasks := s.activeEpic("Snake")
	skeleton := states2id(tasks, "Skeleton")
	cid, _ := s.st.AddComment(skeleton, "not needed", "user:1")
	c := s.claimBuild()
	s.refused(c, fakeworker.Report{Outcome: "success", Summary: "skip", SkipReason: "  ",
		CommentAnswers: []fakeworker.CommentAnswer{{Comment: cid, Answer: "Skipping."}}})
	s.accepted(c, fakeworker.Report{Outcome: "success", Summary: "skip", SkipReason: "the human said it is not needed",
		CommentAnswers: []fakeworker.CommentAnswer{{Comment: cid, Answer: "Skipping."}}})
	if st := s.task(skeleton).State; st != store.TaskSkipped {
		t.Fatalf("task is %s", st)
	}
	if !strings.Contains(s.get("/tasks/"+itoa(skeleton)).Body.String(), "the human said it is not needed") {
		t.Error("task page lacks the skip reason")
	}
}

// A56 (build part): a build claim tells the worker to run only the tests
// that concern its change.
func TestA56_BuildClaimLimitsTests(t *testing.T) {
	s := newPlanSetup(t, 0)
	s.activeEpic("Snake")
	b := buildPart(t, s.claimBuild())
	if b["instruction"] != store.TestScope {
		t.Errorf("instruction: %v", b["instruction"])
	}
}

// B27 (build part): a build report sets the test command; the project
// page shows it with who and when.
func TestB27_BuildReportSetsTestCommand(t *testing.T) {
	s := newPlanSetup(t, 0)
	s.activeEpic("Snake")
	c := s.claimBuild()
	cmd := "npm test"
	rep := done("abc123")
	rep.TestCommand = &cmd
	s.accepted(c, rep)
	page := s.get("/projects/" + itoa(s.pid) + "/edit").Body.String()
	if !strings.Contains(page, "<code>npm test</code>") || !strings.Contains(page, "worker W") {
		t.Errorf("Edit project lacks the command or who set it")
	}
	if c2 := s.claimBuild(); buildPart(t, c2)["test_command"] != "npm test" {
		t.Error("the next build claim lacks the test command")
	}
}

// A37 (review part): an epic in review shows its goal, criteria,
// requirements, branch, last commit, every task's outcome and summary,
// skip reasons and comments with answers, next to send back.
func TestA37_ReviewEpicPage(t *testing.T) {
	s := newPlanSetup(t, 0)
	e, tasks := s.activeEpic("Snake")
	saving := states2id(tasks, "Saving")
	cid, _ := s.st.AddComment(saving, "Keep saves small.", "user:1")
	c := s.claimBuild()
	s.accepted(c, done("aaa111"))
	for i := 0; i < 2; i++ {
		c = s.claimBuild()
		rep := done("bbb222")
		if c.TaskID == saving {
			rep = fakeworker.Report{Outcome: "success", Summary: "saves were there already", SkipReason: "D1 made saving too",
				CommentAnswers: []fakeworker.CommentAnswer{{Comment: cid, Answer: "They are 1 KB."}}}
		} else {
			rep.Summary = "menu added"
			rep.Commit = "ccc333"
		}
		s.accepted(c, rep)
	}
	s.finishReview(e)
	e = s.epic(e.ID)
	if e.State != store.EpicReview {
		t.Fatalf("epic is %s, want review", e.State)
	}
	page := s.get("/epics/" + itoa(e.ID)).Body.String()
	for _, want := range []string{"Ready for your review", e.Goal, e.Criteria, "R1", e.Branch, "ccc333",
		"built", "menu added", "saves were there already", "D1 made saving too", "Keep saves small.", "They are 1 KB."} {
		if !strings.Contains(page, want) {
			t.Errorf("review page lacks %q", want)
		}
	}
	if home := s.get("/").Body.String(); !strings.Contains(home, "/epics/"+itoa(e.ID)) || !strings.Contains(home, "built: accept or send back") {
		t.Error("the epic in review is not in Needs you")
	}
	if !strings.Contains(page, "/epics/"+itoa(e.ID)+"/send-back") {
		t.Error("review page offers no send back")
	}
}

// A59: when two build tasks each set how to try the epic, only the newest
// text is shown.
func TestA59_NewestTryStepsShown(t *testing.T) {
	s := newPlanSetup(t, 0)
	e, _ := s.activeEpic("Snake")
	c := s.claimBuild()
	rep := done("aaa")
	rep.TrySteps = "Open index.html in a browser."
	s.accepted(c, rep)
	s.clk.Advance(1e9)
	c = s.claimBuild()
	rep = done("bbb")
	rep.TrySteps = "Open index.html and press Start."
	s.accepted(c, rep)
	page := s.get("/epics/" + itoa(e.ID)).Body.String()
	if !strings.Contains(page, "Open index.html and press Start.") || strings.Contains(page, "Open index.html in a browser.") {
		t.Errorf("want only the newest try steps on the page")
	}
}
