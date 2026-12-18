package worker_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/worker"
)

// runOnce starts the worker program and returns its output when it exits
// by itself within 10 seconds.
func (e *env) runOnce(vars map[string]string) (string, error) {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bins.worker)
	for k, v := range vars {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		e.t.Fatalf("the worker did not exit: %s", out)
	}
	return string(out), err
}

// AI tasks may run 25 points ahead of the weekly pace unless the setting
// says otherwise; 0 turns the slack off.
func TestPaceAheadSetting(t *testing.T) {
	e := newEnv(t)
	for value, want := range map[string]float64{"": 0.25, "0": 0, "40": 0.4} {
		if got := e.config(worker.EnvPaceAhead, value).PaceAhead; got != want {
			t.Errorf("%s=%q gives %v, want %v", worker.EnvPaceAhead, value, got, want)
		}
	}
}

func TestC1_MissingOrInvalidSettingIsNamed(t *testing.T) {
	e := newEnv(t)
	cases := []struct {
		name, key, value, want string
	}{
		{"missing token", worker.EnvToken, "", worker.EnvToken},
		{"invalid cap", worker.EnvCap5h, "150", worker.EnvCap5h},
		{"invalid weekly cap", worker.EnvCapWeek, "abc", worker.EnvCapWeek},
		{"invalid pace slack", worker.EnvPaceAhead, "-5", worker.EnvPaceAhead},
		{"invalid run limit", worker.EnvRunLimit, "soon", worker.EnvRunLimit},
		{"missing folder", worker.EnvDir, "", worker.EnvDir},
		{"plain http to another host", worker.EnvHubURL, "http://hub.example.com", "plain http"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			vars := e.vars(c.key, c.value)
			out, err := e.runOnce(vars)
			if err == nil {
				t.Fatalf("the worker started: %s", out)
			}
			if !strings.Contains(out, c.want) {
				t.Fatalf("the message does not name %s: %s", c.want, out)
			}
		})
	}
	if n := len(e.calls()); n != 0 {
		t.Fatalf("Claude ran %d times", n)
	}
}

func TestC1_PlainHTTPOnlyForLocalhost(t *testing.T) {
	for _, u := range []string{"http://localhost:8400", "http://127.0.0.1:8400", "https://hub.example.com"} {
		vars := map[string]string{worker.EnvHubURL: u, worker.EnvToken: "t", worker.EnvDir: "/tmp", worker.EnvClaudeConfigDir: "/tmp"}
		if _, err := worker.ConfigFromEnv(func(k string) string { return vars[k] }); err != nil {
			t.Errorf("%s refused: %v", u, err)
		}
	}
}

func TestC11_APIKeyRefused(t *testing.T) {
	e := newEnv(t)
	for _, key := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN"} {
		out, err := e.runOnce(e.vars(key, "sk-ant-test"))
		if err == nil || !strings.Contains(out, key) || !strings.Contains(out, "subscription") {
			t.Fatalf("%s: want a refusal that says why, got %v: %s", key, err, out)
		}
		if strings.Contains(out, "sk-ant-test") {
			t.Fatalf("the key was printed: %s", out)
		}
	}
}

func TestLoginMustBeSubscription(t *testing.T) {
	e := newEnv(t)
	e.scriptIn(e.home, "api_key")
	out, err := e.runOnce(e.vars())
	if err == nil || !strings.Contains(out, `"api_key"`) || !strings.Contains(out, "subscription") {
		t.Fatalf("want a refusal of the api_key login, got %v: %s", err, out)
	}
	if strings.Contains(out, "someone@example.com") {
		t.Fatalf("the account's email was logged: %s", out)
	}
	e.scriptIn(e.home, "oauth_token")
	p := e.startBinary(worker.EnvOAuthToken, "oat-secret")
	e.waitFor("the oauth_token login to be accepted", 10*time.Second, func() bool {
		return strings.Contains(p.out.String(), "logged in with oauth_token")
	})
}

