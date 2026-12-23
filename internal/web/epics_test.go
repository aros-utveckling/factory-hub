package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/aros-utveckling/factory-hub/internal/fakeworker"
	"github.com/aros-utveckling/factory-hub/internal/store"
)

func TestA27_EpicNeedsEveryField(t *testing.T) {
	s := newPlanSetup(t, 1)
	e := s.propose(epicFor("Goal", 1))[0]
	full := url.Values{"title": {"A title"}, "goal": {"g"}, "criteria": {"c"}, "test_note": {"t"}, "priority": {"3"}, "requirement": {"1"}}
	for _, drop := range []string{"title", "goal", "criteria", "test_note", "priority", "requirement"} {
		f := url.Values{}
		for k, v := range full {
			if k != drop {
				f[k] = v
			}
		}
		if w := s.post("/epics/"+itoa(e.ID)+"/edit", f); w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("saving without %s = %d", drop, w.Code)
		}
	}
	long := url.Values{}
	for k, v := range full {
		long[k] = v
	}
	long.Set("title", strings.Repeat("é", 61))
	if w := s.post("/epics/"+itoa(e.ID)+"/edit", long); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("saving a title of 61 characters = %d", w.Code)
	}
	full.Set("title", strings.Repeat("é", 60))
	if w := s.post("/epics/"+itoa(e.ID)+"/edit", full); w.Code != http.StatusSeeOther {
		t.Fatalf("complete save = %d %s", w.Code, w.Body.String())
	}
	if got := s.epic(e.ID); got.Title != strings.Repeat("é", 60) || got.Branch != e.Branch {
		t.Fatalf("after the save: title %q, branch %q (was %q)", got.Title, got.Branch, e.Branch)
	}
}

func TestA26_OnlyTheHumanDecidesOnEpics(t *testing.T) {
	s := newPlanSetup(t, 2)
	es := s.propose(epicFor("First", 1), epicFor("Second", 2))
	e1, e2 := es[0], es[1]

	// A worker's token gets no access to epic actions.
	for _, a := range []string{"approve", "reject", "pause", "cancel", "edit"} {
		req := httptest.NewRequest(http.MethodPost, "/epics/"+itoa(e1.ID)+"/"+a, strings.NewReader("feedback=x"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Authorization", "Bearer "+s.wk.Token)
		w := httptest.NewRecorder()
		s.srv.Handler().ServeHTTP(w, req)
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
			t.Fatalf("a worker could %s an epic: %d", a, w.Code)
		}
	}
	if s.epic(e1.ID).State != store.EpicProposed {
		t.Fatal("a worker changed an epic")
	}

	// Proposed: edit everything, prioritise, approve.
	s.mustPost("/epics/"+itoa(e1.ID)+"/edit", url.Values{"title": {"First"}, "goal": {"First, edited"}, "criteria": {"c"}, "test_note": {"t"}, "priority": {"5"}, "requirement": {"1"}})
	s.mustPost("/epics/"+itoa(e1.ID)+"/approve", nil)
	if e := s.epic(e1.ID); e.State != store.EpicApproved || e.Goal != "First, edited" || e.Priority != 5 {
		t.Fatalf("after edit and approve: %+v", e)
	}
	// Approved: only priority and dependencies change.
	s.mustPost("/epics/"+itoa(e1.ID)+"/edit", url.Values{"title": {"First"}, "goal": {"ignored"}, "priority": {"2"}, "depends_on": {itoa(e2.Number)}})
	if e := s.epic(e1.ID); e.Goal != "First, edited" || e.Priority != 2 || len(e.DependsOn) != 1 {
		t.Fatalf("approved edit: %+v", e)
	}

	// Reject needs feedback.
	if w := s.post("/epics/"+itoa(e2.ID)+"/reject", url.Values{"feedback": {" "}}); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("reject without feedback = %d", w.Code)
	}
	s.mustPost("/epics/"+itoa(e2.ID)+"/reject", url.Values{"feedback": {"Not now."}})

	// Active: pause, resume, and only priority changes.
	e3 := s.approvedEpic("Third")
	s.accepted(s.claim("split"), splitReport())
	s.accepted(s.claim("check"), passReport())
	s.mustPost("/epics/"+itoa(e3.ID)+"/pause", nil)
	if s.epic(e3.ID).State != store.EpicPaused {
		t.Fatal("not paused")
	}
	s.mustPost("/epics/"+itoa(e3.ID)+"/resume", nil)
	s.mustPost("/epics/"+itoa(e3.ID)+"/edit", url.Values{"title": {"Third"}, "priority": {"4"}, "depends_on": {itoa(e1.Number)}})
	if e := s.epic(e3.ID); e.State != store.EpicActive || e.Priority != 4 || len(e.DependsOn) != 0 {
		t.Fatalf("active epic: %+v", e)
	}

	// Review: send back needs feedback, and a worker can't send back.
	for i := 0; i < 3; i++ {
		s.accepted(s.claimBuild(), done("abc"+itoa(int64(i))))
	}
	s.finishReview(e3)
	if s.epic(e3.ID).State != store.EpicReview {
		t.Fatal("not in review")
	}
	req := httptest.NewRequest(http.MethodPost, "/epics/"+itoa(e3.ID)+"/send-back", strings.NewReader("feedback=x"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", "Bearer "+s.wk.Token)
	w := httptest.NewRecorder()
	s.srv.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" || s.epic(e3.ID).State != store.EpicReview {
		t.Fatalf("a worker could send back an epic: %d", w.Code)
	}
	if w := s.post("/epics/"+itoa(e3.ID)+"/send-back", url.Values{"feedback": {""}}); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("send back without feedback = %d", w.Code)
	}
	s.mustPost("/epics/"+itoa(e3.ID)+"/send-back", url.Values{"feedback": {"More tests."}})
	if e := s.epic(e3.ID); e.State != store.EpicApproved || e.Cycle != 2 {
		t.Fatalf("after send back: %+v", e)
	}
}

