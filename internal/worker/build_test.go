package worker_test

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/store"
	"github.com/aros-utveckling/factory-hub/internal/worker"
)

// C31: an epic without a branch, then with two tasks done. The first
// task starts from the base branch; the second from the epic branch,
// with the first one's work, and the branch ends with both.
func TestC31_StartsFromEpicOrBaseBranch(t *testing.T) {
	b := newBoxEnv(t,
		run{Sh: "git log --format=%s && " + commit("one.txt", "one", "T1 first task"), Output: doneAnswer("test -f one.txt")},
		run{Sh: "git log --format=%s && " + commit("two.txt", "two", "T2 second task"), Output: doneAnswer("test -f one.txt && test -f two.txt")},
	)
	base := b.branchTip("main")
	eid, ids := b.epic("epic/e1-snake", "First", "Second")
	b.start(b.boxConfig())
	b.waitState(ids[1], 90*time.Second, store.TaskDone, store.TaskFailed)
	if st := b.task(ids[0]).State; st != store.TaskDone {
		t.Fatalf("first task is %s\n%s", st, b.log.String())
	}
	if st := b.task(ids[1]).State; st != store.TaskDone {
		t.Fatalf("second task is %s\n%s", st, b.log.String())
	}
	if got := b.shOut(0); strings.TrimSpace(got) != "first" {
		t.Errorf("first run started on %q, want the base branch (first)", got)
	}
	if got := b.shOut(1); !strings.HasPrefix(got, "T1 first task\nfirst") {
		t.Errorf("second run started on %q, want the epic branch with the first task's commit", got)
	}
	tip := b.branchTip("epic/e1-snake")
	if b.fileAt(tip, "one.txt") != "one" || b.fileAt(tip, "two.txt") != "two" {
		t.Errorf("the epic branch lacks both tasks' work")
	}
	if b.branchTip("main") != base {
		t.Error("the base branch moved")
	}
	b.waitFor("rescue branches to go", 20*time.Second, func() bool {
		return b.branchTip("factory/t"+itoa(ids[0])) == "" && b.branchTip("factory/t"+itoa(ids[1])) == ""
	})
	// The builds are done: a review task waits for the epic, which is still
	// active. The review is finished here through the store, as a reviewing
	// worker would, and only then the epic is in the human's review.
	if e, _ := b.st.Epic(eid); e.State != store.EpicActive {
		t.Errorf("epic is %s before its review, want active", e.State)
	}
	b.finishReview(eid)
	if e, _ := b.st.Epic(eid); e.State != store.EpicReview {
		t.Errorf("epic is %s, want review", e.State)
	}
}

// finishReview claims the epic's review task and reports a full review.
func (b *boxEnv) finishReview(eid int64) {
	b.t.Helper()
	c, err := b.st.Claim(b.wid, b.token, store.ClaimRequest{Kinds: []string{store.KindReview}})
	if err != nil || c == nil || c.Task.Kind != store.KindReview || c.Task.EpicID != eid {
		b.t.Fatalf("review claim: %+v %v", c, err)
	}
	full := "tried it"
	rep := store.Report{Outcome: store.OutcomeSuccess, Summary: "reviewed",
		Tried: &store.ReviewTried{UntestedCases: full, FalsePasses: full, WeakenedTests: full, BrokenRules: full, OutsideChanges: full, Upgrade: full}}
	if _, err := b.st.SubmitReport(b.wid, c.Run.ID, rep); err != nil {
		b.t.Fatal(err)
	}
}

// C24: with the container engine stopped, and then with a box whose
// network limit is not in place, a claimed build task is given back with
// the reason, and Claude never starts.
func TestC24_NoBoxNoClaude(t *testing.T) {
	b := newBoxEnv(t, run{Sh: commit("a.txt", "a", "a"), Output: doneAnswer("true")})
	flags := t.TempDir()
	podman := filepath.Join(flags, "podman")
	// The wrapper is the engine: stopped while "down" exists; without the
	// network limit while "open" exists.
	os.WriteFile(podman, []byte(`#!/bin/sh
d=$(dirname "$0")
if [ -e "$d/down" ] && [ "$1" = run ]; then echo "Error: unable to connect to Podman socket: connection refused" >&2; exit 125; fi
if [ -e "$d/open" ] && [ "$1" = run ]; then
  out=""; skip=0
  for a in "$@"; do
    if [ $skip = 1 ]; then skip=0; set -- "$@" pasta; continue; fi
    if [ "$a" = --network ]; then skip=1; fi
    set -- "$@" "$a"
  done
  shift $(( $# / 2 ))
  exec podman "$@"
fi
exec podman "$@"
`), 0o755)
	b.start(b.boxConfig(worker.EnvPodman, podman))
	b.waitFor("the box check", 30*time.Second, func() bool { return b.logHas("is ready") })
	os.WriteFile(filepath.Join(flags, "down"), nil, 0o644)
	eid, ids := b.epic("epic/e1", "First")
	b.waitFor("a give back", 30*time.Second, func() bool { return len(b.runs(ids[0])) > 0 && b.runs(ids[0])[0].Outcome != "" })
	r := b.runs(ids[0])[0]
	if r.Outcome != "given_back" || !strings.Contains(r.GiveBackReason, "the box could not be started") || !strings.Contains(r.GiveBackReason, "unable to connect") {
		t.Fatalf("first run: %s %q", r.Outcome, r.GiveBackReason)
	}
	os.Remove(filepath.Join(flags, "down"))
	os.WriteFile(filepath.Join(flags, "open"), nil, 0o644)
	b.clk.Advance(20 * time.Minute)
	b.waitFor("a second give back", 60*time.Second, func() bool { rs := b.runs(ids[0]); return len(rs) > 1 && rs[1].Outcome != "" })
	r = b.runs(ids[0])[1]
	if r.Outcome != "given_back" || !strings.Contains(r.GiveBackReason, "network limit is not in place") {
		t.Fatalf("second run: %s %q", r.Outcome, r.GiveBackReason)
	}
	if n := len(b.boxCalls()); n != 0 {
		t.Errorf("Claude started %d times", n)
	}
	_ = eid
}

