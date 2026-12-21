package web

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/aros-utveckling/factory-hub/internal/fakeworker"
	"github.com/aros-utveckling/factory-hub/internal/store"
)

// builtEpic makes an epic whose three build tasks are done, so it is in
// review, and returns it with its last commit.
func (s planSetup) builtEpic(goal string) (store.Epic, string) {
	s.t.Helper()
	e, _ := s.activeEpic(goal)
	last := ""
	for i := 0; i < 3; i++ {
		last = strings.Repeat(string(rune('a'+i)), 8) + itoa(e.ID)
		s.accepted(s.claimBuild(), done(last))
	}
	s.finishReview(e)
	if e = s.epic(e.ID); e.State != store.EpicReview {
		s.t.Fatalf("epic is %s, want review", e.State)
	}
	return e, last
}

// accept accepts an epic in review at the commit its page shows.
func (s planSetup) accept(e store.Epic, commit string) {
	s.t.Helper()
	s.mustPost("/epics/"+itoa(e.ID)+"/accept", url.Values{"commit": {commit}})
}

func merged(commit string) fakeworker.Report {
	return fakeworker.Report{Outcome: "success", Summary: "merged", Commit: commit}
}

// A18 (merge part): no merge task exists before the human accepts the
// epic; accepting makes exactly one, and its success makes the epic done.
// A worker before 0.4.0 never gets it.
func TestA18_AcceptMakesOneMergeTask(t *testing.T) {
	s := newPlanSetup(t, 0)
	e, last := s.builtEpic("Snake")
	if n := len(s.tasksOf(e.ID, store.KindMerge)); n != 0 {
		t.Fatalf("%d merge tasks before the accept", n)
	}
	if c, _, _ := s.wk.ClaimKinds(0, newKinds, "", ""); c != nil {
		t.Fatalf("got %s task %d before the accept", c.Kind, c.TaskID)
	}
	s.accept(e, last)
	if w := s.post("/epics/"+itoa(e.ID)+"/accept", url.Values{"commit": {last}}); w.Code != http.StatusConflict {
		t.Fatalf("second accept = %d", w.Code)
	}
	if m := s.tasksOf(e.ID, store.KindMerge); len(m) != 1 || m[0].State != store.TaskReady {
		t.Fatalf("merge tasks after the accept: %+v", m)
	}
	if e = s.epic(e.ID); e.State != store.EpicAccepted || e.AcceptedCommit != last {
		t.Fatalf("epic %s, accepted commit %q", e.State, e.AcceptedCommit)
	}
	if c, _, _ := s.wk.ClaimKinds(0, buildKinds, "", ""); c != nil {
		t.Fatalf("a 0.3.0 claim got %s task %d", c.Kind, c.TaskID)
	}
	c := s.claimNew("merge")
	s.accepted(c, merged("ffff0001"))
	if e = s.epic(e.ID); e.State != store.EpicDone {
		t.Fatalf("epic is %s after the merge, want done", e.State)
	}
}

// TQ-51 with the accepted commit: an accept from a page that showed an
// older commit is refused, and the merge claim holds the accepted commit.
func TestTQ51_AcceptRefusesAnOutdatedPage(t *testing.T) {
	s := newPlanSetup(t, 0)
	e, last := s.builtEpic("Snake")
	page := s.get("/epics/" + itoa(e.ID)).Body.String()
	if !strings.Contains(page, `name="commit" value="`+last+`"`) {
		t.Fatal("the review page's accept does not carry the last commit")
	}
	w := s.post("/epics/"+itoa(e.ID)+"/accept", url.Values{"commit": {"aaaaaaaa" + itoa(e.ID)}})
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "out of date") || s.epic(e.ID).State != store.EpicReview {
		t.Fatalf("accept of an older commit = %d", w.Code)
	}
	s.accept(e, last)
	m := decode(t, s.claimNew("merge").Merge)
	ep, _ := m["epic"].(map[string]any)
	if m["commit"] != last || ep["branch"] != e.Branch || m["instruction"] != store.TestScope || len(m["build_tasks"].([]any)) != 3 {
		t.Fatalf("merge claim: %v", m)
	}
}

