package worker_test

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/store"
	"github.com/aros-utveckling/factory-hub/internal/worker"
)

// advanceFor moves the fake clock by d in steps, letting the worker act
// between steps.
func (e *env) advanceFor(d, step time.Duration) {
	for moved := time.Duration(0); moved < d; moved += step {
		e.clk.Advance(step)
		time.Sleep(15 * time.Millisecond)
	}
}

func TestC5_RunStartsSoonAfterMessageAndAfterOutage(t *testing.T) {
	e := newEnv(t)
	e.script(run{Usage: e.okUsage(), Output: answer("Noted.")})
	e.start(e.config())
	time.Sleep(200 * time.Millisecond) // the worker is now waiting in a claim

	sent := time.Now()
	e.send("First message.")
	e.waitFor("the first run to start", 5*time.Second, e.claudeStarted)
	t.Logf("first run started %s after the message", time.Since(sent).Round(time.Millisecond))
	e.waitFor("the first report", 5*time.Second, func() bool { return strings.Contains(e.log.String(), "report accepted") })

	e.down()
	e.waitFor("the worker to notice the outage", 5*time.Second, func() bool { return strings.Contains(e.log.String(), "claim failed") })
	e.advanceFor(5*time.Minute, 5*time.Second)
	e.up()
	e.send("Second message, after the outage.")
	took := e.advanceUntil("the run after the outage", time.Second, time.Minute, func() bool { return len(e.calls()) == 2 })
	t.Logf("after the outage the run started within %s on the worker's clock", took)
	if !strings.Contains(e.log.String(), "trying again in 1m0s") {
		t.Errorf("the pauses did not grow to 1 minute:\n%s", e.log.String())
	}
	if strings.Contains(e.log.String(), "trying again in 2m") {
		t.Error("a pause passed 1 minute")
	}
}

func TestC6_LeaseNeverLostOnLongRun(t *testing.T) {
	e := newEnv(t)
	if err := e.st.SetLimits(1, 3, 30); err != nil {
		t.Fatal(err)
	}
	e.script(run{WaitFile: e.gate(), Usage: e.okUsage(), Output: answer("Done after 3 minutes.", goodDraft)})
	e.send("Draft a boot requirement.")
	e.start(e.config())
	e.waitFor("Claude to start", 5*time.Second, e.claudeStarted)
	for i := 0; i < 180; i++ { // 3 minutes, with the hub's sweeper running
		e.clk.Advance(time.Second)
		e.hub.Sweep()
		time.Sleep(10 * time.Millisecond)
	}
	e.release()
	e.waitFor("the reply", 5*time.Second, func() bool { return len(e.replies()) == 1 })
	if r := e.lastRun(); r.Outcome != "success" {
		t.Fatalf("run ended %q\n%s", r.Outcome, e.log.String())
	}
	if n := strings.Count(e.log.String(), "renewal failed") + strings.Count(e.log.String(), "renewal refused"); n > 0 {
		t.Fatalf("%d renewals went wrong", n)
	}
}

func TestC7_CancelStopsClaudeWithin10Seconds(t *testing.T) {
	e := newEnv(t)
	e.script(run{Hang: true, SpawnChild: true, Usage: e.okUsage()})
	e.send("Draft a boot requirement.")
	e.start(e.config())
	e.waitFor("Claude to start", 5*time.Second, func() bool {
		return readPID(t, filepath.Join(e.home, "fake-claude-child.pid")) != 0
	})
	claude, child := e.claudePID(), readPID(t, filepath.Join(e.home, "fake-claude-child.pid"))
	if err := e.st.Cancel(e.lastTask().ID, store.UserActor(1)); err != nil {
		t.Fatal(err)
	}
	e.clk.Advance(4 * time.Minute) // past a quarter of the 15-minute lease: time to renew
	e.waitFor("the refused renewal", 5*time.Second, func() bool { return strings.Contains(e.log.String(), "renewal refused") })
	refused := time.Now()
	e.waitFor("Claude to stop", 10*time.Second, func() bool { return !alive(claude) && !alive(child) })
	t.Logf("Claude stopped %s after the refused renewal", time.Since(refused).Round(time.Millisecond))
	time.Sleep(100 * time.Millisecond)
	if r := e.lastRun(); r.Outcome != "cancelled" || len(e.replies()) != 0 {
		t.Fatalf("want the run left cancelled with no reply, got %q, %v", r.Outcome, e.replies())
	}
}