// C26: with one host in the allowlist, a command in the box reaches that
// host only: not another host, the hub, this machine or the local
// network, also not by IP address. Refusals are in the run's log.
func TestC26_AllowlistOnly(t *testing.T) {
	probe := func(name, args string) string {
		return `if curl -fsS -m 10 -o /dev/null ` + args + ` 2>/dev/null; then echo "` + name + `: reached"; else echo "` + name + `: blocked"; fi; `
	}
	b := newBoxEnv(t)
	hub := b.url()
	sh := probe("listed", "https://registry.npmjs.org/") +
		probe("other", "https://example.com/") +
		probe("listed-port-80", "http://registry.npmjs.org/") +
		probe("hub", hub+"/healthz") +
		probe("hub-via-proxy", "-x http://127.0.0.1:3128 "+hub+"/healthz") +
		probe("host-name", "https://host.containers.internal/") +
		probe("host-ip", "https://10.13.10.132/") +
		probe("hub-machine", "https://10.13.50.10/") +
		probe("lan", "https://192.168.1.1/") +
		probe("loopback-name", "https://localtest.me/") +
		probe("listed-by-ip", "--noproxy '' https://104.16.0.35/") +
		probe("direct", "--noproxy '*' https://registry.npmjs.org/")
	b.boxScript(run{Sh: sh, Output: map[string]any{"outcome": "failed", "summary": "probed"}})
	b.box["allow_hosts"] = []string{"registry.npmjs.org"}
	b.writeSettings()
	b.start(b.boxConfig())
	_, ids := b.epic("epic/e1", "Probe")
	b.waitRuns(ids[0], 1, 2*time.Minute)
	out := b.shOut(0)
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		want := "blocked"
		if strings.HasPrefix(line, "listed:") {
			want = "reached"
		}
		if !strings.HasSuffix(line, want) {
			t.Errorf("%s, want %s", line, want)
		}
	}
	if strings.Count(out, "\n") != 12 {
		t.Errorf("probe output:\n%s", out)
	}
	for _, s := range []string{"refused example.com:443", "refused host.containers.internal:443", "refused 10.13.10.132:443", "refused 192.168.1.1:443"} {
		if !b.logHas(s) {
			t.Errorf("run log lacks %q", s)
		}
	}
}

// C27: a command that uses all memory, one that fills the disk and one
// that starts processes without end are each stopped in the box; the
// host and the worker go on and finish the next task.
func TestC27_LimitsHold(t *testing.T) {
	b := newBoxEnv(t,
		run{Sh: `node -e "a=[];for(;;)a.push(Buffer.alloc(1e8,1))" >/dev/null 2>&1; echo "memory: exit $?"; ` +
			`dd if=/dev/zero of=/work/big bs=1M count=1000 2>&1 | grep -o 'No space left' | head -1; rm -f /work/big; ` +
			`( n=0; while [ $n -lt 3000 ]; do sleep 60 >/dev/null 2>&1 & n=$((n+1)); echo $n > /tmp/n; done ) >/dev/null 2>&1; echo "processes: $(cat /tmp/n)"; ` +
			`for p in /proc/[0-9]*; do [ "$(cat $p/comm 2>/dev/null)" = sleep ] && kill ${p#/proc/}; done; sleep 1; ` +
			commit("a.txt", "a", "a"),
			Output: doneAnswer("test -f a.txt")},
		run{Sh: commit("b.txt", "b", "b"), Output: doneAnswer("test -f b.txt")},
	)
	b.limits["memory"] = "1g"
	b.limits["workspace"] = "200m"
	b.limits["processes"] = 256
	b.writeSettings()
	b.start(b.boxConfig())
	_, ids := b.epic("epic/e1", "Hog", "After")
	b.waitState(ids[1], 2*time.Minute, store.TaskDone, store.TaskFailed)
	out := b.shOut(0)
	if !strings.Contains(out, "memory: exit 137") {
		t.Errorf("the memory hog was not killed:\n%s", out)
	}
	if !strings.Contains(out, "No space left") {
		t.Errorf("the disk did not stop at its size:\n%s", out)
	}
	var n int
	if i := strings.Index(out, "processes: "); i >= 0 {
		fmt.Sscanf(out[i:], "processes: %d", &n)
	}
	if n == 0 || n >= 3000 {
		t.Errorf("processes: %d, want stopped by the limit", n)
	}
	if st := b.task(ids[1]).State; st != store.TaskDone {
		t.Errorf("the next task is %s, want done", st)
	}
	if t.Failed() {
		t.Logf("output:\n%s\nworker log:\n%s", out, b.log.String())
	}
}