// A16 (merge part): W reports skip on a build task and V success on a
// merge task; they are skipped and done, and neither holds a lease.
func TestA16_MergeSuccessEndsLease(t *testing.T) {
	s := newPlanSetup(t, 0)
	e, last := s.builtEpic("Snake")
	s.accept(e, last)
	other, _ := s.activeEpic("Second")
	_, vk := s.worker("V", s.pid)
	cw := s.claimBuild()
	cv, _, err := vk.ClaimKinds(0, newKinds, "", "")
	if err != nil || cv == nil || cv.Kind != "merge" {
		t.Fatalf("V's claim: %+v %v", cv, err)
	}
	s.refused(cw, fakeworker.Report{Outcome: "success", Summary: "merged", Conflicts: []fakeworker.Conflict{{Path: "a", Resolution: "b"}}})
	s.accepted(cw, fakeworker.Report{Outcome: "success", Summary: "not needed", SkipReason: "there already"})
	if r, _ := vk.Report(cv.RunID, fakeworker.Report{Outcome: "success", Summary: "merged"}); r.Status != http.StatusBadRequest {
		t.Fatalf("merge success without a commit = %d", r.Status)
	}
	if r, _ := vk.Report(cv.RunID, merged("ffff0002")); r.Status != http.StatusOK {
		t.Fatalf("merge report = %d", r.Status)
	}
	if a, b := s.task(cw.TaskID).State, s.task(cv.TaskID).State; a != store.TaskSkipped || b != store.TaskDone {
		t.Fatalf("tasks are %s and %s", a, b)
	}
	for _, r := range []func() (fakeworker.Response, error){func() (fakeworker.Response, error) { return s.wk.Renew(cw.RunID) },
		func() (fakeworker.Response, error) { return vk.Renew(cv.RunID) }} {
		if res, _ := r(); res.Status != http.StatusConflict {
			t.Errorf("renewal after the report = %d, want 409", res.Status)
		}
	}
	_ = other
}

// A41: with two ready merge tasks in one project, two workers claiming at
// the same moment get only one of them.
func TestA41_OneRunningMergePerProject(t *testing.T) {
	s := newPlanSetup(t, 0)
	e1, l1 := s.builtEpic("One")
	e2, l2 := s.builtEpic("Two")
	s.accept(e1, l1)
	s.accept(e2, l2)
	_, vk := s.worker("V", s.pid)
	var wg sync.WaitGroup
	got := make([]*fakeworker.Claim, 2)
	for i, wk := range []*fakeworker.Worker{s.wk, vk} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got[i], _, _ = wk.ClaimKinds(0, []string{"merge"}, "", "")
		}()
	}
	wg.Wait()
	var n int
	var held *fakeworker.Claim
	var holder *fakeworker.Worker
	for i, c := range got {
		if c != nil {
			n++
			held, holder = c, []*fakeworker.Worker{s.wk, vk}[i]
		}
	}
	if n != 1 {
		t.Fatalf("%d workers got a merge task, want 1", n)
	}
	if r, _ := holder.Report(held.RunID, merged("ffff0003")); r.Status != http.StatusOK {
		t.Fatalf("merge report = %d", r.Status)
	}
	if c, _, _ := s.wk.ClaimKinds(0, []string{"merge"}, "", ""); c == nil || c.Kind != "merge" {
		t.Fatal("the second merge task is not claimable once the first is done")
	}
}

// A44 (done part): the split of an epic that depends on another waits
// until that epic's merge is done.
func TestA44_MergedEpicFreesDependents(t *testing.T) {
	s := newPlanSetup(t, 0)
	e, last := s.builtEpic("First")
	n := s.approve("Later")
	f := epicFor("Later", n)
	f.DependsOnEpics = []int64{e.Number}
	fs := s.propose(f)
	fe := fs[len(fs)-1]
	s.mustPost("/epics/"+itoa(fe.ID)+"/approve", nil)
	split := func() string { return s.tasksOf(fe.ID, store.KindSplit)[0].State }
	if st := split(); st != store.TaskWaiting {
		t.Fatalf("F's split is %s, want waiting", st)
	}
	s.accept(e, last)
	if st := split(); st != store.TaskWaiting {
		t.Fatalf("F's split is %s while E is only accepted", st)
	}
	s.accepted(s.claimNew("merge"), merged("ffff0004"))
	if st := split(); st != store.TaskReady {
		t.Fatalf("F's split is %s once E is done, want ready", st)
	}
}