func TestA40_ApprovalMakesOneSplitThenOneCheck(t *testing.T) {
	s := newPlanSetup(t, 0)
	e := s.approvedEpic("Goal")
	if n := len(s.tasksOf(e.ID, "split")); n != 1 {
		t.Fatalf("%d split tasks", n)
	}
	s.accepted(s.claim("split"), splitReport())
	if len(s.tasksOf(e.ID, "check")) != 1 || len(s.tasksOf(e.ID, "build")) != 0 || s.epic(e.ID).State != store.EpicApproved {
		t.Fatal("want one check task, no build task, and the epic still approved")
	}
}

func TestA2_DraftNeedsBriefCriteriaPriority(t *testing.T) {
	s := newPlanSetup(t, 0)
	s.approvedEpic("Goal")
	c := s.claim("split")
	for _, change := range []func(*fakeworker.DraftTask){
		func(d *fakeworker.DraftTask) { d.Brief = "" },
		func(d *fakeworker.DraftTask) { d.Criteria = "" },
		func(d *fakeworker.DraftTask) { d.Priority = 0 },
		func(d *fakeworker.DraftTask) { d.Priority = 6 },
	} {
		rep := splitReport()
		change(&rep.Tasks[1])
		s.refused(c, rep)
	}
	rep := splitReport()
	rep.Approach = ""
	s.refused(c, rep)
	rep = splitReport()
	rep.Tasks = nil
	s.refused(c, rep)
}

func TestA4_DependencyCircleRefused(t *testing.T) {
	s := newPlanSetup(t, 0)
	e := s.approvedEpic("Goal")
	c := s.claim("split")
	rep := splitReport()
	rep.Tasks[0].DependsOn = []string{"D2"}
	s.refused(c, rep)
	rep = splitReport()
	rep.Tasks[0].DependsOn = []string{"D1"}
	s.refused(c, rep)
	if bs, _ := s.st.Breakdowns(e.ID); len(bs) != 0 {
		t.Fatal("a refused split made a breakdown")
	}
}