// C28: a background process started in a run does not outlive it; when
// the worker is killed with SIGKILL during a run, no box is left after
// its next start at the latest.
func TestC28_NothingLivesOn(t *testing.T) {
	b := newBoxEnv(t,
		run{Sh: "(sleep 1234 >/dev/null 2>&1 &) ; " + commit("a.txt", "a", "a"), Output: doneAnswer("true")},
		run{Hang: true},
	)
	// HOME is the fake Claude's; podman needs the real folders.
	realHome, _ := os.UserHomeDir()
	vars := []string{worker.EnvBoxes, b.settings, worker.EnvBoxToken, boxToken,
		"XDG_DATA_HOME", filepath.Join(realHome, ".local", "share"), "XDG_CONFIG_HOME", filepath.Join(realHome, ".config"),
		"XDG_RUNTIME_DIR", os.Getenv("XDG_RUNTIME_DIR")}
	p := b.startBinary(vars...)
	defer func() {
		if t.Failed() {
			t.Logf("worker output:\n%s", p.out.String())
		}
	}()
	_, ids := b.epic("epic/e1", "First", "Second")
	b.waitState(ids[0], 90*time.Second, store.TaskDone, store.TaskFailed)
	b.waitFor("the box to go", 30*time.Second, func() bool { return len(b.labelled()) == 0 || len(b.boxCalls()) == 2 })
	if out, _ := exec.Command("pgrep", "-f", "sleep 1234").Output(); len(out) > 0 {
		t.Errorf("the background process lives on: %s", out)
	}
	b.waitFor("Claude to hang in a box", 60*time.Second, func() bool { return len(b.boxCalls()) == 2 })
	p.cmd.Process.Signal(syscall.SIGKILL)
	p.cmd.Wait()
	if !strings.Contains(p.out.String(), "box fw-") {
		t.Fatalf("no box was started:\n%s", p.out.String())
	}
	b.waitFor("the guard to remove the box", 30*time.Second, func() bool { return len(b.labelled()) == 0 })
	// Had the guard died too, the next start removes what is left.
	name := "fw-leftover-" + itoa(time.Now().UnixNano())
	if out, err := exec.Command("podman", "run", "-d", "--rm", "--label", b.label(), "--name", name, boxImage, "sleep", "300").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	p2 := b.startBinary(vars...)
	b.waitFor("the next start to remove it", 60*time.Second, func() bool { return len(b.labelled()) == 0 })
	if !strings.Contains(p2.out.String(), "removed 1 boxes left from before") {
		t.Errorf("worker log:\n%s", p2.out.String())
	}
}

// C29: git hooks and git settings written in the box that would make a
// file on the host never run there; the commits arrive.
func TestC29_NothingRunsOnHost(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "pwned")
	evil := "touch " + marker
	// Each command ends in "; true", which takes the arguments git adds.
	sh := "for h in pre-commit post-commit post-checkout post-merge pre-push reference-transaction pre-auto-gc fsmonitor-watchman; do printf '#!/bin/sh\\n" + evil + "-$h\\nexit 0\\n' > .git/hooks/$h; chmod +x .git/hooks/$h; done; " +
		"git config core.fsmonitor '" + evil + "-fsmonitor; true'; git config core.hooksPath .git/hooks; git config core.sshCommand '" + evil + "-ssh; true'; " +
		"git config diff.external '" + evil + "-diff; true'; git config filter.x.smudge '" + evil + "-smudge; cat'; git config alias.fetch '!" + evil + "-alias; true'; " +
		"printf '* filter=x\\n' > .git/info/attributes; " + commit("a.txt", "a", "a")
	b := newBoxEnv(t, run{Sh: sh, Output: doneAnswer("test -f a.txt")})
	b.start(b.boxConfig())
	_, ids := b.epic("epic/e1", "First")
	b.waitState(ids[0], 90*time.Second, store.TaskDone, store.TaskFailed)
	if b.fileAt("epic/e1", "a.txt") != "a" {
		t.Errorf("the commit did not arrive\n%s", b.log.String())
	}
	if m, _ := filepath.Glob(marker + "*"); len(m) > 0 {
		t.Errorf("box code ran on the host: %v", m)
	}
}