func TestC8_ReportSurvivesRestart(t *testing.T) {
	e := newEnv(t)
	e.script(run{WaitFile: e.gate(), Usage: e.okUsage(), Output: answer("Sent once.", goodDraft)})
	e.send("Draft a boot requirement.")
	stop := e.start(e.config())
	e.waitFor("Claude to start", 5*time.Second, e.claudeStarted)
	e.down()
	e.release()
	e.waitFor("a failed send", 5*time.Second, func() bool { return strings.Contains(e.log.String(), "sending the report failed") })
	saved := filepath.Join(e.dir, "state", "report.json")
	if _, err := os.Stat(saved); err != nil {
		t.Fatalf("the report is not on disk: %v", err)
	}
	stop()
	if _, err := os.Stat(saved); err != nil {
		t.Fatalf("stopping removed the saved report: %v", err)
	}

	e.start(e.config()) // the hub is still down
	e.waitFor("the restarted worker to find the report", 5*time.Second, func() bool {
		return strings.Contains(e.log.String(), "sending the report saved before the restart")
	})
	e.up()
	e.advanceUntil("the report", time.Second, 2*time.Minute, func() bool { return len(e.replies()) == 1 })
	time.Sleep(100 * time.Millisecond)
	if got := e.replies(); len(got) != 1 || got[0] != "Sent once." {
		t.Fatalf("replies: %v", got)
	}
	if n := len(e.calls()); n != 1 {
		t.Fatalf("Claude ran %d times", n)
	}
	if r := e.lastRun(); r.Outcome != "success" {
		t.Fatalf("run ended %q", r.Outcome)
	}
	if _, err := os.Stat(saved); !os.IsNotExist(err) {
		t.Fatal("the sent report is still on disk")
	}
}

func TestC9_ClaudeCorrectsARefusedAnswer(t *testing.T) {
	e := newEnv(t)
	noTitle := goodDraft
	noTitle.Title = ""
	e.script(run{Usage: e.okUsage(), Output: answer("Draft without a title.", noTitle)},
		run{Usage: e.okUsage(), Output: answer("Fixed.", goodDraft)})
	e.send("Draft a boot requirement.")
	e.start(e.config())
	e.waitFor("the reply", 5*time.Second, func() bool { return len(e.replies()) == 1 })
	cs := e.calls()
	if len(cs) != 2 {
		t.Fatalf("want 2 Claude runs, got %d", len(cs))
	}
	first, second := cs[0], cs[1]
	if second.arg("--resume") == "" || second.arg("--resume") != first.arg("--session-id") || second.has("--session-id") {
		t.Fatalf("the correction must resume the first session and only that: %v", second.Args)
	}
	if !second.has("--restricted") || second.arg("--tools") != "Read,Glob,Grep" {
		t.Fatalf("the correction lost its limits: %v", second.Args)
	}
	if !strings.Contains(second.Stdin, "title is required") {
		t.Fatalf("Claude was not told the problem: %s", second.Stdin)
	}
	if r := e.lastRun(); r.Outcome != "success" || e.replies()[0] != "Fixed." {
		t.Fatalf("want the corrected report accepted, got %q %v", r.Outcome, e.replies())
	}
}

func TestC9_HubRefusalIsCorrected(t *testing.T) {
	e := newEnv(t)
	unknown := goodDraft
	unknown.Number = 99
	e.script(run{Usage: e.okUsage(), Output: answer("Edited R99.", unknown)},
		run{Usage: e.okUsage(), Output: answer("Drafted a new one.", goodDraft)})
	e.send("Draft a boot requirement.")
	e.start(e.config())
	e.waitFor("the reply", 5*time.Second, func() bool { return len(e.replies()) == 1 })
	cs := e.calls()
	if len(cs) != 2 || !strings.Contains(cs[1].Stdin, "R99 does not exist") {
		t.Fatalf("Claude was not given the hub's reason: %d runs", len(cs))
	}
	if r := e.lastRun(); r.Outcome != "success" {
		t.Fatalf("run ended %q", r.Outcome)
	}
}