func TestC2_KilledWorkerResumesSameRunAndLeavesNoOrphans(t *testing.T) {
	e := newEnv(t)
	e.script(run{SpawnChild: true, Hang: true, Usage: e.okUsage()}, run{Usage: e.okUsage(), Output: answer("Done after the restart.", goodDraft)})
	e.send("Draft a boot requirement.")
	p := e.startBinary()
	childFile := filepath.Join(e.home, "fake-claude-child.pid")
	e.waitFor("Claude and its child to start", 10*time.Second, func() bool { return readPID(t, childFile) != 0 })
	claude, child := readPID(t, filepath.Join(e.home, "fake-claude.pid")), readPID(t, childFile)
	first := e.lastRun()

	p.cmd.Process.Signal(syscall.SIGKILL)
	p.cmd.Wait()
	e.waitFor("Claude and its child to die with the worker", 5*time.Second, func() bool { return !alive(claude) && !alive(child) })

	p = e.startBinary()
	e.waitFor("the reply", 15*time.Second, func() bool { return len(e.replies()) == 1 })
	runs := e.runs(e.lastTask().ID)
	if len(runs) != 1 || runs[0].ID != first.ID || runs[0].Outcome != "success" {
		t.Fatalf("want the same run %d finished, got %+v\n%s", first.ID, runs, p.out.String())
	}
	if n := len(e.calls()); n != 2 {
		t.Fatalf("want 2 Claude runs, got %d", n)
	}
}

func TestC3_StopGivesBackWithin30Seconds(t *testing.T) {
	e := newEnv(t)
	e.script(run{Hang: true, SpawnChild: true, Usage: e.okUsage()})
	e.send("Draft a boot requirement.")
	p := e.startBinary()
	childFile := filepath.Join(e.home, "fake-claude-child.pid")
	e.waitFor("Claude to start", 10*time.Second, func() bool { return readPID(t, childFile) != 0 })
	claude, child := readPID(t, filepath.Join(e.home, "fake-claude.pid")), readPID(t, childFile)

	start := time.Now()
	p.cmd.Process.Signal(syscall.SIGTERM)
	exited := make(chan error, 1)
	go func() { exited <- p.cmd.Wait() }()
	select {
	case err := <-exited:
		if err != nil {
			t.Fatalf("exit: %v\n%s", err, p.out.String())
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the worker did not exit within 30 seconds")
	}
	t.Logf("exited %s after the stop signal", time.Since(start).Round(time.Millisecond))
	if alive(claude) || alive(child) {
		t.Fatal("Claude or its child is still running")
	}
	task, r := e.lastTask(), e.lastRun()
	if task.State != "ready" || task.FailedAttempts != 0 || r.Outcome != "given_back" {
		t.Fatalf("want ready with no failed attempt and the run given back, got %s/%d/%s", task.State, task.FailedAttempts, r.Outcome)
	}
}

func TestC4_NoListeningPortsAndTokenFreeLog(t *testing.T) {
	e := newEnv(t)
	e.script(run{Usage: e.okUsage(), Output: answer("Here is a draft.", goodDraft)})
	e.send("Draft a boot requirement.")
	const oauth = "oat-secret-0123456789"
	p := e.startBinary(worker.EnvOAuthToken, oauth)
	e.waitFor("the report", 15*time.Second, func() bool { return strings.Contains(p.out.String(), "report accepted") })

	if ls := listening(t, p.cmd.Process.Pid); len(ls) > 0 {
		t.Fatalf("the worker listens on %v", ls)
	}
	p.cmd.Process.Signal(syscall.SIGTERM)
	p.cmd.Wait()
	out := p.out.String()
	t.Logf("log:\n%s", out)
	for _, want := range []string{"claimed run", "starting Claude", "Claude ended", "usage: 5-hour", "report accepted", "stopped"} {
		if !strings.Contains(out, want) {
			t.Errorf("the log lacks %q", want)
		}
	}
	for _, secret := range []string{e.token, oauth} {
		if strings.Contains(out, secret) {
			t.Fatal("the log holds a token")
		}
	}

	// Claude gets its login token, and nothing of the worker's (WK-13).
	c := e.calls()[0]
	env := strings.Join(c.Env, "\n")
	if !strings.Contains(env, worker.EnvOAuthToken+"="+oauth) {
		t.Error("Claude did not get its login token")
	}
	if strings.Contains(env, e.token) || strings.Contains(env, "FACTORY_WORKER") || strings.Contains(env, "ANTHROPIC") {
		t.Fatalf("Claude's environment holds worker settings:\n%s", env)
	}
}

// listening returns the listening TCP sockets the process holds.
func listening(t *testing.T, pid int) []string {
	t.Helper()
	fds, err := os.ReadDir(fmt.Sprintf("/proc/%d/fd", pid))
	if err != nil {
		t.Fatal(err)
	}
	inodes := map[string]bool{}
	for _, fd := range fds {
		link, _ := os.Readlink(fmt.Sprintf("/proc/%d/fd/%s", pid, fd.Name()))
		if in, ok := strings.CutPrefix(link, "socket:["); ok {
			inodes[strings.TrimSuffix(in, "]")] = true
		}
	}
	if len(inodes) == 0 {
		t.Log("the worker holds no sockets right now")
	}
	var out []string
	for _, f := range []string{"tcp", "tcp6", "udp", "udp6"} {
		b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/net/%s", pid, f))
		for _, line := range strings.Split(string(b), "\n")[1:] {
			fs := strings.Fields(line)
			if len(fs) < 10 || !inodes[fs[9]] {
				continue
			}
			if (strings.HasPrefix(f, "tcp") && fs[3] == "0A") || strings.HasPrefix(f, "udp") {
				out = append(out, f+" "+fs[1])
			}
		}
	}
	return out
}

func TestWorkerDoesNotImportHubCode(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "../../cmd/factory-worker").CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, out)
	}
	for _, pkg := range []string{"/internal/store", "/internal/web"} {
		if strings.Contains(string(out), "factory-hub"+pkg+"\n") {
			t.Errorf("factory-worker imports %s", pkg)
		}
	}
}

