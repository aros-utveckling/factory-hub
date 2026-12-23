package worker_test

import (
	"path/filepath"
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
	return map[string]any{"summary": "reviewed", "findings": findings, "changes": "it adds a", "found": "nothing", "fixed": "nothing yet", "left": "nothing",
		"check_yourself": "open a", "no_screenshots": "nothing visible changed", "ask_file_notes": []map[string]string{}, "tried": map[string]string{
			"untested_cases": "odd inputs", "false_passes": "a failing run", "weakened_tests": "read the test diffs",
			"broken_rules": "read reqs/", "outside_changes": "read the diff against base", "upgrade": "an old database"}}
}

// allTasks lists the project's tasks.
func (b *boxEnv) allTasks() []store.Task {
	b.t.Helper()
	ts, err := b.st.Tasks(b.pid)
	if err != nil {
		b.t.Fatal(err)
	}
	return ts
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

// finding is one review finding with its proof.
func finding(severity, text, command, result string) map[string]any {
	f := map[string]any{"severity": severity, "text": text}
	if command != "" || result != "" {
		f["proof"] = map[string]string{"command": command, "result": result}
	}
	return f
}

// finishedReview builds the epic, then waits for its review task to be done
// and returns the stored review.
func (b *boxEnv) finishedReview(branch string) (int64, store.ReviewReport) {
	b.t.Helper()
	eid, _, rt := b.buildAndReview(branch)
	if rt.State != store.TaskDone {
		b.t.Fatalf("review task is %s\n%s", rt.State, b.log.String())
	}
	rr, err := b.st.EpicReview(eid)
	if err != nil {
		b.t.Fatal(err)
	}
	return eid, rr
}

func TestReviewProof(t *testing.T) {
	needSocket(t)

	t.Run("T18: the reviewer can run the tests in its box", func(t *testing.T) {
		out := finding("minor", "ran the tests", "sh -c 'echo suite-says-ok-4711'", "{{sh}}")
		b := newStandInEnv(t, run{Sh: commit("a.txt", "a", "add a"), Output: doneAnswer("test -f a.txt")},
			run{Sh: "sh -c 'echo suite-says-ok-4711'", Output: fullReview(out)})
		_, rr := b.finishedReview("epic/e1-t18")
		if len(rr.Findings) != 1 || !strings.Contains(rr.Findings[0].ProofResult, "suite-says-ok-4711") {
			t.Errorf("the finding's proof lacks the test output: %+v", rr.Findings)
		}
	})

	t.Run("T34: the box holds the commit under review and the base branch", func(t *testing.T) {
		script := `echo "HEAD=$(git rev-parse HEAD)"; git diff "$(git for-each-ref --format='%(refname)' | grep '/base$' | head -1)...HEAD"`
		f := finding("minor", "recorded the box", script, "{{sh}}")
		b := newStandInEnv(t, run{Sh: commit("a.txt", "a", "add a"), Output: doneAnswer("test -f a.txt")},
			run{Sh: script, Output: fullReview(f)})
		eid, rr := b.finishedReview("epic/e1-t34")
		if len(rr.Findings) != 1 {
			t.Fatalf("findings: %+v", rr.Findings)
		}
		got := rr.Findings[0].ProofResult
		commitID := b.reviewTask(eid).ReviewCommit
		if commitID == "" || !strings.HasPrefix(got, "HEAD="+commitID+"\n") {
			t.Errorf("the recorded commit is not %q:\n%s", commitID, got)
		}
		want := gitIn(t, b.repo, "diff", "main...epic/e1-t34")
		if want == "" || strings.TrimSpace(strings.TrimPrefix(got, "HEAD="+commitID+"\n")) != strings.TrimSpace(want) {
			t.Errorf("the recorded diff differs from the epic's changes:\n%s\nwant:\n%s", got, want)
		}
	})

	t.Run("T20: a missing area is refused", func(t *testing.T) {
		bad := fullReview()
		bad["tried"].(map[string]string)["weakened_tests"] = ""
		b := newStandInEnv(t, run{Sh: commit("a.txt", "a", "add a"), Output: doneAnswer("test -f a.txt")},
			run{Output: bad}, run{Output: fullReview()})
		// The stand-in's fake Claude runs on the host, so the gate is a host path.
		b.boxScript(run{Sh: commit("a.txt", "a", "add a"), Output: doneAnswer("test -f a.txt")},
			run{Output: bad}, run{WaitFile: filepath.Join(b.fake, "go"), Output: fullReview()})
		eid, ids := b.epic("epic/e1-t20", "First")
		b.start(b.boxConfig())
		b.waitState(ids[0], 60*time.Second, store.TaskDone, store.TaskFailed)
		rid := b.waitReviewTask(eid)
		b.waitFor("the correction call", 60*time.Second, func() bool { return len(b.boxCalls()) >= 3 })
		calls := b.boxCalls()
		if !strings.Contains(calls[2].Stdin, "weakened tests") {
			t.Errorf("the correction does not name the area:\n%s", calls[2].Stdin)
		}
		if st := b.task(rid).State; st != store.TaskRunning {
			t.Errorf("the review task is %s, want running", st)
		}
		for _, r := range b.runs(rid) {
			if r.EndedAt != "" || r.Outcome != "" {
				t.Errorf("the run has a report: %+v", r)
			}
		}
		if rr, _ := b.st.EpicReview(eid); rr.Tried != nil {
			t.Errorf("a refused report was stored: %+v", rr)
		}
		b.openGate()
		if rt := b.waitState(rid, 60*time.Second, store.TaskDone, store.TaskFailed); rt.State != store.TaskDone {
			t.Errorf("the corrected review ended %s\n%s", rt.State, b.log.String())
		}
	})

	t.Run("T21: no proof means minor", func(t *testing.T) {
		full := finding("blocking", "has proof", "make test", "FAIL")
		bare := finding("blocking", "no command", "", "something happened")
		b := newStandInEnv(t, run{Sh: commit("a.txt", "a", "add a"), Output: doneAnswer("test -f a.txt")},
			run{Output: fullReview(full, bare)})
		// A blocking finding makes a fix task and the epic stays active (R6):
		// wait for the review task, not for the epic's review state.
		eid, ids := b.epic("epic/e1-t21", "First")
		b.start(b.boxConfig())
		b.waitState(ids[0], 60*time.Second, store.TaskDone, store.TaskFailed)
		b.waitFor("the review to be done", 60*time.Second, func() bool {
			for _, tk := range b.allTasks() {
				if tk.Kind == store.KindReview && tk.EpicID == eid && tk.State == store.TaskDone {
					return true
				}
			}
			return false
		})
		rr, err := b.st.EpicReview(eid)
		if err != nil {
			t.Fatal(err)
		}
		if len(rr.Findings) != 2 {
			t.Fatalf("findings: %+v", rr.Findings)
		}
		if rr.Findings[0].Severity != "blocking" || rr.Findings[1].Severity != "minor" || !rr.Findings[1].Downgraded {
			t.Errorf("severities: %+v", rr.Findings)
		}
	})
}

func TestReviewSummaryT28(t *testing.T) {
	needSocket(t)

	t.Run("T28: missing parts are refused", func(t *testing.T) {
		build := run{Sh: commit("reqs-a.txt", "a", "add a") + " && mkdir -p reqs && printf one > reqs/one.md && printf two > reqs/two.md && git add reqs && git commit -qm 'ask files'", Output: doneAnswer("test -f reqs/one.md")}
		note := func(p string) map[string]string {
			return map[string]string{"path": p, "explanation": "plain words about " + p}
		}
		noCheck := fullReview()
		noCheck["check_yourself"] = ""
		noCheck["ask_file_notes"] = []map[string]string{note("reqs/one.md"), note("reqs/two.md")}
		oneNote := fullReview()
		oneNote["ask_file_notes"] = []map[string]string{note("reqs/one.md")}
		full := fullReview()
		full["ask_file_notes"] = []map[string]string{note("reqs/one.md"), note("reqs/two.md")}
		b := newStandInEnv(t, build, run{Output: noCheck})
		b.box["ask_paths"] = []string{"reqs"}
		b.writeSettings()
		b.boxScript(build, run{Output: noCheck}, run{Output: oneNote}, run{WaitFile: filepath.Join(b.fake, "go"), Output: full})
		eid, ids := b.epic("epic/e1-t28", "First")
		b.start(b.boxConfig())
		b.waitState(ids[0], 60*time.Second, store.TaskDone, store.TaskFailed)
		rid := b.waitReviewTask(eid)
		b.waitFor("two corrections", 60*time.Second, func() bool { return len(b.boxCalls()) >= 4 })
		calls := b.boxCalls()
		if !strings.Contains(calls[2].Stdin, "check_yourself") {
			t.Errorf("the first correction does not name the part:\n%s", calls[2].Stdin)
		}
		if !strings.Contains(calls[3].Stdin, "reqs/two.md") {
			t.Errorf("the second correction does not name the path:\n%s", calls[3].Stdin)
		}
		if !strings.Contains(calls[1].Stdin, "reqs/one.md") {
			t.Errorf("the review prompt does not list the ask files:\n%s", calls[1].Stdin)
		}
		if st := b.task(rid).State; st != store.TaskRunning {
			t.Errorf("the review task is %s, want running", st)
		}
		for _, r := range b.runs(rid) {
			if r.EndedAt != "" || r.Outcome != "" {
				t.Errorf("the run has a report: %+v", r)
			}
		}
		b.openGate()
		if rt := b.waitState(rid, 60*time.Second, store.TaskDone, store.TaskFailed); rt.State != store.TaskDone {
			t.Errorf("the full review ended %s\n%s", rt.State, b.log.String())
		}
	})
}
