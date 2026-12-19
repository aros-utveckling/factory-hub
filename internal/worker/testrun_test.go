package worker_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/store"
	"github.com/aros-utveckling/factory-hub/internal/worker"
)

// withTests adds an approved requirement whose automatic tests have the
// given numbers, makes the worker the project's test worker and sets the
// test command.
func (b *env) withTests(command string, numbers ...int64) {
	b.t.Helper()
	b.withTestsIn(b.pid, command, numbers...)
}

func (b *env) withTestsIn(pid int64, command string, numbers ...int64) {
	b.t.Helper()
	db := b.st // writes take the store's lock
	now := store.Stamp(b.clk.Now())
	res, err := db.ExecLocked(`INSERT INTO requirements(project_id, number, created_at) VALUES (?, 1, ?)`, pid, now)
	if err != nil {
		b.t.Fatal(err)
	}
	rid, _ := res.LastInsertId()
	res, err = db.ExecLocked(`INSERT INTO requirement_versions(requirement_id, version, state, title, body, priority, created_at, created_by, updated_at, updated_by)
		VALUES (?, 1, 'approved', 'Snake', 'The snake moves', 3, ?, 'user:1', ?, 'user:1')`, rid, now, now)
	if err != nil {
		b.t.Fatal(err)
	}
	vid, _ := res.LastInsertId()
	for _, n := range numbers {
		res, err := db.ExecLocked(`INSERT INTO tests(project_id, requirement_id, number) VALUES (?, ?, ?)`, pid, rid, n)
		if err != nil {
			b.t.Fatal(err)
		}
		tid, _ := res.LastInsertId()
		if _, err := db.ExecLocked(`INSERT INTO test_versions(version_id, test_id, title, how, expected, automatic) VALUES (?, ?, 'a test', 'run it', 'it passes', 1)`, vid, tid); err != nil {
			b.t.Fatal(err)
		}
	}
	if err := b.st.SetTestCommand(pid, command, "user:1"); err != nil {
		b.t.Fatal(err)
	}
	if err := b.st.SetTestWorker(pid, b.wid); err != nil {
		b.t.Fatal(err)
	}
}

// mainCommit commits a file on main, which is checked out in the repo.
func (b *boxEnv) mainCommit(file, text string) {
	b.t.Helper()
	os.WriteFile(filepath.Join(b.repo, file), []byte(text), 0o644)
	gitIn(b.t, b.repo, "add", file)
	gitIn(b.t, b.repo, "commit", "-q", "-m", "add "+file)
}

// startTests starts a test run and returns its task.
func (b *boxEnv) startTests() int64 {
	b.t.Helper()
	id, err := b.st.StartTestRun(b.pid, "user:1")
	if err != nil {
		b.t.Fatal(err)
	}
	return id
}

// results waits for the test task to end and returns its results.
func (b *boxEnv) results(task int64, d time.Duration) map[int64]store.RunResult {
	b.t.Helper()
	b.waitState(task, d, store.TaskDone, store.TaskFailed, store.TaskCancelled)
	rs := b.runs(task)
	out := map[int64]store.RunResult{}
	results, err := b.st.RunResults(rs[len(rs)-1].ID)
	if err != nil {
		b.t.Fatal(err)
	}
	for _, r := range results {
		out[r.Number] = r
	}
	return out
}

func wantResults(t *testing.T, got map[int64]store.RunResult, want map[int64]string) {
	t.Helper()
	for n, w := range want {
		if got[n].Result != w {
			t.Errorf("T%d: %s, want %s; log: %s", n, got[n].Result, w, got[n].Log)
		}
	}
	if len(got) != len(want) {
		t.Errorf("%d results, want %d", len(got), len(want))
	}
}

const junitC42 = `#!/bin/sh
mkdir -p "$FACTORY_RESULTS/sub"
cat > "$FACTORY_RESULTS/a.xml" <<'X'
<?xml version="1.0" encoding="UTF-8"?>
<testsuites><testsuite name="unit">
<testcase classname="unit" name="T1 one passing case"/>
<testcase name="T2 first case passes"/>
<testcase name="T2 second case fails"><failure message="expected 3, got 4">at game.js:10</failure></testcase>
<testcase name="T3 is skipped"><skipped/></testcase>
<testcase name="T4 errors"><error message="TypeError: x is undefined"/></testcase>
<testcase name="T14 passes"/>
<testcase name="T13x is not a case of T 13"/>
<testcase name="TestT13_also_not_a_whole_word"/>
</testsuite></testsuites>
X
{ echo '<testsuites><testsuite><testcase name="T1 fails in the big file"><failure message="big"/></testcase><system-out>'
  head -c 1100000 /dev/zero | tr '\0' 'a'
  echo '</system-out></testsuite></testsuites>'; } > "$FACTORY_RESULTS/sub/big.xml"
ln -s /etc/passwd "$FACTORY_RESULTS/link.xml"
echo "some tests failed"
exit 1
`