func TestA32_DependencyOutsideTheBreakdownRefused(t *testing.T) {
	s := newPlanSetup(t, 0)
	s.approvedEpic("Goal")
	c := s.claim("split")
	rep := splitReport()
	rep.Tasks[2].DependsOn = []string{"E2-D1"}
	s.refused(c, rep)
}

func TestA38_SplitCapabilitiesComeFromTheList(t *testing.T) {
	s := newPlanSetup(t, 0)
	s.st.AddCapability("blender")
	s.st.AddCapability("godot")
	s.approvedEpic("Goal")
	c := s.claim("split")
	rep := splitReport()
	rep.Tasks[0].Capabilities = []string{"gpu"}
	s.refused(c, rep)
	s.st.AddCapability("gpu")
	s.accepted(c, rep)
}

func TestA42_OnlyPlanTasksAreCancelledDirectly(t *testing.T) {
	s := newPlanSetup(t, 0)
	e1 := s.approvedEpic("One")
	s.accepted(s.claim("split"), splitReport())
	e2 := s.approvedEpic("Two")
	s.startPlan(s.approve("Three"))
	check := s.tasksOf(e1.ID, "check")[0]
	split := s.tasksOf(e2.ID, "split")[0]
	for _, id := range []int64{check.ID, split.ID} {
		if w := s.post("/tasks/"+itoa(id)+"/cancel", nil); w.Code != http.StatusConflict {
			t.Fatalf("cancel task %d = %d", id, w.Code)
		}
	}
	tasks, _ := s.st.Tasks(s.pid)
	for _, task := range tasks {
		if task.Kind == "plan" && task.State == store.TaskReady {
			s.mustPost("/tasks/"+itoa(task.ID)+"/cancel", nil)
			if s.task(task.ID).State != store.TaskCancelled {
				t.Fatal("plan task not cancelled")
			}
			return
		}
	}
	t.Fatal("no ready plan task")
}

func TestA44_EpicDependencyHoldsTheSplit(t *testing.T) {
	s := newPlanSetup(t, 2)
	e, f := epicFor("E", 1), epicFor("F", 2)
	e.Key, f.Key = "E", "F"
	f.DependsOn = []string{"E"}
	es := s.propose(e, f)
	s.mustPost("/epics/"+itoa(es[0].ID)+"/approve", nil)
	s.mustPost("/epics/"+itoa(es[1].ID)+"/approve", nil)
	if st := s.tasksOf(es[1].ID, "split")[0].State; st != store.TaskWaiting {
		t.Fatalf("F's split is %s, want waiting until E is done", st)
	}
	if st := s.tasksOf(es[0].ID, "split")[0].State; st != store.TaskReady {
		t.Fatalf("E's split is %s", st)
	}
	if w := s.post("/epics/"+itoa(es[0].ID)+"/edit", url.Values{"title": {"E"}, "priority": {"3"}, "depends_on": {itoa(es[1].Number)}}); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("circular edit = %d", w.Code)
	}
	// Removing the dependency by an edit frees the split (TQ-5).
	s.mustPost("/epics/"+itoa(es[1].ID)+"/edit", url.Values{"title": {"F"}, "priority": {"3"}})
	if st := s.tasksOf(es[1].ID, "split")[0].State; st != store.TaskReady {
		t.Fatalf("F's split is %s after removing the dependency", st)
	}
}

func TestA49_EpicBranchesDiffer(t *testing.T) {
	s := newPlanSetup(t, 1)
	es := s.propose(epicFor("Same goal", 1), epicFor("Same goal", 1))
	if es[0].Branch == es[1].Branch {
		t.Fatalf("both branches are %s", es[0].Branch)
	}
	for _, e := range es {
		if !strings.Contains(s.get("/epics/"+itoa(e.ID)).Body.String(), e.Branch) {
			t.Fatal("branch not shown")
		}
	}
}

