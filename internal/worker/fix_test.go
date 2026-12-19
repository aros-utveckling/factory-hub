package worker_test

import (
	"strings"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/store"
)

// addTaskFor adds a ready task of a kind that covers the tests.
func (e *env) addTaskFor(kind string, tests ...int64) int64 {
	e.t.Helper()
	db := e.st // writes take the store's lock: the worker may be claiming
	res, err := db.ExecLocked(`INSERT INTO tasks(kind, project_id, title, brief, criteria, state, priority, created_at)
		VALUES (?, ?, 'Fix the snake', 'The snake does not move', 'T1 passes', 'ready', 3, ?)`, kind, e.pid, store.Stamp(e.clk.Now()))
	if err != nil {
		e.t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	for _, n := range tests {
		if _, err := db.ExecLocked(`INSERT INTO task_tests(task_id, test_id, at) SELECT ?, id, ? FROM tests WHERE project_id = ? AND number = ?`,
			id, store.Stamp(e.clk.Now()), e.pid, n); err != nil {
			e.t.Fatal(err)
		}
	}
	return id
}

// passT1 is a test command that writes a pass for T1 if fixed.txt is
// there.
const passT1 = `test -f fixed.txt && printf '<testsuite><testcase name="T1 the snake moves"/></testsuite>' > "$FACTORY_RESULTS/r.xml"`

func fixDone(test, project string, changed ...map[string]any) map[string]any {
	a := map[string]any{"outcome": "done", "summary": "The snake moves again.", "test_command": test, "changed_tests": changed}
	if changed == nil {
		a["changed_tests"] = []any{}
	}
	if project != "" {
		a["project_test_command"] = project
	}
	return a
}

// C46: the base branch moves while a fix works. The fix starts from the
// base branch, ends on top of the new commit, is tested again, and is
// pushed without force.
func TestC46_FixOnAMovedBaseBranch(t *testing.T) {
	b := newBoxEnv(t)
	gitIn(t, b.repo, "config", "receive.denyCurrentBranch", "updateInstead")
	b.withTests("true", 1)
	start := b.branchTip("main")
	b.boxScript(run{Sh: "while [ ! -e " + b.gateFile() + " ]; do sleep 0.2; done; " + commit("fixed.txt", "fixed", "Fix the snake") + " && git log --format=%H -2",
		Output: fixDone(passT1, "")})
	fix := b.addTaskFor("fix", 1)
	b.start(b.boxConfig())
	b.waitFor("Claude in the box", 90*time.Second, func() bool { return len(b.boxCalls()) > 0 })
	moved := b.repoCommitMain("other.txt", "other work\n")
	b.openGate()
	if st := b.waitState(fix, 2*time.Minute, store.TaskDone, store.TaskFailed).State; st != store.TaskDone {
		t.Fatalf("fix is %s:\n%s", st, b.log.String())
	}
	if !strings.Contains(b.shOut(0), start) {
		t.Errorf("the fix did not start from the base branch's commit %s: %s", start, b.shOut(0))
	}
	tip := b.branchTip("main")
	if parent := strings.TrimSpace(gitIn(t, b.repo, "rev-parse", tip+"^1")); parent != moved {
		t.Errorf("main's tip %s has parent %s, want the moved commit %s", tip, parent, moved)
	}
	if b.fileAt("main", "fixed.txt") != "fixed" || b.fileAt("main", "other.txt") != "other work\n" {
		t.Error("main misses the fix or the other work")
	}
	if n := strings.Count(b.log.String(), "running the fix's test command"); n != 2 {
		t.Errorf("the fix was tested %d times, want 2 (before and after the move)", n)
	}
	b.waitFor("the rescue branch to go", 20*time.Second, func() bool { return b.branchTip("factory/t"+itoa(fix)) == "" })
}

// repoCommitMain commits on main, which is checked out in the repo.
func (b *boxEnv) repoCommitMain(file, text string) string {
	b.t.Helper()
	return b.commitOn("main", file, text)
}

// C48: a fix sets a new project test command that writes no result for
// its test; then its own command fails the test; then both are right.
// The first two go back to Claude with the output and nothing is pushed.
func TestC48_FixTestsChecked(t *testing.T) {
	b := newBoxEnv(t)
	gitIn(t, b.repo, "config", "receive.denyCurrentBranch", "updateInstead")
	b.withTests("true", 1)
	start := b.branchTip("main")
	failT1 := `printf '<testsuite><testcase name="T1 the snake moves"><failure message="still stuck"/></testcase></testsuite>' > "$FACTORY_RESULTS/r.xml"`
	b.boxScript(
		run{Sh: commit("fixed.txt", "fixed", "Fix the snake"), Output: fixDone(passT1, "echo no results here")},
		run{Output: fixDone(failT1, passT1)},
		run{Output: fixDone(passT1, passT1, map[string]any{"test": 1, "reason": "T1 asked for 3 cells, the requirement says 1"})},
	)
	fix := b.addTaskFor("fix", 1)
	b.start(b.boxConfig())
	if st := b.waitState(fix, 3*time.Minute, store.TaskDone, store.TaskFailed).State; st != store.TaskDone {
		t.Fatalf("fix is %s:\n%s", st, b.log.String())
	}
	calls := b.boxCalls()
	if len(calls) != 3 {
		t.Fatalf("%d Claude calls, want 3", len(calls))
	}
	if !strings.Contains(calls[1].Stdin, "gave no result for T1") || !strings.Contains(calls[1].Stdin, "no results here") || !strings.Contains(calls[1].Stdin, "FACTORY_RESULTS") {
		t.Errorf("the first answer's problem: %s", calls[1].Stdin)
	}
	if !strings.Contains(calls[2].Stdin, "Not every covered test passed") || !strings.Contains(calls[2].Stdin, "still stuck") {
		t.Errorf("the second answer's problem: %s", calls[2].Stdin)
	}
	if n := strings.Count(b.log.String(), "pushed "); n != 1 {
		t.Errorf("%d pushes, want 1", n)
	}
	if strings.TrimSpace(gitIn(t, b.repo, "rev-parse", b.branchTip("main")+"^1")) != start || b.fileAt("main", "fixed.txt") != "fixed" {
		t.Error("the fix is not on top of the base branch")
	}
	if p, _ := b.st.Project(b.pid); p.TestCommand != passT1 {
		t.Errorf("project test command %q", p.TestCommand)
	}
	cs, err := b.st.FixTestChanges(fix)
	if err != nil || len(cs) != 1 || !strings.Contains(cs[0].Reason, "requirement says 1") {
		t.Errorf("changed tests: %+v %v", cs, err)
	}
}

// Triage runs read-only, like a plan, and its answer becomes fix tasks
// and reasons why not (RQ-33).
func TestRQ33_TriageRunMakesFixTasks(t *testing.T) {
	e := newEnv(t)
	if err := e.st.CloseSession(e.sid, "user:1"); err != nil {
		t.Fatal(err)
	}
	e.withTests("npm test", 1, 2)
	triage := e.addTaskFor("triage", 1, 2)
	e.script(run{Output: map[string]any{"summary": "One fix, one reason.",
		"fixes":     []any{map[string]any{"title": "Snake does not move", "brief": "move() returns early", "criteria": "T1 passes", "priority": 4, "tests": []int{1}}},
		"add_to":    []any{},
		"not_fixed": []any{map[string]any{"test": 2, "reason": "R1 and R2 disagree on the start length"}}}})
	e.start(e.config())
	if st := e.waitTask(triage, 30*time.Second, store.TaskDone, store.TaskFailed).State; st != store.TaskDone {
		t.Fatalf("triage is %s:\n%s", st, e.log.String())
	}
	calls := e.calls()
	if len(calls) != 1 {
		t.Fatalf("%d Claude calls", len(calls))
	}
	c := calls[0]
	if tools := c.arg("--tools"); strings.Contains(tools, "Bash") || strings.Contains(tools, "Edit") || strings.Contains(tools, "Write") {
		t.Errorf("triage tools %q", tools)
	}
	if !strings.Contains(c.arg("--json-schema"), `"not_fixed"`) || !strings.Contains(c.Stdin, "# Failed tests") || !strings.Contains(c.Stdin, "# Capability list") || !strings.Contains(c.Stdin, "T1") {
		t.Errorf("triage call: schema or prompt is wrong")
	}
	queue, err := e.st.BugfixQueue(e.pid)
	if err != nil || len(queue) != 1 || queue[0].Title != "Snake does not move" {
		t.Fatalf("bugfix queue: %+v %v", queue, err)
	}
	var reason string
	if err := e.st.DB().QueryRow(`SELECT r.reason FROM triage_reasons r JOIN tests t ON t.id = r.test_id WHERE t.number = 2`).Scan(&reason); err != nil || !strings.Contains(reason, "disagree") {
		t.Fatalf("T2's reason why not: %q %v", reason, err)
	}
}