// C42: results from JUnit files, one per test, with the size limit.
func TestC42_ResultsFromJUnitFiles(t *testing.T) {
	b := newBoxEnv(t)
	b.mainCommit("results.sh", junitC42)
	b.withTests("sh results.sh", 1, 2, 3, 4, 13, 14)
	b.start(b.boxConfig())
	task := b.startTests()
	got := b.results(task, 2*time.Minute)
	wantResults(t, got, map[int64]string{1: "pass", 2: "fail", 3: "blocked", 4: "blocked", 13: "blocked", 14: "pass"})
	if !strings.Contains(got[2].Log, "expected 3, got 4") || !strings.Contains(got[4].Log, "TypeError") {
		t.Errorf("logs miss the messages: %q %q", got[2].Log, got[4].Log)
	}
	if !strings.Contains(got[13].Log, "Missing") || !strings.Contains(got[13].Log, "big.xml was refused") {
		t.Errorf("T13's log: %q", got[13].Log)
	}
	if len(b.boxCalls()) != 0 {
		t.Error("Claude ran")
	}
}

// C43: time runs out after T1's result is written; then the command uses
// all the box's memory.
func TestC43_TimeAndMemoryRunOut(t *testing.T) {
	b := newBoxEnv(t)
	b.limits["test_run_limit"] = "1m"
	b.limits["test_memory"] = "300m"
	b.writeSettings()
	b.mainCommit("t1.sh", `#!/bin/sh
printf '<testsuite><testcase name="T1 passes"/></testsuite>' > "$FACTORY_RESULTS/t1.xml"
`)
	b.withTests("sh t1.sh && sleep 600", 1, 2)
	b.start(b.boxConfig())
	got := b.results(b.startTests(), 4*time.Minute)
	wantResults(t, got, map[int64]string{1: "pass", 2: "blocked"})
	if !strings.Contains(got[2].Log, "Time ran out") {
		t.Errorf("T2's log: %q", got[2].Log)
	}

	if err := b.st.SetTestCommand(b.pid, `sh t1.sh && node -e 'const a=[]; for(;;) a.push(Buffer.alloc(1e7, 1))'`, "user:1"); err != nil {
		t.Fatal(err)
	}
	got = b.results(b.startTests(), 3*time.Minute)
	wantResults(t, got, map[int64]string{1: "pass", 2: "blocked"})
	if !strings.Contains(got[2].Log, "ran out of memory") {
		t.Errorf("T2's log: %q", got[2].Log)
	}
}

// C44: a test run beside a build in its box; then the service stops and
// both are given back within 30 seconds.
func TestC44_TestBesideBuildThenStop(t *testing.T) {
	b := newBoxEnv(t, run{Sh: "while [ ! -e " + b0gate + " ]; do sleep 0.2; done", Output: doneAnswer("true")})
	b.withTests("sleep 600", 1)
	defer func() {
		if t.Failed() {
			t.Log(b.log.String())
		}
	}()
	stop := b.start(b.boxConfig())
	_, ids := b.epic("epic/e1", "First")
	b.waitFor("the build's box", 90*time.Second, func() bool { return len(b.boxCalls()) > 0 })
	task := b.startTests()
	b.waitFor("the test box", 90*time.Second, func() bool { return b.logHas("testing ") && len(b.labelled()) >= 2 })
	begin := time.Now()
	stop()
	if d := time.Since(begin); d > 30*time.Second {
		t.Errorf("stopping took %s", d)
	}
	for _, id := range []int64{ids[0], task} {
		rs := b.runs(id)
		if len(rs) != 1 || rs[0].Outcome != "given_back" {
			t.Errorf("task %d: runs %+v", id, rs)
		}
	}
	if b.task(task).State != store.TaskReady {
		t.Errorf("the test task is %s", b.task(task).State)
	}
}

const b0gate = "/opt/fake/never"