func TestC9_FailureAfterThreeCorrections(t *testing.T) {
	e := newEnv(t)
	e.st.SetLimits(15, 1, 30) // one failed attempt fails the task, so it is not run again
	noTitle := goodDraft
	noTitle.Title = ""
	e.script(run{Usage: e.okUsage(), Output: answer("Still no title.", noTitle)})
	e.send("Draft a boot requirement.")
	e.start(e.config())
	e.waitFor("the failure report", 5*time.Second, func() bool { return e.lastRun().Outcome == "failure" })
	if n := len(e.calls()); n != 4 {
		t.Fatalf("want the first run and 3 corrections, got %d runs", n)
	}
	if r := e.lastRun(); !strings.Contains(r.Summary, "after 3 corrections") {
		t.Fatalf("summary: %q", r.Summary)
	}
	if task := e.lastTask(); task.FailedAttempts != 1 || len(e.replies()) != 0 {
		t.Fatalf("want one failed attempt and no reply, got %d, %v", task.FailedAttempts, e.replies())
	}
}

func TestC10_RunTimeLimit(t *testing.T) {
	e := newEnv(t)
	e.st.SetLimits(15, 1, 30)
	e.script(run{Hang: true, Usage: e.okUsage()})
	e.send("Draft a boot requirement.")
	e.start(e.config(worker.EnvRunLimit, "1m"))
	e.waitFor("Claude to start", 5*time.Second, func() bool { return e.claudePID() != 0 })
	claude := e.claudePID()
	e.advanceUntil("the failure report", 5*time.Second, 2*time.Minute, func() bool { return e.lastRun().Outcome == "failure" })
	if alive(claude) {
		t.Fatal("Claude is still running")
	}
	if r := e.lastRun(); !strings.Contains(r.Summary, "run time limit of 1m0s") {
		t.Fatalf("summary: %q", r.Summary)
	}
}

func TestC13_ConversationContinuesOnAnotherWorker(t *testing.T) {
	e := newEnv(t)
	e.script(run{Usage: e.okUsage(), Output: answer("First reply.", goodDraft)}, run{Hang: true, Usage: e.okUsage()})
	e.send("Draft a boot requirement.")
	stopW := e.start(e.config())
	e.waitFor("W's reply", 5*time.Second, func() bool { return len(e.replies()) == 1 })
	e.send("Now make it start in under 5 seconds.")
	e.waitFor("W's second run", 5*time.Second, func() bool { return len(e.calls()) == 2 })
	stopW() // W gives the task back

	vid, vtoken := e.newWorker("V")
	if err := e.st.MoveSession(e.sid, vid, store.UserActor(1)); err != nil {
		t.Fatal(err)
	}
	vhome, vdir := t.TempDir(), t.TempDir()
	e.scriptIn(vhome, "", run{Usage: e.okUsage(), Output: answer("Second reply, from V.")})
	e.start(e.config(worker.EnvToken, vtoken, worker.EnvDir, vdir, "HOME", vhome))
	e.waitFor("V's reply", 5*time.Second, func() bool { return len(e.replies()) == 2 })

	w, v := e.calls()[1], callsIn(vhome)[0]
	if w.Stdin != v.Stdin {
		t.Fatalf("V got other input than W:\n--- W\n%s\n--- V\n%s", w.Stdin, v.Stdin)
	}
	strip := func(c call) string {
		return strings.Replace(strings.Join(c.Args, "\x00"), c.arg("--session-id"), "SESSION", 1)
	}
	if strip(w) != strip(v) {
		t.Fatalf("V ran Claude with other arguments:\n%q\n%q", w.Args, v.Args)
	}
	if _, err := os.Stat(filepath.Join(vdir, "repos", strconv.FormatInt(e.pid, 10), "README.md")); err != nil {
		t.Fatalf("V has no clone of its own: %v", err)
	}
}