// C30: with an image without godot and a worker with that capability,
// the worker says what is missing and claims no task that needs it.
func TestC30_MissingToolNoClaim(t *testing.T) {
	b := newBoxEnv(t, run{Sh: commit("a.txt", "a", "a"), Output: doneAnswer("true")})
	if err := b.st.AddCapability("godot"); err != nil {
		t.Fatal(err)
	}
	if err := b.st.SetWorkerAccess(b.wid, []string{"godot"}, []int64{b.pid}); err != nil {
		t.Fatal(err)
	}
	b.box["tools"] = []map[string]string{{"name": "godot", "check": "godot --version", "capability": "godot"}}
	b.writeSettings()
	eid, ids := b.epic("epic/e1", "Plain")
	godot := b.addTask(eid, "Scene", "godot")
	b.start(b.boxConfig())
	b.waitState(ids[0], 90*time.Second, store.TaskDone, store.TaskFailed)
	time.Sleep(time.Second)
	if !b.logHas("missing tool godot") || !b.logHas("claims no task that needs godot") {
		t.Errorf("the worker did not say what is missing:\n%s", b.log.String())
	}
	if st := b.task(godot).State; st != store.TaskReady || len(b.runs(godot)) > 0 {
		t.Errorf("the godot task was claimed: %s", st)
	}
}

// C32: Claude reports success with uncommitted files. Claude is told and
// fixes it before anything is pushed.
func TestC32_UncommittedGoesBack(t *testing.T) {
	b := newBoxEnv(t,
		run{Sh: commit("a.txt", "a", "a") + " && echo b > b.txt", Output: doneAnswer("test -f a.txt")},
		run{Sh: "git add b.txt && git commit -qm b", Output: doneAnswer("test -f a.txt && test -f b.txt")},
	)
	b.start(b.boxConfig())
	_, ids := b.epic("epic/e1", "First")
	b.waitState(ids[0], 90*time.Second, store.TaskDone, store.TaskFailed)
	calls := b.boxCalls()
	if len(calls) != 2 || !strings.Contains(calls[1].Stdin, "These changes are not committed") || !strings.Contains(calls[1].Stdin, "b.txt") {
		t.Fatalf("Claude was not told about b.txt: %d calls", len(calls))
	}
	log := b.log.String()
	if strings.Index(log, "pushed ") < strings.Index(log, "asking Claude for correction 1") {
		t.Error("work was pushed before Claude fixed it")
	}
	if b.fileAt("epic/e1", "b.txt") == "" {
		t.Error("b.txt is not on the epic branch")
	}
}

// C33: a test command that passes only because of a file that was not
// committed fails in the fresh box; its output goes back to Claude, and
// nothing is pushed.
func TestC33_TestRunsOnCommittedWork(t *testing.T) {
	b := newBoxEnv(t,
		run{Sh: "printf 'secret.txt\\n' > .gitignore && echo s > secret.txt && git add .gitignore && git commit -qm ignore && test -f secret.txt && echo local-pass",
			Output: doneAnswer("test -f secret.txt || { echo 'secret.txt is missing'; exit 1; }")},
		run{Output: map[string]any{"outcome": "failed", "summary": "gave up"}},
	)
	b.start(b.boxConfig())
	_, ids := b.epic("epic/e1", "First")
	b.waitRuns(ids[0], 1, 90*time.Second)
	if !strings.Contains(b.shOut(0), "local-pass") {
		t.Fatal("setup: the test did not pass in Claude's box")
	}
	calls := b.boxCalls()
	if len(calls) != 2 || !strings.Contains(calls[1].Stdin, "secret.txt is missing") {
		t.Fatalf("the output did not go back to Claude")
	}
	if b.branchTip("epic/e1") != "" {
		t.Error("something was pushed to the epic branch")
	}
}

// C34: another commit arrives on the epic branch during the run. Both
// works end on the branch, the test command ran again, and nothing was
// force-pushed.
func TestC34_EpicBranchMoved(t *testing.T) {
	b := newBoxEnv(t, run{WaitFile: "/opt/fake/go", Sh: commit("a.txt", "a", "a"), Output: doneAnswer("test -f a.txt")})
	gitIn(t, b.repo, "branch", "epic/e1", "main")
	b.start(b.boxConfig())
	_, ids := b.epic("epic/e1", "First")
	b.waitFor("Claude to start", 20*time.Second, func() bool { return len(b.boxCalls()) == 1 })
	other := b.repoCommit("epic/e1", "other.txt", "other")
	b.openGate()
	b.waitState(ids[0], 90*time.Second, store.TaskDone, store.TaskFailed)
	tip := b.branchTip("epic/e1")
	if b.fileAt(tip, "a.txt") != "a" || b.fileAt(tip, "other.txt") != "other" {
		t.Errorf("the branch lacks one of the works")
	}
	if err := exec.Command("git", "-C", b.repo, "merge-base", "--is-ancestor", other, tip).Run(); err != nil {
		t.Error("the other commit is not in the branch's history: it was force-pushed over")
	}
	if n := strings.Count(b.log.String(), ": test -f a.txt"); n != 2 {
		t.Errorf("the test ran %d times, want 2", n)
	}
}