// A56 (merge part): a merge claim holds the TQ-60 instruction. A failed
// merge can be sent back, which cancels it; its conflicts are shown.
func TestA56_MergeClaimLimitsTests(t *testing.T) {
	s := newPlanSetup(t, 0)
	e, last := s.builtEpic("Snake")
	s.accept(e, last)
	if w := s.post("/epics/"+itoa(e.ID)+"/send-back", url.Values{"feedback": {"x"}}); w.Code != http.StatusConflict {
		t.Fatalf("send back of an accepted epic with a ready merge = %d", w.Code)
	}
	c := s.claimNew("merge")
	if decode(t, c.Merge)["instruction"] != store.TestScope {
		t.Fatal("merge claim lacks the test instruction")
	}
	s.refused(c, fakeworker.Report{Outcome: "success", Summary: "merged", Commit: "ffff", Conflicts: []fakeworker.Conflict{{Path: "x.js"}}})
	s.accepted(c, fakeworker.Report{Outcome: "success", Summary: "merged", Commit: "ffff0005",
		Conflicts: []fakeworker.Conflict{{Path: "game.js", Resolution: "kept both speed changes"}}})
	page := s.get("/epics/" + itoa(e.ID)).Body.String()
	for _, want := range []string{"Merged", "game.js", "kept both speed changes", "ffff0005"} {
		if !strings.Contains(page, want) {
			t.Errorf("done epic page lacks %q", want)
		}
	}
}

// TQ-26: an accepted epic whose merge failed can be sent back; the failed
// merge is cancelled and a new cycle starts.
func TestTQ26_SendBackAfterFailedMerge(t *testing.T) {
	s := newPlanSetup(t, 0)
	e, last := s.builtEpic("Snake")
	s.accept(e, last)
	c := s.claimNew("merge")
	s.setState(c.TaskID, store.TaskFailed)
	page := s.get("/epics/" + itoa(e.ID)).Body.String()
	if !strings.Contains(page, "/epics/"+itoa(e.ID)+"/send-back") {
		t.Fatal("no send back on an accepted epic with a failed merge")
	}
	s.mustPost("/epics/"+itoa(e.ID)+"/send-back", url.Values{"feedback": {"Merge it again later."}})
	if st := s.task(c.TaskID).State; st != store.TaskCancelled {
		t.Fatalf("merge task is %s, want cancelled", st)
	}
	if e = s.epic(e.ID); e.State != store.EpicApproved || e.Cycle != 2 || e.AcceptedCommit != "" {
		t.Fatalf("epic after send back: %s cycle %d accepted %q", e.State, e.Cycle, e.AcceptedCommit)
	}
}