func TestC20_ClonesRepoThenGivesBackWhenUnreachable(t *testing.T) {
	e := newEnv(t)
	e.script(run{ReadFile: "README.md", Usage: e.okUsage()})
	e.send("What does the README say?")
	e.start(e.config())
	e.waitFor("the reply", 5*time.Second, func() bool { return len(e.replies()) == 1 })
	if got := e.replies()[0]; got != "hello from the repo" {
		t.Fatalf("Claude could not read the clone: %q", got)
	}
	if c := e.calls()[0]; c.Cwd != filepath.Join(e.dir, "repos", strconv.FormatInt(e.pid, 10)) {
		t.Fatalf("Claude ran in %s", c.Cwd)
	}

	p, _ := e.st.Project(e.pid)
	p.RepoURL = filepath.Join(t.TempDir(), "gone")
	if err := e.st.UpdateProject(p); err != nil {
		t.Fatal(err)
	}
	e.send("And now?")
	e.waitFor("the give back", 5*time.Second, func() bool { return e.lastRun().Outcome == "given_back" })
	r, task := e.lastRun(), e.lastTask()
	if !strings.Contains(r.GiveBackReason, "could not update the project's repo") || r.AvailableAt == "" {
		t.Fatalf("give back: %q at %q", r.GiveBackReason, r.AvailableAt)
	}
	if task.State != "ready" || task.FailedAttempts != 0 || len(e.calls()) != 1 {
		t.Fatalf("want ready, no failed attempt and no Claude run: %s %d %d", task.State, task.FailedAttempts, len(e.calls()))
	}
	// It claims again after the pause (1 minute after the first failure).
	e.advanceUntil("the next try", 5*time.Second, 2*time.Minute, func() bool { return len(e.runs(task.ID)) == 2 })
}

func TestRepoAddressWithSecretRefused(t *testing.T) {
	for _, u := range []string{"https://user:pw@example.com/game.git", "https://ghp_token@example.com/game.git", "ssh://git:pw@example.com/game.git"} {
		t.Run(u, func(t *testing.T) {
			e := newEnv(t)
			p, _ := e.st.Project(e.pid)
			p.RepoURL = u
			e.st.UpdateProject(p)
			e.send("Hello.")
			e.start(e.config())
			e.waitFor("the give back", 5*time.Second, func() bool { return e.lastRun().Outcome == "given_back" })
			if r := e.lastRun(); !strings.Contains(r.GiveBackReason, "Claude could read") || strings.Contains(r.GiveBackReason, "pw") {
				t.Fatalf("reason: %q", r.GiveBackReason)
			}
			if strings.Contains(e.log.String(), "pw@") || strings.Contains(e.log.String(), "ghp_token") {
				t.Fatal("the log holds the secret")
			}
		})
	}
}

func TestSubmodulesAreNotFetched(t *testing.T) {
	e := newEnv(t)
	sub := gitRepo(t, map[string]string{"secret.txt": "from the submodule\n"})
	gitIn(t, e.repo, "submodule", "add", "-q", sub, "sub")
	gitIn(t, e.repo, "commit", "-q", "-m", "add a submodule")
	e.script(run{ReadFile: "sub/secret.txt", Usage: e.okUsage()})
	e.send("Read the submodule.")
	e.start(e.config())
	e.waitFor("the reply", 5*time.Second, func() bool { return len(e.replies()) == 1 })
	if got := e.replies()[0]; !strings.HasPrefix(got, "could not read") {
		t.Fatalf("the submodule was fetched: %q", got)
	}
}

func TestBadTokenIsLoggedAndRetriedEachMinute(t *testing.T) {
	e := newEnv(t)
	if err := e.st.RevokeToken(e.wid); err != nil {
		t.Fatal(err)
	}
	e.start(e.config())
	const msg = "the hub refused this worker's token (401"
	count := func() int { return strings.Count(e.log.String(), msg) }
	e.waitFor("the 401", 5*time.Second, func() bool { return count() == 1 })
	e.advanceFor(50*time.Second, 5*time.Second)
	if count() != 1 {
		t.Fatalf("retried before a minute passed: %d", count())
	}
	e.advanceUntil("the retry", 5*time.Second, 20*time.Second, func() bool { return count() == 2 })
}