// TestC3_StopSignalToEveryProcess is C3 when systemd signals the worker,
// the guard and Claude at once (its default KillMode).
func TestC3_StopSignalToEveryProcess(t *testing.T) {
	e := newEnv(t)
	e.script(run{Hang: true, Usage: e.okUsage()})
	e.send("Draft a boot requirement.")
	p := e.startBinary()
	e.waitFor("Claude to start", 10*time.Second, func() bool { return e.claudePID() != 0 })
	claude := e.claudePID()
	guard := parentPID(t, claude)
	for _, pid := range []int{claude, guard, p.cmd.Process.Pid} {
		syscall.Kill(pid, syscall.SIGTERM)
	}
	done := make(chan error, 1)
	go func() { done <- p.cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the worker did not exit within 30 seconds")
	}
	task, r := e.lastTask(), e.lastRun()
	if task.State != "ready" || task.FailedAttempts != 0 || r.Outcome != "given_back" {
		t.Fatalf("want ready with no failed attempt and the run given back, got %s/%d/%s\n%s", task.State, task.FailedAttempts, r.Outcome, p.out.String())
	}
}

// TestC3_ClaudeKilledBeforeTheWorker is C3 when the stop signal reaches
// Claude well before the worker, as on a busy machine. It used to count
// as a failed attempt, which made the test above fail now and then.
func TestC3_ClaudeKilledBeforeTheWorker(t *testing.T) {
	e := newEnv(t)
	e.script(run{Hang: true, Usage: e.okUsage()})
	e.send("Draft a boot requirement.")
	p := e.startBinary()
	e.waitFor("Claude to start", 10*time.Second, func() bool { return e.claudePID() != 0 })
	claude := e.claudePID()
	syscall.Kill(claude, syscall.SIGTERM)
	syscall.Kill(parentPID(t, claude), syscall.SIGTERM)
	time.Sleep(300 * time.Millisecond)
	syscall.Kill(p.cmd.Process.Pid, syscall.SIGTERM)
	p.cmd.Wait()
	task, r := e.lastTask(), e.lastRun()
	if task.State != "ready" || task.FailedAttempts != 0 || r.Outcome != "given_back" || len(e.runs(task.ID)) != 1 {
		t.Fatalf("want one run, given back, with no failed attempt; got %s/%d/%s, %d runs\n%s", task.State, task.FailedAttempts, r.Outcome, len(e.runs(task.ID)), p.out.String())
	}
}