func TestA51_SplitMustAnswerEveryFinding(t *testing.T) {
	s := newPlanSetup(t, 0)
	e := s.approvedEpic("Goal")
	s.accepted(s.claim("split"), splitReport())
	c := s.claim("check")
	s.accepted(c, fakeworker.Report{Outcome: "success", Summary: "x", Findings: []fakeworker.Finding{
		{Severity: "blocking", About: "D2", Text: "Too big"}, {Severity: "minor", About: "breakdown", Text: "Name it better"}}})
	c = s.claim("split")
	if c.Split == nil || len(decode(t, c.Split)["findings_to_answer"].([]any)) != 2 {
		t.Fatalf("split round 2 should get both findings: %s", c.Split)
	}
	s.refused(c, splitReport(fakeworker.Answer{Finding: 1, Answer: "Split D2"}))
	s.accepted(c, splitReport(fakeworker.Answer{Finding: 1, Answer: "Split D2"}, fakeworker.Answer{Finding: 2, Answer: "Renamed"}))
	bs, _ := s.st.Breakdowns(e.ID)
	if len(bs) != 2 || bs[1].Version != 2 || len(bs[1].Answers) != 2 {
		t.Fatalf("breakdowns: %+v", bs)
	}
	checks := s.tasksOf(e.ID, "check")
	if len(checks) != 2 || checks[0].BreakdownID != bs[1].ID || checks[0].State != store.TaskReady {
		t.Fatalf("version 2 should have its own check: %+v", checks)
	}
}

func TestA50_CheckJudgesEarlierBlockingFindings(t *testing.T) {
	s := newPlanSetup(t, 0)
	e := s.approvedEpic("Goal")
	s.accepted(s.claim("split"), splitReport())
	s.accepted(s.claim("check"), blockReport("Too big"))
	s.accepted(s.claim("split"), splitReport(fakeworker.Answer{Finding: 1, Answer: "Smaller now"}))
	c := s.claim("check")
	if c.Check == nil || len(decode(t, c.Check)["findings_to_judge"].([]any)) != 1 {
		t.Fatalf("check round 2 should judge F1: %s", c.Check)
	}
	s.refused(c, passReport())
	s.accepted(c, passReport(fakeworker.Verdict{Finding: 1, Solved: no(), Note: "still too big"}))
	splits := s.tasksOf(e.ID, "split")
	if len(splits) != 3 || splits[0].Round != 3 {
		t.Fatalf("want a split task for round 3: %+v", splits)
	}
	// Round 3's split must answer the unsolved F1 again.
	c = s.claim("split")
	toAnswer := decode(t, c.Split)["findings_to_answer"].([]any)
	if len(toAnswer) != 1 || toAnswer[0].(map[string]any)["severity"] != "blocking" {
		t.Fatalf("round 3 should carry F1 as blocking: %v", toAnswer)
	}
}

func TestA52_OnlyMinorFindingsCreateBuildTasks(t *testing.T) {
	s := newPlanSetup(t, 0)
	e := s.approvedEpic("Goal")
	s.accepted(s.claim("split"), splitReport())
	s.accepted(s.claim("check"), fakeworker.Report{Outcome: "success", Summary: "x",
		Findings: []fakeworker.Finding{{Severity: "minor", About: "D3", Text: "Could be smaller"}}})
	builds := s.tasksOf(e.ID, "build")
	if len(builds) != 3 || s.epic(e.ID).State != store.EpicActive {
		t.Fatalf("want 3 build tasks and an active epic: %d %s", len(builds), s.epic(e.ID).State)
	}
	states := map[string]string{}
	for _, b := range builds {
		states[b.Title] = b.State
	}
	if states["Skeleton"] != store.TaskReady || states["Saving"] != store.TaskWaiting || states["Menu"] != store.TaskWaiting {
		t.Fatalf("states: %v", states)
	}
	// Only a worker that asks for build gets one, and only the ready one.
	s.noTask(s.wk)
	if c, _, _ := s.wk.ClaimKinds(0, []string{"build"}, "", ""); c == nil || c.TaskID != states2id(builds, "Skeleton") {
		t.Fatalf("a build claim got %+v, want the Skeleton task", c)
	}
	detail, _ := s.st.TaskDetail(builds[0].ID)
	page := s.get("/tasks/" + itoa(builds[0].ID)).Body.String()
	if !strings.Contains(page, "State survives") && !strings.Contains(page, "It starts") && !strings.Contains(page, "Menu shows") {
		t.Fatalf("build task page lacks its criteria; detail %+v", detail)
	}
}