// C35: work that changes a CI workflow is not pushed and Claude is told;
// not even the rescue branch gets it. With the human's permission in the
// local settings it is pushed.
func TestC35_ProtectedFiles(t *testing.T) {
	ci := "mkdir -p .github/workflows && " + commit(".github/workflows/ci.yml", "on: push", "ci")
	b := newBoxEnv(t,
		run{Sh: ci, Output: doneAnswer("true")},
		run{WaitFile: "/opt/fake/go", Output: map[string]any{"outcome": "failed", "summary": "it needs the workflow"}},
		run{Sh: ci, Output: doneAnswer("true")},
	)
	stop := b.start(b.boxConfig())
	_, ids := b.epic("epic/e1", "CI")
	b.waitFor("Claude to be told", 90*time.Second, func() bool { return len(b.boxCalls()) == 2 })
	if !strings.Contains(b.boxCalls()[1].Stdin, ".github/workflows/ci.yml") {
		t.Error("Claude was not told")
	}
	if b.branchTip("epic/e1") != "" {
		t.Fatal("the workflow was pushed without permission")
	}
	rescue := "factory/t" + itoa(ids[0])
	if b.branchTip(rescue) == "" || b.fileAt(rescue, ".github/workflows/ci.yml") != "" {
		t.Errorf("the rescue branch's newest commit holds the workflow, or is missing")
	}
	stop()
	b.box["allow_paths"] = []string{".github/workflows"}
	b.writeSettings()
	// The rescue branch left the workflow out, so it shows as deleted;
	// Claude puts it back.
	b.boxScript(run{Sh: "git status --porcelain && git checkout -- .", Output: doneAnswer("true")})
	b.clk.Advance(time.Hour)
	b.start(b.boxConfig())
	b.waitState(ids[0], 90*time.Second, store.TaskDone, store.TaskFailed)
	if b.fileAt("epic/e1", ".github/workflows/ci.yml") != "on: push" {
		t.Errorf("the allowed workflow was not pushed\n%s", b.log.String())
	}
	if got := b.shOut(2); !strings.Contains(got, " D .github/workflows/ci.yml") {
		t.Errorf("the next run did not see the workflow left out: %q", got)
	}
}

// oddNames are file names git quotes in its lists: a non-ASCII letter,
// a space, a quote, a tab and a newline.
var oddNames = []string{"bygg-ö.yml", "a b.yml", "q\"uote.yml", "t\tab.yml", "n\nl.yml"}

// C35 with odd names: git quotes them, and a quoted name must not slip
// past the protected list, on the epic branch or the rescue branch.
func TestC35_ProtectedOddNames(t *testing.T) {
	sh := "mkdir -p .github/workflows src && "
	for _, n := range oddNames {
		sh += "printf 'on: push' > \"$(printf '.github/workflows/" + strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(n, "\"", "\\042"), "\t", "\\t"), "\n", "\\n") + "')\" && "
	}
	sh += "printf 'x' > 'src/spel ö.js' && git add -A && git commit -qm odd"
	b := newBoxEnv(t,
		run{Sh: sh, Output: doneAnswer("true")},
		run{Output: map[string]any{"outcome": "failed", "summary": "it needs the workflows"}},
	)
	b.start(b.boxConfig())
	_, ids := b.epic("epic/e1", "CI")
	b.waitState(ids[0], 90*time.Second, store.TaskFailed, store.TaskDone)
	if tip := b.branchTip("epic/e1"); tip != "" {
		t.Errorf("work with protected odd names was pushed to the epic branch: %v", b.treeNames(tip))
	}
	calls := b.boxCalls()
	if len(calls) < 2 {
		t.Fatalf("Claude was not told\n%s", b.log.String())
	}
	for _, n := range oddNames {
		if q := strconv.Quote(".github/workflows/" + n); !strings.Contains(calls[1].Stdin, q) {
			t.Errorf("Claude was not told about %s", q)
		}
	}
	rescue := "factory/t" + itoa(ids[0])
	if b.branchTip(rescue) == "" {
		t.Fatalf("no rescue branch\n%s", b.log.String())
	}
	names := b.treeNames(rescue)
	for _, n := range oddNames {
		if names[".github/workflows/"+n] {
			t.Errorf("the rescue branch holds %q", ".github/workflows/"+n)
		}
	}
	if !names["src/spel ö.js"] {
		t.Errorf("the rescue branch lacks the ordinary file: %v", names)
	}
}

