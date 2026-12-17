package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/fakeworker"
	"github.com/aros-utveckling/factory-hub/internal/store"
)

// openSession opens a session through the UI and returns its ID.
func (h *harness) openSession(pid, wid int64) int64 {
	h.t.Helper()
	w := h.mustPost("/projects/"+itoa(pid)+"/sessions", url.Values{"worker": {itoa(wid)}})
	loc := w.Header().Get("Location")
	id, ok := strings.CutPrefix(loc, "/sessions/")
	if !ok {
		h.t.Fatalf("open session went to %q", loc)
	}
	return mustAtoi(id)
}

func (h *harness) send(sid int64, text string) {
	h.t.Helper()
	h.mustPost("/sessions/"+itoa(sid)+"/messages", url.Values{"text": {text}})
}

func (h *harness) mustClaim(wk *fakeworker.Worker) *fakeworker.Claim {
	h.t.Helper()
	c, r, err := wk.Claim(0)
	if err != nil || c == nil {
		h.t.Fatalf("claim: %v %v", r, err)
	}
	return c
}

func (h *harness) noTask(wk *fakeworker.Worker) {
	h.t.Helper()
	if c, r, err := wk.Claim(0); err != nil || c != nil || r.Status != http.StatusNoContent {
		h.t.Fatalf("want no task, got %v %v", r, err)
	}
}

func (h *harness) task(id int64) store.Task {
	h.t.Helper()
	t, err := h.st.Task(id)
	if err != nil {
		h.t.Fatal(err)
	}
	return t
}

func reply(text string, drafts ...fakeworker.Draft) fakeworker.Report {
	return fakeworker.Report{Outcome: "success", Summary: "answered", Reply: text, Drafts: drafts}
}

// writeSetup is a project with worker W allocated to an open session that
// has one message waiting.
type writeSetup struct {
	*harness
	pid, wid, sid int64
	wk            *fakeworker.Worker
}

func newWriteSetup(t *testing.T) writeSetup {
	h := newHarness(t)
	pid := h.project("p")
	wid, wk := h.worker("W", pid)
	sid := h.openSession(pid, wid)
	h.send(sid, "Let us write requirements.")
	return writeSetup{harness: h, pid: pid, wid: wid, sid: sid, wk: wk}
}