func TestA53_RoundLimit(t *testing.T) {
	s := newPlanSetup(t, 0)
	s.mustPost("/settings", url.Values{"lease_minutes": {"15"}, "attempt_limit": {"3"}, "idle_minutes": {"30"}, "round_limit": {"2"}})
	run := func(e store.Epic) {
		s.accepted(s.claim("split"), splitReport())
		s.accepted(s.claim("check"), blockReport("Too big"))
		s.accepted(s.claim("split"), splitReport(fakeworker.Answer{Finding: 1, Answer: "no change"}))
		s.accepted(s.claim("check"), passReport(fakeworker.Verdict{Finding: 1, Solved: no()}))
		if n := len(s.tasksOf(e.ID, "split")); n != 2 {
			t.Fatalf("%d split tasks, want 2", n)
		}
		if !s.epic(e.ID).AtLimit {
			t.Fatal("epic not at its round limit")
		}
	}
	a := s.approvedEpic("Go ahead")
	run(a)
	if !strings.Contains(s.get("/").Body.String(), "reached the round limit") {
		t.Fatal("round-limit epic not in Needs you")
	}
	s.mustPost("/epics/"+itoa(a.ID)+"/go-ahead", nil)
	if e := s.epic(a.ID); e.State != store.EpicActive || len(s.tasksOf(a.ID, "build")) != 3 {
		t.Fatalf("after go ahead: %s", e.State)
	}

	b := s.approvedEpic("More rounds")
	run(b)
	s.mustPost("/epics/"+itoa(b.ID)+"/more-rounds", nil)
	if e := s.epic(b.ID); e.RoundsAllowed != 4 || len(s.tasksOf(b.ID, "split")) != 3 {
		t.Fatalf("after more rounds: %+v", e)
	}
	if w := s.post("/epics/"+itoa(b.ID)+"/go-ahead", nil); w.Code != http.StatusConflict {
		t.Fatalf("go ahead while not at the limit = %d", w.Code)
	}
}

func TestA54_EpicShowsEveryRound(t *testing.T) {
	s := newPlanSetup(t, 0)
	e := s.approvedEpic("Goal")
	s.accepted(s.claim("split"), splitReport())
	s.accepted(s.claim("check"), blockReport("First problem"))
	s.accepted(s.claim("split"), splitReport(fakeworker.Answer{Finding: 1, Answer: "First answer"}))
	s.accepted(s.claim("check"), blockReport("Second problem", fakeworker.Verdict{Finding: 1, Solved: yes()}))
	s.accepted(s.claim("split"), splitReport(fakeworker.Answer{Finding: 2, Answer: "Second answer"}))
	page := s.get("/epics/" + itoa(e.ID)).Body.String()
	for _, want := range []string{"Version 1", "Version 2", "Version 3", "First problem", "Second problem", "First answer", "Second answer", "round 3 of 5", "not checked yet"} {
		if !strings.Contains(page, want) {
			t.Fatalf("epic page lacks %q", want)
		}
	}
}