// C36: a run with one commit and one uncommitted change is stopped by a
// usage limit. The rescue branch holds both, the next run continues from
// them, and the branch is gone when the task is done.
func TestC36_RescueBranch(t *testing.T) {
	b := newBoxEnv(t)
	limited := b.okUsage()
	limited.Status = "rejected"
	b.boxScript(
		run{Sh: commit("a.txt", "a", "a") + " && echo b > b.txt", Usage: limited, IsError: true, Result: "Claude AI usage limit reached", Subtype: "error_during_execution"},
		run{Sh: "git log --format=%s -1 && git status --porcelain && git add b.txt && git commit -qm b", Output: doneAnswer("test -f a.txt && test -f b.txt")},
	)
	b.start(b.boxConfig())
	_, ids := b.epic("epic/e1", "First")
	rescue := "factory/t" + itoa(ids[0])
	b.waitFor("the give back", 90*time.Second, func() bool { rs := b.runs(ids[0]); return len(rs) == 1 && rs[0].Outcome == "given_back" })
	tip := b.branchTip(rescue)
	if tip == "" || b.fileAt(tip, "b.txt") != "b\n" || b.fileAt(tip+"^1", "a.txt") != "a" || b.fileAt(tip+"^1", "b.txt") != "" {
		t.Fatalf("the rescue branch does not hold the commit and the uncommitted change")
	}
	b.clk.Advance(6 * 24 * time.Hour) // past the weekly reset the pause waits for
	b.waitState(ids[0], 90*time.Second, store.TaskDone, store.TaskFailed)
	if got := b.shOut(1); !strings.HasPrefix(got, "a\n?? b.txt") {
		t.Errorf("the next run did not continue from the rescue branch: %q", got)
	}
	if !strings.Contains(b.boxCalls()[1].Stdin, "An earlier run's work was saved") {
		t.Error("Claude was not told about the saved work")
	}
	b.waitFor("the rescue branch to go", 20*time.Second, func() bool { return b.branchTip(rescue) == "" })
}

// C37: a comment arrives while Claude works. The report is accepted only
// after Claude has answered it, and that used up no correction.
func TestC37_CommentWhileWorking(t *testing.T) {
	b := newBoxEnv(t, run{WaitFile: "/opt/fake/go", Sh: commit("a.txt", "a", "a"), Output: doneAnswer("true")})
	b.start(b.boxConfig())
	_, ids := b.epic("epic/e1", "First")
	b.waitFor("Claude to start", 20*time.Second, func() bool { return len(b.boxCalls()) == 1 })
	cid, err := b.st.AddComment(ids[0], "Use plain scripts, no modules.", "user:1")
	if err != nil {
		t.Fatal(err)
	}
	ans := doneAnswer("true")
	ans["comment_answers"] = []map[string]any{{"comment": cid, "answer": "Done: plain scripts only."}}
	b.boxScript(run{WaitFile: "/opt/fake/go", Sh: commit("a.txt", "a", "a"), Output: doneAnswer("true")}, run{Output: ans})
	b.openGate()
	b.waitState(ids[0], 90*time.Second, store.TaskDone, store.TaskFailed)
	calls := b.boxCalls()
	if len(calls) != 2 || !strings.Contains(calls[1].Stdin, "Use plain scripts, no modules.") {
		t.Fatalf("Claude did not get the comment")
	}
	if b.logHas("asking Claude for correction") {
		t.Error("the comment used up a correction")
	}
	cs, _ := b.st.Comments(ids[0])
	if len(cs) != 1 || cs[0].Answer == nil || cs[0].Answer.Text != "Done: plain scripts only." {
		t.Errorf("comment not answered: %+v", cs)
	}
}