// C45: the repo can't be reached, then the container engine is stopped.
// Both times the test task is given back with the reason, without
// results.
func TestC45_NoRepoOrNoBoxGivesBack(t *testing.T) {
	b := newBoxEnv(t)
	flags := t.TempDir()
	podman := filepath.Join(flags, "podman")
	os.WriteFile(podman, []byte(`#!/bin/sh
d=$(dirname "$0")
if [ -e "$d/down" ] && [ "$1" = run ]; then echo "Error: unable to connect to Podman socket: connection refused" >&2; exit 125; fi
exec podman "$@"
`), 0o755)
	b.withTests("true", 1)
	b.start(b.boxConfig(worker.EnvPodman, podman))
	b.waitFor("the box check", 60*time.Second, func() bool { return b.logHas("is ready") })

	// The repo can't be reached while it is moved away.
	if err := os.Rename(b.repo, b.repo+".away"); err != nil {
		t.Fatal(err)
	}
	task := b.startTests()
	b.waitFor("a give back", 60*time.Second, func() bool { rs := b.runs(task); return len(rs) > 0 && rs[0].Outcome != "" })
	r := b.runs(task)[0]
	if r.Outcome != "given_back" || !strings.Contains(r.GiveBackReason, "could not update the project's repo") {
		t.Fatalf("first run: %s %q", r.Outcome, r.GiveBackReason)
	}
	if err := os.Rename(b.repo+".away", b.repo); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(flags, "down"), nil, 0o644)
	b.clk.Advance(20 * time.Minute)
	b.waitFor("a second give back", 60*time.Second, func() bool { rs := b.runs(task); return len(rs) > 1 && rs[1].Outcome != "" })
	r = b.runs(task)[1]
	if r.Outcome != "given_back" || !strings.Contains(r.GiveBackReason, "unable to connect") {
		t.Fatalf("second run: %s %q", r.Outcome, r.GiveBackReason)
	}
	var n int
	b.st.DB().QueryRow(`SELECT COUNT(*) FROM test_results`).Scan(&n)
	if n != 0 {
		t.Errorf("%d results were kept", n)
	}
}

// C18: with usage spent, a test task is still done, without Claude.
func TestC18_TestsRunWhileUsageIsSpent(t *testing.T) {
	b := newBoxEnv(t)
	os.MkdirAll(filepath.Join(b.dir, "state"), 0o700)
	pz, _ := json.Marshal(map[string]any{"until": b.clk.Now().Add(3 * time.Hour), "reason": "Claude usage limit reached", "shown": true})
	os.WriteFile(filepath.Join(b.dir, "state", "pause.json"), pz, 0o600)
	b.mainCommit("t1.sh", `#!/bin/sh
printf '<testsuite><testcase name="T1 passes"/></testsuite>' > "$FACTORY_RESULTS/t1.xml"
`)
	b.withTests("sh t1.sh", 1)
	b.start(b.boxConfig())
	wantResults(t, b.results(b.startTests(), 2*time.Minute), map[int64]string{1: "pass"})
	if len(b.boxCalls()) != 0 || len(b.calls()) > 1 {
		t.Errorf("Claude ran: %d box calls, %d host calls", len(b.boxCalls()), len(b.calls()))
	}
	if !b.logHas("a build box (memory 2g) and a test box (test_memory 4g) may together use 6.0 GiB") {
		t.Error("the start log does not say what the two boxes may use")
	}
}

// TQ-61 in the worker: a project whose box is broken gives its test task
// back with a time; the test loop goes on with the other project at once
// and does not sleep for all projects. After that time the hub hands the
// broken project's task out again.
func TestTQ61_BrokenBoxHoldsUpOnlyItsProject(t *testing.T) {
	b := newBoxEnv(t)
	b.mainCommit("t1.sh", `#!/bin/sh
printf '<testsuite><testcase name="T1 passes"/></testsuite>' > "$FACTORY_RESULTS/t1.xml"
`)
	b.withTests("sh t1.sh", 1)
	repo2 := gitRepo(t, map[string]string{"README.md": "the other project\n"})
	p2, err := b.st.CreateProject(store.Project{Name: "broken", RepoURL: repo2, BaseBranch: "main", TestApproach: "unit tests"})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.st.SetWorkerAccess(b.wid, nil, []int64{b.pid, p2}); err != nil {
		t.Fatal(err)
	}
	b.withTestsIn(p2, "true", 1)
	b.more = append(b.more, map[string]any{"project_id": p2, "repo": repo2, "image": boxImage, "allow_hosts": []string{},
		"claude": "/opt/fake/missing", "test_mount": b.fake})
	b.writeSettings()
	b.start(b.boxConfig())
	b.waitFor("the box checks", 60*time.Second, func() bool { return b.logHas("is ready") && b.logHas("can't be used") })

	broken, err := b.st.StartTestRun(p2, "user:1")
	if err != nil {
		t.Fatal(err)
	}
	b.clk.Advance(time.Second)
	gaveBack := b.clk.Now()
	wantResults(t, b.results(b.startTests(), 2*time.Minute), map[int64]string{1: "pass"})
	rs := b.runs(broken)
	if len(rs) != 1 || rs[0].Outcome != "given_back" || !strings.Contains(rs[0].GiveBackReason, "start check") {
		t.Fatalf("the broken project's runs: %+v", rs)
	}
	if at, err := time.Parse(time.RFC3339, rs[0].AvailableAt); err != nil || at.Sub(gaveBack) < 59*time.Minute {
		t.Fatalf("given back until %q", rs[0].AvailableAt)
	}
	b.clk.Advance(61 * time.Minute)
	b.waitFor("the broken project's task again", 60*time.Second, func() bool { rs := b.runs(broken); return len(rs) == 2 && rs[1].Outcome != "" })
}