func TestA30_CancelEpicCancelsOpenTasks(t *testing.T) {
	s := newPlanSetup(t, 0)
	e := s.approvedEpic("Goal")
	s.accepted(s.claim("split"), splitReport())
	s.accepted(s.claim("check"), passReport())
	builds := s.tasksOf(e.ID, "build")
	db := s.st.DB()
	db.Exec(`UPDATE tasks SET state = 'done' WHERE id = ?`, builds[0].ID)
	db.Exec(`UPDATE tasks SET state = 'skipped' WHERE id = ?`, builds[1].ID)
	db.Exec(`UPDATE tasks SET state = 'failed' WHERE id = ?`, builds[2].ID)
	s.mustPost("/epics/"+itoa(e.ID)+"/cancel", nil)
	want := []string{store.TaskDone, store.TaskSkipped, store.TaskCancelled}
	for i, b := range builds {
		if st := s.task(b.ID).State; st != want[i] {
			t.Fatalf("task %d is %s, want %s", b.ID, st, want[i])
		}
	}
}

func TestA20_CancelEpicDuringASplitRun(t *testing.T) {
	s := newPlanSetup(t, 0)
	e := s.approvedEpic("Goal")
	c := s.claim("split")
	s.mustPost("/epics/"+itoa(e.ID)+"/cancel", nil)
	if st := s.task(c.TaskID).State; st != store.TaskCancelled {
		t.Fatalf("split is %s", st)
	}
	r, _ := s.wk.Renew(c.RunID)
	if r.Status != http.StatusConflict || r.Err().Error != "cancelled" {
		t.Fatalf("renewal after cancel: %v", r)
	}
}

func TestA36_ProgressAndStuckTasks(t *testing.T) {
	s := newPlanSetup(t, 0)
	e := s.approvedEpic("Goal")
	rep := splitReport()
	rep.Tasks = append(rep.Tasks, fakeworker.DraftTask{Key: "D4", Title: "After menu", Brief: "b", Criteria: "c", Priority: 3, DependsOn: []string{"D3"}})
	s.accepted(s.claim("split"), rep)
	s.accepted(s.claim("check"), passReport())
	byTitle := map[string]int64{}
	for _, b := range s.tasksOf(e.ID, "build") {
		byTitle[b.Title] = b.ID
	}
	db := s.st.DB()
	db.Exec(`UPDATE tasks SET state = 'done' WHERE id = ?`, byTitle["Skeleton"])
	db.Exec(`UPDATE tasks SET state = 'skipped' WHERE id = ?`, byTitle["Saving"])
	db.Exec(`UPDATE tasks SET state = 'failed' WHERE id = ?`, byTitle["Menu"])
	if page := s.get("/epics").Body.String(); !strings.Contains(page, "2 of 4") || !strings.Contains(page, "stuck") {
		t.Fatal("epics page lacks progress 2 of 4 or the stuck mark")
	}
	if page := s.get("/tasks").Body.String(); !strings.Contains(page, "stuck") {
		t.Fatal("tasks page lacks the stuck mark")
	}
	stuck, _ := s.st.StuckTasks(s.pid)
	if !stuck[byTitle["After menu"]] || len(stuck) != 1 {
		t.Fatalf("stuck: %v", stuck)
	}
	epage := s.get("/epics/" + itoa(e.ID)).Body.String()
	if !strings.Contains(epage, ">waiting<") || !strings.Contains(epage, ">failed<") || !strings.Contains(epage, "stuck") {
		t.Fatal("epic page does not group tasks by state with the stuck mark")
	}
}

func TestA37_ProposedEpicPage(t *testing.T) {
	s := newPlanSetup(t, 2)
	a, b := epicFor("Base", 1), epicFor("On top", 2)
	a.Key, b.Key = "A", "B"
	b.DependsOn = []string{"A"}
	es := s.propose(a, b)
	page := s.get("/epics/" + itoa(es[1].ID)).Body.String()
	for _, want := range []string{"On top", "On top works", "unit tests", "/requirements/2", "E" + itoa(es[0].Number), "/approve", "/reject", "/edit"} {
		if !strings.Contains(page, want) {
			t.Fatalf("proposed epic page lacks %q", want)
		}
	}
}