func parentPID(t *testing.T, pid int) int {
	t.Helper()
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	fs := strings.Fields(s[strings.LastIndex(s, ")")+2:])
	var ppid int
	fmt.Sscan(fs[1], &ppid)
	return ppid
}

func TestC22_OnlyTheWorkersOwnClaudeLogin(t *testing.T) {
	e := newEnv(t)
	file := filepath.Join(e.home, "fake-claude.json")
	for name, dir := range map[string]string{
		"unset":      "",
		"relative":   "claude-config",
		"missing":    filepath.Join(e.home, "no-such-folder"),
		"not folder": file,
	} {
		t.Run("config dir "+name, func(t *testing.T) {
			out, err := e.runOnce(e.vars(worker.EnvClaudeConfigDir, dir))
			if err == nil || !strings.Contains(out, worker.EnvClaudeConfigDir) {
				t.Fatalf("want a refusal that names %s, got %v: %s", worker.EnvClaudeConfigDir, err, out)
			}
		})
	}
	t.Run("invalid account setting", func(t *testing.T) {
		out, err := e.runOnce(e.vars(worker.EnvAccount, "not-an-email"))
		if err == nil || !strings.Contains(out, worker.EnvAccount) {
			t.Fatalf("want a refusal that names %s, got %v: %s", worker.EnvAccount, err, out)
		}
	})

	const want, other = "worker.bot@example.org", "customer.person@client.example"
	noEmail := func(t *testing.T, out string) {
		t.Helper()
		for _, s := range []string{want, other, "worker.bot", "customer.person", "example.org", "client.example"} {
			if strings.Contains(out, s) {
				t.Fatalf("the log shows %q: %s", s, out)
			}
		}
	}
	t.Run("another account", func(t *testing.T) {
		e.scriptAccount(e.home, "", other)
		out, err := e.runOnce(e.vars(worker.EnvAccount, want))
		if err == nil || !strings.Contains(out, worker.EnvAccount) || !strings.Contains(out, "another account") {
			t.Fatalf("want a refusal of the other account, got %v: %s", err, out)
		}
		noEmail(t, out)
	})
	t.Run("the expected account", func(t *testing.T) {
		e.scriptAccount(e.home, "", strings.ToUpper(want))
		p := e.startBinary(worker.EnvAccount, want)
		e.waitFor("the account to be accepted", 10*time.Second, func() bool {
			return strings.Contains(p.out.String(), "account matches "+worker.EnvAccount)
		})
		p.cmd.Process.Signal(syscall.SIGTERM)
		p.cmd.Wait()
		noEmail(t, p.out.String())
	})
	t.Run("no email reported", func(t *testing.T) {
		e.scriptAccount(e.home, "oauth_token", "none")
		p := e.startBinary(worker.EnvAccount, want)
		e.waitFor("the unchecked account to be logged", 10*time.Second, func() bool {
			return strings.Contains(p.out.String(), "the account could not be checked")
		})
		p.cmd.Process.Signal(syscall.SIGTERM)
		p.cmd.Wait()
		noEmail(t, p.out.String())
	})
	if n := len(e.calls()); n != 0 {
		t.Fatalf("Claude ran %d times", n)
	}
}