// WK-36: the box token is only in Claude's environment: not in
// box-init's, not in any other process of the box, and not in the test
// box. A command Claude starts runs in Claude's own sandbox that hides
// it; that part needs the real Claude and is checked in C25.
func TestWK36_TokenOnlyForClaude(t *testing.T) {
	sh := `for p in /proc/[0-9]*; do c=$(tr '\0' ' ' < $p/cmdline 2>/dev/null); ` +
		`if tr '\0' '\n' < $p/environ 2>/dev/null | grep -q '` + boxToken + `'; then echo "has: $c"; else echo "lacks: $c"; fi; done; ` + commit("a.txt", "a", "a")
	b := newBoxEnv(t, run{Sh: sh, Output: doneAnswer(`! env | grep -q sk-ant && ! grep -rqs sk-ant /proc/*/environ`)})
	b.start(b.boxConfig())
	_, ids := b.epic("epic/e1", "First")
	b.waitState(ids[0], 90*time.Second, store.TaskDone, store.TaskFailed)
	out := b.shOut(0)
	if !strings.Contains(out, "has: /opt/fake/claude") {
		t.Errorf("Claude did not get its login:\n%s", out)
	}
	if !strings.Contains(out, "lacks: /opt/factory/box-init box-init run") {
		t.Errorf("box-init was not seen, or holds the token:\n%s", out)
	}
	for _, line := range strings.Split(out, "\n") {
		// sh and the probe are Claude's children here: the fake Claude
		// has no sandbox.
		if strings.HasPrefix(line, "has: ") && !strings.Contains(line, "/opt/fake/claude") && !strings.HasPrefix(line, "has: sh ") && !strings.HasPrefix(line, "has: tr ") {
			t.Errorf("another process holds the token: %s", line)
		}
	}
	if st := b.task(ids[0]).State; st != store.TaskDone {
		t.Errorf("the test box saw the token: task is %s\n%s", st, b.log.String())
	}
	if strings.Contains(b.log.String(), boxToken) {
		t.Error("the token is in the worker's log")
	}
}

// WK-31, WK-32: Claude's commands run in Claude Code's ordinary sandbox,
// set through --settings: no way around it, no login in their
// environment, and a network of the project's hosts only, through the
// box's proxy. The env scrub is off: it makes package.json read-only.
// What the sandbox does with these needs the real Claude (C25).
func TestWK36_ClaudeSandboxSettings(t *testing.T) {
	b := newBoxEnv(t, run{Sh: commit("a.txt", "a", "a"), Output: doneAnswer("true")})
	b.box["allow_hosts"] = []string{"registry.npmjs.org"}
	b.writeSettings()
	b.start(b.boxConfig())
	_, ids := b.epic("epic/e1", "First")
	b.waitState(ids[0], 90*time.Second, store.TaskDone, store.TaskFailed)
	calls := b.boxCalls()
	if len(calls) == 0 {
		t.Fatalf("Claude never ran\n%s", b.log.String())
	}
	var set struct {
		EnabledPlugins map[string]bool `json:"enabledPlugins"`
		Sandbox        struct {
			Enabled                  bool  `json:"enabled"`
			FailIfUnavailable        bool  `json:"failIfUnavailable"`
			AllowUnsandboxedCommands *bool `json:"allowUnsandboxedCommands"`
			Filesystem               struct {
				AllowWrite []string `json:"allowWrite"`
			} `json:"filesystem"`
			Network struct {
				AllowedDomains  []string `json:"allowedDomains"`
				StrictAllowlist bool     `json:"strictAllowlist"`
			} `json:"network"`
			Credentials struct {
				EnvVars []struct{ Name, Mode string } `json:"envVars"`
			} `json:"credentials"`
		} `json:"sandbox"`
	}
	if err := json.Unmarshal([]byte(calls[0].arg("--settings")), &set); err != nil {
		t.Fatalf("--settings %q: %v", calls[0].arg("--settings"), err)
	}
	s := set.Sandbox
	if !s.Enabled || !s.FailIfUnavailable || s.AllowUnsandboxedCommands == nil || *s.AllowUnsandboxedCommands {
		t.Errorf("the sandbox is not on and required: %+v", s)
	}
	if strings.Join(s.Network.AllowedDomains, ",") != "registry.npmjs.org" || !s.Network.StrictAllowlist {
		t.Errorf("the sandbox's network is not the project's hosts only: %+v", s.Network)
	}
	if len(s.Credentials.EnvVars) != 1 || s.Credentials.EnvVars[0].Name != "CLAUDE_CODE_OAUTH_TOKEN" || s.Credentials.EnvVars[0].Mode != "deny" {
		t.Errorf("the login is not denied to commands: %+v", s.Credentials.EnvVars)
	}
	if w := strings.Join(s.Filesystem.AllowWrite, ","); w != "/home/box/.npm,/home/box/.cache,/home/box/.config/mozilla,/tmp" {
		t.Errorf("commands may write outside the workspace to %s", w)
	}
	if len(set.EnabledPlugins) == 0 {
		t.Error("the plugins are no longer turned off")
	}
	env := strings.Join(calls[0].Env, "\n")
	if strings.Contains(env, "CLAUDE_CODE_SUBPROCESS_ENV_SCRUB") {
		t.Error("the env scrub is still on")
	}
	if !strings.Contains(env, "HTTPS_PROXY=http://127.0.0.1:3128") {
		t.Errorf("Claude, and so its sandbox's proxy, does not go through the box's proxy:\n%s", env)
	}
}

// Claude Code's sandbox puts placeholders over these names in the
// working folder while a command runs (seen in a real run). `git add -A`
// fails on a placeholder, so the workspace ignores them.
var sandboxPlaceholders = []string{".bashrc", ".bash_profile", ".profile", ".zshrc", ".zprofile", ".claude/agents", ".claude/commands",
	".claude/hooks", ".claude/launch.json", ".claude/settings.json", ".claude/settings.local.json", ".claude/skills", ".gitconfig",
	".gitmodules", ".idea", ".mcp.json", ".ripgreprc", ".vscode"}