func TestA11_SimultaneousClaims(t *testing.T) {
	s := newWriteSetup(t)
	_, v := s.worker("V", s.pid)
	var mu sync.Mutex
	runs := map[int64]int{}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wk := s.wk
		if i%2 == 1 {
			wk = v
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, r, err := wk.Claim(0)
			if err != nil || (c == nil && r.Status != http.StatusNoContent) {
				t.Errorf("claim: %v %v", r, err)
				return
			}
			if c != nil {
				mu.Lock()
				runs[c.RunID]++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if len(runs) != 1 {
		t.Fatalf("want one run for the task, got %v", runs)
	}
	var open int
	s.st.DB().QueryRow(`SELECT COUNT(*) FROM runs WHERE ended_at IS NULL`).Scan(&open)
	if open != 1 {
		t.Fatalf("%d open leases", open)
	}
	// The database refuses a second lease on the same task, whatever Go does.
	var taskID int64
	s.st.DB().QueryRow(`SELECT task_id FROM runs`).Scan(&taskID)
	vid := int64(2)
	_, err := s.st.DB().Exec(`INSERT INTO runs(task_id, worker_id, slot, started_at, lease_end) VALUES (?, ?, 'work', 'x', 'y')`, taskID, vid)
	if err == nil || !strings.Contains(err.Error(), "UNIQUE") {
		t.Fatalf("second open run allowed: %v", err)
	}
}

func TestA12_ReclaimReturnsSameRun(t *testing.T) {
	// The test-task half of A12 comes with test tasks.
	s := newWriteSetup(t)
	c1 := s.mustClaim(s.wk)
	c2 := s.mustClaim(s.wk)
	if c1.RunID != c2.RunID || c1.TaskID != c2.TaskID {
		t.Fatalf("reclaim gave run %d, want %d", c2.RunID, c1.RunID)
	}
}

func TestA13_RenewalStartsAFullLease(t *testing.T) {
	s := newWriteSetup(t)
	c := s.mustClaim(s.wk)
	s.clk.Advance(10 * time.Minute)
	if r, _ := s.wk.Renew(c.RunID); r.Status != http.StatusOK {
		t.Fatalf("renew: %v", r)
	}
	s.clk.Advance(10 * time.Minute) // past the original end
	s.srv.Sweep()
	if task := s.task(c.TaskID); task.State != store.TaskRunning {
		t.Fatalf("lease lost before a full length after renewal: %s", task.State)
	}
	s.clk.Advance(5*time.Minute + time.Second)
	s.srv.Sweep()
	if task := s.task(c.TaskID); task.State != store.TaskReady {
		t.Fatalf("lease kept past a full length after renewal: %s", task.State)
	}
}

func TestA14_ExpiryIsAFailedAttempt(t *testing.T) {
	s := newWriteSetup(t)
	s.st.SetLimits(15, 2, 30)
	c := s.mustClaim(s.wk)
	s.clk.Advance(16 * time.Minute)
	s.srv.Sweep()
	if task := s.task(c.TaskID); task.State != store.TaskReady || task.FailedAttempts != 1 {
		t.Fatalf("after first expiry: %+v", task)
	}
	s.mustClaim(s.wk)
	s.clk.Advance(16 * time.Minute)
	s.srv.Sweep()
	if task := s.task(c.TaskID); task.State != store.TaskFailed || task.FailedAttempts != 2 {
		t.Fatalf("after second expiry: %+v", task)
	}
}

// TestA15_ReportNeedsSummaryAndReply is A15 for write tasks: a success
// needs a reply (RQ-24) where a build would need a commit.
func TestA15_ReportNeedsSummaryAndReply(t *testing.T) {
	s := newWriteSetup(t)
	c := s.mustClaim(s.wk)
	for _, rep := range []fakeworker.Report{
		{Outcome: "success", Summary: "done"},
		{Outcome: "failure"},
		{Outcome: "maybe", Summary: "x", Reply: "y"},
	} {
		r, _ := s.wk.Report(c.RunID, rep)
		if r.Status != http.StatusBadRequest || r.Err().Error != "invalid" {
			t.Fatalf("report %+v accepted: %v", rep, r)
		}
	}
	if task := s.task(c.TaskID); task.State != store.TaskRunning {
		t.Fatalf("task is %s", task.State)
	}
}

func TestA16_SuccessEndsTheLease(t *testing.T) {
	s := newWriteSetup(t)
	c := s.mustClaim(s.wk)
	if r, _ := s.wk.Report(c.RunID, reply("Hello")); r.Status != http.StatusOK {
		t.Fatalf("report: %v", r)
	}
	if task := s.task(c.TaskID); task.State != store.TaskDone {
		t.Fatalf("task is %s", task.State)
	}
	if st, _ := s.st.WorkerStatus(s.wid); st.CurrentTaskID != 0 {
		t.Fatal("worker still holds a lease")
	}
}

func TestA17_FailureReportThenRetry(t *testing.T) {
	s := newWriteSetup(t)
	c := s.mustClaim(s.wk)
	s.wk.Report(c.RunID, fakeworker.Report{Outcome: "failure", Summary: "no network"})
	c = s.mustClaim(s.wk)
	s.wk.Report(c.RunID, fakeworker.Report{Outcome: "failure", Summary: "no network"})
	c = s.mustClaim(s.wk)
	if r, _ := s.wk.Report(c.RunID, fakeworker.Report{Outcome: "failure", Summary: "no network"}); r.Status != http.StatusOK {
		t.Fatalf("failure report: %v", r)
	}
	if task := s.task(c.TaskID); task.State != store.TaskFailed || task.FailedAttempts != 3 {
		t.Fatalf("after third failure: %+v", task)
	}
	s.mustPost("/tasks/"+itoa(c.TaskID)+"/retry", nil)
	if task := s.task(c.TaskID); task.State != store.TaskReady || task.FailedAttempts != 0 {
		t.Fatalf("after retry: %+v", task)
	}
}

func TestA19_WorkerCannotTouchAnotherWorkersRun(t *testing.T) {
	// The approve, accept and send-back half: the worker API has no such
	// action (see TestB1_WorkerCannotApproveDiscardRetire).
	s := newWriteSetup(t)
	_, v := s.worker("V", s.pid)
	c := s.mustClaim(s.wk)
	if r, _ := v.Report(c.RunID, reply("mine now")); r.Status != http.StatusForbidden || r.Err().Error != "not_your_run" {
		t.Fatalf("V reported on W's run: %v", r)
	}
	if r, _ := v.Renew(c.RunID); r.Status != http.StatusForbidden {
		t.Fatalf("V renewed W's run: %v", r)
	}
	if task := s.task(c.TaskID); task.State != store.TaskRunning {
		t.Fatalf("task is %s", task.State)
	}
}

func TestA20_CancelIsImmediate(t *testing.T) {
	// The server has no way to call a worker: the fake worker has no
	// listener at all, so TQ-25 holds by construction.
	s := newWriteSetup(t)
	c := s.mustClaim(s.wk)
	s.mustPost("/tasks/"+itoa(c.TaskID)+"/cancel", nil)
	if task := s.task(c.TaskID); task.State != store.TaskCancelled {
		t.Fatalf("task is %s", task.State)
	}
	if r, _ := s.wk.Renew(c.RunID); r.Status != http.StatusConflict || r.Err().Error != "cancelled" {
		t.Fatalf("renew after cancel: %v", r)
	}
}

func TestA21_LateReportIsRefusedAndKeptOnce(t *testing.T) {
	s := newWriteSetup(t)
	vid, v := s.worker("V", s.pid)
	c := s.mustClaim(s.wk)
	s.clk.Advance(16 * time.Minute)
	s.srv.Sweep()
	s.mustPost("/sessions/"+itoa(s.sid)+"/move", url.Values{"worker": {itoa(vid)}})
	cv := s.mustClaim(v)
	for i := 0; i < 2; i++ {
		if r, _ := s.wk.Report(c.RunID, reply("late")); r.Status != http.StatusConflict || r.Err().Error != "expired" {
			t.Fatalf("late report %d: %v", i, r)
		}
	}
	if task := s.task(c.TaskID); task.State != store.TaskRunning {
		t.Fatalf("task is %s", task.State)
	}
	if st, _ := s.st.WorkerStatus(vid); st.CurrentTaskID != cv.TaskID {
		t.Fatal("task no longer V's")
	}
	run, _ := s.st.Run(c.RunID)
	var late int
	s.st.DB().QueryRow(`SELECT COUNT(*) FROM runs WHERE late_at <> ''`).Scan(&late)
	if run.LateAt == "" || late != 1 {
		t.Fatalf("late results kept: %d", late)
	}
	if page := s.get("/tasks/" + itoa(c.TaskID)).Body.String(); !strings.Contains(page, "Late result") {
		t.Fatal("history does not show the late result")
	}
}

func TestA22_LostReplyGetsTheSameAnswer(t *testing.T) {
	s := newWriteSetup(t)
	c := s.mustClaim(s.wk)
	rep := reply("Here are two drafts.", fakeworker.Draft{Title: "A", Text: "a", Priority: 3})
	r1, _ := s.wk.Report(c.RunID, rep)
	r2, _ := s.wk.Report(c.RunID, rep)
	if r1.Status != http.StatusOK || r2.Status != http.StatusOK || string(r1.Body) != string(r2.Body) {
		t.Fatalf("answers differ: %v / %v", r1, r2)
	}
	msgs, _ := s.st.Messages(s.sid)
	reqs, _ := s.st.Requirements(s.pid)
	if len(msgs) != 2 || len(reqs) != 1 {
		t.Fatalf("recorded twice: %d messages, %d requirements", len(msgs), len(reqs))
	}
	// A different report for the same run is refused.
	if r, _ := s.wk.Report(c.RunID, reply("Something else")); r.Status != http.StatusConflict || r.Err().Error != "already_reported" {
		t.Fatalf("different repeat: %v", r)
	}
}

func TestA24_StateSurvivesRestart(t *testing.T) {
	// Upgrading to a changed schema can be checked once a second
	// migration exists; today there is only 0001_init.sql.
	s := newWriteSetup(t)
	c := s.mustClaim(s.wk)
	s.wk.Report(c.RunID, reply("first"))
	s.send(s.sid, "second message")
	c2 := s.mustClaim(s.wk)
	s.st.Close()

	st, err := store.Open(s.dir, s.clk)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if r, _ := st.Run(c.RunID); r.Outcome != store.OutcomeSuccess {
		t.Fatalf("finished run: %+v", r)
	}
	if r, _ := st.Run(c2.RunID); r.EndedAt != "" {
		t.Fatalf("active lease: %+v", r)
	}
	msgs, _ := st.Messages(s.sid)
	if len(msgs) != 3 || msgs[1].Text != "first" {
		t.Fatalf("messages: %+v", msgs)
	}
}

func TestA33_LeaseLengthAndAttemptLimit(t *testing.T) {
	s := newWriteSetup(t)
	if page := s.get("/settings").Body.String(); !strings.Contains(page, `value="15"`) || !strings.Contains(page, `value="3"`) {
		t.Fatal("defaults are not 15 minutes and 3")
	}
	s.mustPost("/settings", url.Values{"lease_minutes": {"5"}, "attempt_limit": {"1"}, "idle_minutes": {"30"}})
	c := s.mustClaim(s.wk)
	end, _ := time.Parse(time.RFC3339, c.LeaseEnd)
	if !end.Equal(testStart.Add(5 * time.Minute)) {
		t.Fatalf("lease end %s", c.LeaseEnd)
	}
	s.wk.Report(c.RunID, fakeworker.Report{Outcome: "failure", Summary: "x"})
	if task := s.task(c.TaskID); task.State != store.TaskFailed {
		t.Fatalf("task is %s", task.State)
	}
}

func TestA35_RestartGivesActiveLeasesAFullLength(t *testing.T) {
	s := newWriteSetup(t)
	c := s.mustClaim(s.wk)
	s.clk.Advance(13 * time.Minute) // 2 minutes left
	s.st.Close()
	s.clk.Advance(10 * time.Minute) // down for 10 minutes

	st, err := store.Open(s.dir, s.clk)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.ResumeLeases(); err != nil {
		t.Fatal(err)
	}
	st.ExpireLeases()
	run, _ := st.Run(c.RunID)
	if got := store.ParseTime(run.LeaseEnd); got.Before(s.clk.Now().Add(15 * time.Minute)) {
		t.Fatalf("lease ends %s, want at least 15 minutes after restart", run.LeaseEnd)
	}
	task, _ := st.Task(c.TaskID)
	if task.State != store.TaskRunning || task.FailedAttempts != 0 {
		t.Fatalf("task after restart: %+v", task)
	}
}

func TestA43_WorkersPageShowsContactTaskAndAllocation(t *testing.T) {
	s := newWriteSetup(t)
	p2 := s.project("p2")
	vid, _ := s.worker("V", p2)
	s.openSession(p2, vid)
	c := s.mustClaim(s.wk)
	s.clk.Advance(time.Minute)
	page := s.get("/workers").Body.String()
	for _, want := range []string{"2026-12-01T09:00:00.000Z", "/tasks/" + itoa(c.TaskID), "allocated"} {
		if !strings.Contains(page, want) {
			t.Fatalf("workers page lacks %q", want)
		}
	}
	if strings.Count(page, ">allocated<") != 2 {
		t.Fatal("both allocations should show")
	}
}

func TestClaimReplyShape(t *testing.T) {
	// TQ-34 fields every claim carries, decoded as plain JSON.
	s := newWriteSetup(t)
	_, r, _ := s.wk.Claim(0)
	var m map[string]any
	json.Unmarshal(r.Body, &m)
	for _, k := range []string{"kind", "task_id", "run_id", "lease_end", "project", "earlier_runs", "write"} {
		if _, ok := m[k]; !ok {
			t.Fatalf("claim lacks %q: %s", k, r.Body)
		}
	}
}