func TestA34_PlanningClaimsHoldEverything(t *testing.T) {
	s := newPlanSetup(t, 0)
	s.st.AddCapability("godot")
	p, _ := s.st.Project(s.pid)
	p.BreakdownChecklist = "Every task names its tests."
	s.st.UpdateProject(p)
	s.approvedEpic("Goal")
	c := s.claim("split")
	s.accepted(c, splitReport())
	c = s.claim("check")
	check := decode(t, c.Check)
	for _, k := range []string{"epic", "requirements", "capabilities", "feedback", "earlier_tasks", "breakdowns", "checklist", "instruction", "version"} {
		if _, ok := check[k]; !ok {
			t.Fatalf("check claim lacks %q: %s", k, c.Check)
		}
	}
	if check["checklist"] != "Every task names its tests." || !strings.Contains(check["instruction"].(string), "fresh session") {
		t.Fatalf("check claim: %s", c.Check)
	}
	epic := check["epic"].(map[string]any)
	if epic["branch"] == "" || len(check["requirements"].([]any)) != 1 || len(check["capabilities"].([]any)) != 1 {
		t.Fatalf("check claim epic, requirements or capabilities: %s", c.Check)
	}
	req := check["requirements"].([]any)[0].(map[string]any)
	if v := req["versions"].([]any); len(v) != 1 || len(v[0].(map[string]any)["tests"].([]any)) != 1 {
		t.Fatalf("requirement with tests: %v", req)
	}
	if e := check["earlier_tasks"].([]any); len(e) != 1 || e[0].(map[string]any)["summaries"].([]any)[0] != "split" {
		t.Fatalf("earlier tasks: %v", e)
	}
	s.accepted(c, blockReport("Too big"))
	c = s.claim("split")
	split := decode(t, c.Split)
	if bs := split["breakdowns"].([]any); len(bs) != 1 || len(bs[0].(map[string]any)["findings"].([]any)) != 1 {
		t.Fatalf("split claim lacks earlier versions with findings: %s", c.Split)
	}
	if _, ok := split["checklist"]; ok {
		t.Fatal("split claim should not carry the checklist")
	}
	var raw map[string]json.RawMessage
	json.Unmarshal(c.Split, &raw)
	if _, ok := raw["findings_to_answer"]; !ok {
		t.Fatal("split claim lacks findings to answer")
	}
}

func TestA43_WorkersPageShowsPlanningRun(t *testing.T) {
	s := newPlanSetup(t, 1)
	s.startPlan(1)
	c := s.claim("plan")
	page := s.get("/workers").Body.String()
	if !strings.Contains(page, "#"+itoa(c.TaskID)+" plan") {
		t.Fatal("workers page does not show the plan task")
	}
}

// TestA27_PlanReportTitle: a plan report without a title, as from a 0.3.0
// worker, gets one from the goal, cut at a word; one with a title of 61
// characters is refused.
func TestA27_PlanReportTitle(t *testing.T) {
	s := newPlanSetup(t, 2)
	s.mustPost("/projects/"+itoa(s.pid)+"/plan", url.Values{"requirement": {"1", "2"}})
	c := s.claim("plan")
	long := epicFor("Long", 1)
	long.Title = strings.Repeat("x", 61)
	s.refused(c, fakeworker.Report{Outcome: "success", Summary: "planned", Epics: []fakeworker.Epic{long, epicFor("Other", 2)}})
	goal := "Eating food grows the snake and adds a point to the score shown above the board\nMore text."
	given := epicFor("Given", 2)
	given.Title = "Given title"
	s.accepted(c, fakeworker.Report{Outcome: "success", Summary: "planned", Epics: []fakeworker.Epic{epicFor(goal, 1), given}})
	es := s.epics()
	if es[0].Title != "Eating food grows the snake and adds a point to the score" || es[1].Title != "Given title" {
		t.Fatalf("titles %q and %q", es[0].Title, es[1].Title)
	}
	if es[1].Branch != "epic/2-given-title" {
		t.Fatalf("a new epic's branch comes from its title: %q", es[1].Branch)
	}
}