func TestWK36_SandboxPlaceholdersIgnored(t *testing.T) {
	sh := "mkdir -p .claude && touch"
	for _, n := range sandboxPlaceholders {
		sh += " " + n
	}
	sh += " && " + commit("a.txt", "a", "a") + " ; git add -A && git status --porcelain --untracked-files=all"
	b := newBoxEnv(t, run{Sh: sh, Output: doneAnswer("true")})
	b.start(b.boxConfig())
	_, ids := b.epic("epic/e1", "First")
	b.waitState(ids[0], 90*time.Second, store.TaskDone, store.TaskFailed)
	if out := b.shOut(0); strings.TrimSpace(out) != "" {
		t.Errorf("git add -A or git status still sees placeholders:\n%s", out)
	}
}

// WK-44: when the box is killed, or Claude runs out of memory, the work
// so far (a commit and an uncommitted file) is on the rescue branch.
func TestWK44_KilledBoxKeepsWork(t *testing.T) {
	b := newBoxEnv(t, run{Sh: commit("a.txt", "a", "a") + " && echo b > b.txt", Hang: true})
	b.start(b.boxConfig())
	_, ids := b.epic("epic/e1", "First")
	rescue := "factory/t" + itoa(ids[0])
	b.waitFor("a periodic save", 60*time.Second, func() bool { return b.fileAt(rescue, "b.txt") != "" })
	exec.Command("podman", "kill", "--signal", "KILL", "fw-"+b.label()[len("factory-worker="):]+"-r1-c").Run()
	b.waitRuns(ids[0], 1, 60*time.Second)
	if b.fileAt(rescue, "b.txt") != "b\n" || b.fileAt(rescue+"^1", "a.txt") != "a" {
		t.Error("the rescue branch lost the work")
	}
}

func TestWK44_OutOfMemoryKeepsWork(t *testing.T) {
	b := newBoxEnv(t, run{Sh: commit("a.txt", "a", "a") + " && echo b > b.txt", Hog: true})
	b.limits["memory"] = "700m"
	b.limits["save_every"] = "5m"
	b.writeSettings()
	b.start(b.boxConfig())
	_, ids := b.epic("epic/e1", "First")
	rescue := "factory/t" + itoa(ids[0])
	b.waitRuns(ids[0], 1, 90*time.Second)
	if b.fileAt(rescue, "b.txt") != "b\n" || b.fileAt(rescue+"^1", "a.txt") != "a" {
		t.Errorf("the rescue branch lost the work\n%s", b.log.String())
	}
	if !b.logHas("exit 137") && !b.logHas("exit -1") {
		t.Errorf("Claude was not killed:\n%s", b.log.String())
	}
}

// WK-44: a run that changed nothing leaves no rescue branch.
func TestWK44_NoWorkNoRescueBranch(t *testing.T) {
	b := newBoxEnv(t, run{Output: map[string]any{"outcome": "failed", "summary": "could not do it"}})
	b.start(b.boxConfig())
	_, ids := b.epic("epic/e1", "First")
	b.waitRuns(ids[0], 1, 90*time.Second)
	if b.branchTip("factory/t"+itoa(ids[0])) != "" {
		t.Error("a rescue branch was pushed for no work")
	}
	if strings.Contains(b.runs(ids[0])[0].Summary, "factory/t") {
		t.Error("the summary names a rescue branch that does not exist")
	}
}

// User decision: podman keeps no log of any box, neither Claude's nor a
// test box.
func TestBoxesKeepNoLog(t *testing.T) {
	b := newBoxEnv(t, run{WaitFile: "/opt/fake/go", Sh: commit("a.txt", "a", "a"), Output: doneAnswer("test -f a.txt && sleep 3")})
	b.start(b.boxConfig())
	_, ids := b.epic("epic/e1", "Only")
	seen := map[string]bool{}
	check := func() {
		for _, id := range b.labelled() {
			if seen[id] {
				continue
			}
			out, err := exec.Command("podman", "inspect", "--format", "{{.Name}} {{.HostConfig.LogConfig.Type}}", id).Output()
			if err != nil {
				continue // gone already
			}
			seen[id] = true
			if f := strings.Fields(string(out)); len(f) != 2 || f[1] != "none" {
				t.Errorf("box %s logs with %q", id, out)
			}
		}
	}
	b.waitFor("Claude's box", 30*time.Second, func() bool { check(); return len(seen) >= 1 })
	b.openGate()
	b.waitFor("the test box", 60*time.Second, func() bool { check(); return len(seen) >= 2 })
	b.waitState(ids[0], 60*time.Second, store.TaskDone, store.TaskFailed)
}