// A23: for an epic sent back once and then accepted, with a commented task
// that ran twice, the pages list every run, state change, comment and
// answer with time and who, and offer no way to edit or delete them.
func TestA23_HistoryAfterSendBackAndAccept(t *testing.T) {
	s := newPlanSetup(t, 0)
	e, _ := s.activeEpic("Snake")
	c := s.claimBuild()
	first := c.TaskID
	cid, _ := s.st.AddComment(first, "Keep it small.", "user:1")
	s.accepted(c, fakeworker.Report{Outcome: "failure", Summary: "tests would not run"})
	s.clk.Advance(1e9)
	c = s.claimBuild()
	rep := done("1234abcd")
	rep.CommentAnswers = []fakeworker.CommentAnswer{{Comment: cid, Answer: "It is 20 lines."}}
	s.accepted(c, rep)
	for i := 0; i < 2; i++ {
		s.accepted(s.claimBuild(), done("2345bcde"))
	}
	s.finishReview(e)
	s.mustPost("/epics/"+itoa(e.ID)+"/send-back", url.Values{"feedback": {"Add a pause key."}})
	s.accepted(s.claimNew("split"), splitReport())
	s.accepted(s.claimNew("check"), passReport())
	for i := 0; i < 3; i++ {
		s.accepted(s.claimBuild(), done("3456cdef"))
	}
	s.finishReview(e)
	s.accept(s.epic(e.ID), "3456cdef")

	epicPage := s.get("/epics/" + itoa(e.ID)).Body.String()
	for _, want := range []string{"Add a pause key.", "accepted commit 3456cdef", ">review<", ">accepted<", "alice@example.com"} {
		if !strings.Contains(epicPage, want) {
			t.Errorf("epic history lacks %q", want)
		}
	}
	taskPage := s.get("/tasks/" + itoa(first)).Body.String()
	for _, want := range []string{"tests would not run", "1234abcd", "Keep it small.", "It is 20 lines.", "worker W"} {
		if !strings.Contains(taskPage, want) {
			t.Errorf("task page lacks %q", want)
		}
	}
	for _, page := range []string{epicPage, taskPage} {
		for _, not := range []string{"/delete", "/runs/"} {
			if strings.Contains(page, not) {
				t.Errorf("a page offers %s", not)
			}
		}
	}
}

// TQ-37 (GitHub part): for a repo on GitHub, the review page links to the
// epic's changes by commit, and after the merge to the merge commit, so
// the link outlives the branch.
func TestTQ37_GitHubLinkUsesCommits(t *testing.T) {
	s := newPlanSetup(t, 0)
	if _, err := s.st.DB().Exec(`UPDATE projects SET repo_url = 'git@github.com:me/snake.git' WHERE id = ?`, s.pid); err != nil {
		t.Fatal(err)
	}
	e, last := s.builtEpic("Snake")
	if page := s.get("/epics/" + itoa(e.ID)).Body.String(); !strings.Contains(page, `href="https://github.com/me/snake/compare/main...`+last+`"`) {
		t.Fatal("review page lacks the compare link by commit")
	}
	s.accept(e, last)
	s.accepted(s.claimNew("merge"), merged("ffff0006"))
	page := s.get("/epics/" + itoa(e.ID)).Body.String()
	if !strings.Contains(page, `href="https://github.com/me/snake/commit/ffff0006"`) || strings.Contains(page, "/tree/"+e.Branch) {
		t.Fatal("done epic does not link to the merge commit")
	}
	for in, want := range map[string]string{"https://github.com/me/snake": "https://github.com/me/snake", "ssh://git@github.com/me/snake.git": "https://github.com/me/snake",
		"git@example.com:me/snake.git": "", "https://github.com/me": "", "https://github.com/me/snake/extra": ""} {
		if got := githubRepo(in); got != want {
			t.Errorf("githubRepo(%q) = %q, want %q", in, got, want)
		}
	}
}

// Phone layout (user decision): every cell of every table names its
// column, so a narrow screen can show rows as cards with no column hidden.
func TestPhoneTablesLabelEveryCell(t *testing.T) {
	s := newPlanSetup(t, 0)
	e, last := s.builtEpic("Snake")
	s.accept(e, last)
	tasks := s.tasksOf(e.ID, store.KindBuild)
	cell := regexp.MustCompile(`<td\b[^>]*>`)
	for _, path := range []string{"/epics/" + itoa(e.ID), "/projects/" + itoa(s.pid), "/tasks/" + itoa(tasks[0].ID), "/workers", "/projects/" + itoa(s.pid) + "/requirements/1"} {
		page := s.get(path).Body.String()
		n := 0
		for _, td := range cell.FindAllString(page, -1) {
			n++
			if !strings.Contains(td, `data-label="`) && !strings.Contains(td, "colspan") {
				t.Errorf("%s: a cell has no column name: %s", path, td)
			}
		}
		if n == 0 {
			t.Errorf("%s has no table cells to check", path)
		}
	}
}
