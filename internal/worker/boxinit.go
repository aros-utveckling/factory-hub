package worker

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// BoxInitArg is the first argument that makes factory-worker act as
// box-init: the first process in a box after podman's own init. It runs
// inside the box only. Claude is never the box's first process, so the
// work is saved even when Claude is killed (WK-44).
const BoxInitArg = "box-init"

// Paths inside a box.
const (
	boxBin     = "/opt/factory/box-init"
	boxIn      = "/in"
	boxOut     = "/out"
	boxSockDir = "/run/fh"
	boxSock    = boxSockDir + "/p.sock"
	boxRepo    = "/work/repo"
	boxHome    = "/home/box"
	boxProxyAt = "127.0.0.1:3128"
	boxFake    = "/opt/fake"
)

// boxStart is the first message box-init reads on its stdin.
type boxStart struct {
	// Token is the Claude login. It is set only in Claude's environment.
	Token     string `json:"token,omitempty"`
	Bundle    string `json:"bundle,omitempty"`
	Start     string `json:"start,omitempty"`
	Rescue    string `json:"rescue,omitempty"`
	SaveEvery string `json:"save_every,omitempty"`
	Claude    string `json:"claude,omitempty"`
	// Commit, Command and Timeout are for a test box (WK-40).
	Commit  string    `json:"commit,omitempty"`
	Command string    `json:"command,omitempty"`
	Timeout string    `json:"timeout,omitempty"`
	Tools   []BoxTool `json:"tools,omitempty"`
}

// boxOp is a later message: claude, stop, save, rebase or exit.
type boxOp struct {
	Op     string   `json:"op"`
	Seq    int      `json:"seq,omitempty"`
	Args   []string `json:"args,omitempty"`
	Prompt string   `json:"prompt,omitempty"`
	Bundle string   `json:"bundle,omitempty"`
	Onto   string   `json:"onto,omitempty"`
}

// boxEvent is what box-init writes; Claude's own lines pass as they are.
type boxEvent struct {
	Type     string `json:"type"` // always boxEventType
	Event    string `json:"event"`
	Seq      int    `json:"seq,omitempty"` // the op it answers; 0 for its own
	Error    string `json:"error,omitempty"`
	Head     string `json:"head,omitempty"`
	Exit     int    `json:"exit,omitempty"`
	OK       bool   `json:"ok,omitempty"`
	TimedOut bool   `json:"timed_out,omitempty"`
	Output   string `json:"output,omitempty"`
	Name     string `json:"name,omitempty"`
	// A test run's result files and what stopped it (WK-52, WK-53).
	Data     string `json:"data,omitempty"`
	OOM      bool   `json:"oom,omitempty"`
	DiskFull bool   `json:"disk_full,omitempty"`
}

const boxEventType = "factory_box"

// BoxInit runs box-init in mode run (Claude), test (WK-40) or check
// (WK-37). It never returns.
func BoxInit(args []string) {
	b := &boxInit{out: bufio.NewWriter(os.Stdout)}
	mode := ""
	if len(args) > 0 {
		mode = args[0]
	}
	dec := json.NewDecoder(os.Stdin)
	var st boxStart
	if err := dec.Decode(&st); err != nil {
		b.emit(boxEvent{Event: "error", Error: "no start message: " + err.Error()})
		os.Exit(2)
	}
	switch mode {
	case "run":
		os.Exit(b.run(st, dec))
	case "test":
		os.Exit(b.test(st))
	case "testrun":
		os.Exit(b.testRun(st))
	case "check":
		os.Exit(b.check(st))
	}
	b.emit(boxEvent{Event: "error", Error: "unknown mode " + mode})
	os.Exit(2)
}

type boxInit struct {
	mu    sync.Mutex
	out   *bufio.Writer
	start string // the commit the work started from
}

func (b *boxInit) emit(e boxEvent) {
	e.Type = boxEventType
	line, _ := json.Marshal(e)
	b.line(line)
}

func (b *boxInit) line(l []byte) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.out.Write(l)
	b.out.WriteByte('\n')
	b.out.Flush()
}

// netReady starts the relay to the host proxy and checks that the box
// has no other way out (WK-32). Without a proxy socket the box has no
// network at all, and that is checked too.
func (b *boxInit) netReady() error {
	if c, err := net.DialTimeout("tcp", "1.1.1.1:443", 2*time.Second); err == nil {
		c.Close()
		return errors.New("the box reached the internet directly; its network limit is not in place")
	}
	if _, err := os.Stat(boxSock); err != nil {
		return nil
	}
	l, err := net.Listen("tcp", boxProxyAt)
	if err != nil {
		return fmt.Errorf("relay: %w", err)
	}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				u, err := net.Dial("unix", boxSock)
				if err != nil {
					c.Close()
					return
				}
				pipe(c, u)
			}()
		}
	}()
	c, err := net.DialTimeout("unix", boxSock, 2*time.Second)
	if err != nil {
		return fmt.Errorf("the box proxy can't be reached: %w", err)
	}
	c.Close()
	return nil
}

// boxEnv is the environment for programs in the box: the image's own,
// with the proxy and a home folder, and never a token.
func boxEnv(extra ...string) []string {
	env := []string{}
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(k) {
		case "HOME", "HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", EnvOAuthToken, EnvBoxToken:
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "HOME="+boxHome)
	if _, err := os.Stat(boxSock); err == nil {
		p := "http://" + boxProxyAt
		env = append(env, "HTTPS_PROXY="+p, "https_proxy="+p, "HTTP_PROXY="+p, "http_proxy="+p, "NO_PROXY=localhost,127.0.0.1", "no_proxy=localhost,127.0.0.1")
	}
	return append(env, extra...)
}

// gitIn runs git for box-init itself. Settings Claude put in the
// workspace, like hooks or an fsmonitor command, are turned off, so they
// can't break the saves.
func gitIn(dir string, env []string, args ...string) (string, error) {
	full := append([]string{"-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null", "-c", "commit.gpgSign=false",
		"-c", "core.untrackedCache=false", "-c", "gc.auto=0"}, args...)
	cmd := exec.Command("git", full...)
	cmd.Dir = dir
	cmd.Env = boxEnv(append([]string{"GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=factory-worker", "GIT_AUTHOR_EMAIL=factory-worker@localhost",
		"GIT_COMMITTER_NAME=factory-worker", "GIT_COMMITTER_EMAIL=factory-worker@localhost"}, env...)...)
	var stderr tailBuf
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := string(out) + stderr.String()
		return msg, fmt.Errorf("git %s: %v: %s", args[0], err, lastLines(msg, 3))
	}
	return strings.TrimSpace(string(out)), nil
}

// sandboxStubs are the files Claude Code's sandbox covers with
// placeholders in the working folder while a command runs, so the
// command can't write them. git can't add a placeholder, so `git add -A`
// fails on them unless they are ignored. Ignoring changes nothing for
// files git already tracks, and all of these are protected (WK-43).
const sandboxStubs = "# Placeholders of Claude Code's command sandbox\n" +
	"/.bashrc\n/.bash_profile\n/.bash_login\n/.bash_logout\n/.profile\n/.zshrc\n/.zshenv\n/.zprofile\n/.zlogin\n/.zlogout\n" +
	"/.claude/\n/.gitconfig\n/.gitmodules\n/.idea\n/.mcp.json\n/.ripgreprc\n/.vscode\n"

// workspace makes /work/repo from the bundle, at commit (test box), or
// at start, or continuing from a rescue commit: its parent's commits
// with its files on top, uncommitted (WK-44).
func (b *boxInit) workspace(st boxStart, commit string) error {
	if err := os.MkdirAll(boxRepo, 0o755); err != nil {
		return err
	}
	steps := [][]string{{"init", "-q", "-b", "work"}, {"config", "user.name", "factory-worker"}, {"config", "user.email", "factory-worker@localhost"},
		{"fetch", "-q", "--no-tags", st.Bundle, "refs/fh/*:refs/remotes/in/*"}}
	for _, s := range steps {
		if _, err := gitIn(boxRepo, nil, s...); err != nil {
			return err
		}
	}
	if err := os.WriteFile(boxRepo+"/.git/info/exclude", []byte(sandboxStubs), 0o644); err != nil {
		return err
	}
	switch {
	case commit != "":
		_, err := gitIn(boxRepo, nil, "checkout", "-q", "--detach", commit)
		return err
	case st.Rescue != "":
		if _, err := gitIn(boxRepo, nil, "checkout", "-q", "-B", "work", st.Rescue); err != nil {
			return err
		}
		_, err := gitIn(boxRepo, nil, "reset", "-q", "--mixed", "HEAD~1")
		return err
	default:
		_, err := gitIn(boxRepo, nil, "checkout", "-q", "-B", "work", st.Start)
		return err
	}
}

// save writes all work, also uncommitted, to /out/work.bundle as one
// ref, refs/fh/rescue: a commit with every file, whose parent is the last
// commit. A side index leaves Claude's own index alone.
func (b *boxInit) save() (string, error) {
	b.mu.Lock()
	start := b.start
	b.mu.Unlock()
	head, err := gitIn(boxRepo, nil, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		head = start
	}
	idx := []string{"GIT_INDEX_FILE=/tmp/fh-save.idx"}
	os.Remove("/tmp/fh-save.idx")
	if _, err := gitIn(boxRepo, idx, "read-tree", head); err != nil {
		return "", err
	}
	if _, err := gitIn(boxRepo, idx, "add", "-A"); err != nil {
		return "", err
	}
	tree, err := gitIn(boxRepo, idx, "write-tree")
	if err != nil {
		return "", err
	}
	snap, err := gitIn(boxRepo, nil, "commit-tree", tree, "-p", head, "-m", "factory-worker: all work so far, also uncommitted")
	if err != nil {
		return "", err
	}
	if _, err := gitIn(boxRepo, nil, "update-ref", "refs/fh/rescue", snap); err != nil {
		return "", err
	}
	tmp := boxOut + "/work.bundle.tmp"
	if _, err := gitIn(boxRepo, nil, "bundle", "create", "-q", tmp, "refs/fh/rescue", "^"+start); err != nil {
		return "", err
	}
	os.Chmod(tmp, 0o644)
	return head, os.Rename(tmp, boxOut+"/work.bundle")
}

// run is Claude's box: it serves ops until exit or the end of stdin, and
// saves every SaveEvery and once at the end.
func (b *boxInit) run(st boxStart, dec *json.Decoder) int {
	token := st.Token
	st.Token = ""
	if err := b.netReady(); err != nil {
		b.emit(boxEvent{Event: "error", Error: err.Error()})
		return 3
	}
	b.start = st.Start
	if err := b.workspace(st, ""); err != nil {
		b.emit(boxEvent{Event: "error", Error: "workspace: " + err.Error()})
		return 3
	}
	os.MkdirAll(boxHome+"/.claude", 0o700)
	every, err := time.ParseDuration(st.SaveEvery)
	if err != nil || every <= 0 || every > 5*time.Minute {
		every = 5 * time.Minute
	}
	head, _ := gitIn(boxRepo, nil, "rev-parse", "HEAD")
	b.emit(boxEvent{Event: "ready", Head: head})

	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	ops := make(chan boxOp)
	go func() {
		defer close(ops)
		for {
			var op boxOp
			if dec.Decode(&op) != nil {
				return
			}
			ops <- op
		}
	}()
	tick := time.NewTicker(every)
	defer tick.Stop()
	var claude *exec.Cmd
	claudeDone := make(chan boxEvent, 1)
	stopClaude := func() {
		if claude != nil && claude.Process != nil {
			syscall.Kill(-claude.Process.Pid, syscall.SIGKILL)
		}
	}
loop:
	for {
		select {
		case <-sigs:
			break loop
		case <-tick.C:
			if h, err := b.save(); err == nil {
				b.emit(boxEvent{Event: "saved", Head: h})
			}
		case e := <-claudeDone:
			claude = nil
			b.emit(e)
		case op, ok := <-ops:
			if !ok {
				break loop
			}
			switch op.Op {
			case "claude":
				if claude != nil {
					b.emit(boxEvent{Event: "error", Error: "claude is already running"})
					continue
				}
				claude = b.startClaude(st.Claude, op, token, claudeDone)
				if claude == nil {
					b.emit(<-claudeDone)
				}
			case "stop":
				stopClaude()
			case "save":
				h, err := b.save()
				e := boxEvent{Event: "saved", Head: h, Seq: op.Seq}
				if err != nil {
					e.Error = err.Error()
				}
				b.emit(e)
			case "rebase":
				e := b.rebase(op)
				e.Seq = op.Seq
				b.emit(e)
			case "exit":
				break loop
			}
		}
	}
	stopClaude()
	if claude != nil {
		select {
		case <-claudeDone:
		case <-time.After(10 * time.Second):
		}
	}
	h, err := b.save()
	e := boxEvent{Event: "saved", Head: h}
	if err != nil {
		e.Error = err.Error()
	}
	b.emit(e)
	return 0
}

// startClaude runs Claude in the workspace in its own process group. Its
// lines go out as they are; its OOM score makes the kernel kill it first,
// so box-init lives to save the work (WK-44).
func (b *boxInit) startClaude(program string, op boxOp, token string, done chan<- boxEvent) *exec.Cmd {
	// The sandbox lets commands write only to folders that exist before
	// it starts: npm's cache and other tools' caches.
	for _, d := range sandboxCaches {
		os.MkdirAll(d, 0o755)
	}
	cmd := exec.Command(program, op.Args...)
	cmd.Dir = boxRepo
	cmd.Env = boxEnv("CLAUDE_CONFIG_DIR="+boxHome+"/.claude",
		"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "DISABLE_AUTOUPDATER=1", EnvOAuthToken+"="+token)
	cmd.Stdin = strings.NewReader(op.Prompt)
	var stderr tailBuf
	cmd.Stderr = &stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		done <- boxEvent{Event: "claude_done", Seq: op.Seq, Exit: -1, Error: err.Error()}
		return nil
	}
	if err := cmd.Start(); err != nil {
		done <- boxEvent{Event: "claude_done", Seq: op.Seq, Exit: -1, Error: err.Error()}
		return nil
	}
	os.WriteFile("/proc/"+strconv.Itoa(cmd.Process.Pid)+"/oom_score_adj", []byte("1000"), 0)
	go func() {
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 1<<20), 64<<20)
		for sc.Scan() {
			b.line(sc.Bytes())
		}
		err := cmd.Wait()
		e := boxEvent{Event: "claude_done", Seq: op.Seq, Output: stderr.String()}
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			e.Exit = exit.ExitCode()
		}
		done <- e
	}()
	return cmd
}

// rebase puts the work on top of the moved epic branch (WK-41). On a
// conflict it undoes the attempt; Claude then does it.
func (b *boxInit) rebase(op boxOp) boxEvent {
	e := boxEvent{Event: "rebased"}
	if _, err := gitIn(boxRepo, nil, "fetch", "-q", "--no-tags", op.Bundle, "refs/fh/*:refs/remotes/in/*"); err != nil {
		e.Error = err.Error()
		return e
	}
	out, err := gitIn(boxRepo, nil, "rebase", op.Onto)
	if err != nil {
		gitIn(boxRepo, nil, "rebase", "--abort")
		e.Output = clip(out, 4000)
		return e
	}
	b.mu.Lock()
	b.start = op.Onto
	b.mu.Unlock()
	e.OK = true
	e.Head, _ = gitIn(boxRepo, nil, "rev-parse", "HEAD")
	return e
}

// test runs the test command on the committed work, without Claude and
// without a login, for at most the given time (WK-40).
func (b *boxInit) test(st boxStart) int {
	if err := b.netReady(); err != nil {
		b.emit(boxEvent{Event: "error", Error: err.Error()})
		return 3
	}
	if err := b.workspace(st, st.Commit); err != nil {
		b.emit(boxEvent{Event: "error", Error: "workspace: " + err.Error()})
		return 3
	}
	limit, err := time.ParseDuration(st.Timeout)
	if err != nil || limit <= 0 || limit > 10*time.Minute {
		limit = 10 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	cmd := exec.Command("sh", "-c", st.Command)
	cmd.Dir = boxRepo
	cmd.Env = boxEnv("CI=1")
	var out tailBuf
	cmd.Stdout, cmd.Stderr = &out, &out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	e := boxEvent{Event: "test_done"}
	if err := cmd.Start(); err != nil {
		e.Exit, e.Output = 127, err.Error()
		b.emit(e)
		return 0
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	select {
	case err = <-exited:
	case <-ctx.Done():
		syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		err = <-exited
		e.TimedOut = true
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		e.Exit = exit.ExitCode()
	}
	if e.TimedOut && e.Exit == 0 {
		e.Exit = -1
	}
	e.OK = err == nil && !e.TimedOut
	e.Output = out.String()
	b.emit(e)
	return 0
}

// check runs each tool's check and reports its first line (WK-37).
func (b *boxInit) check(st boxStart) int {
	tools := append([]BoxTool{{Name: "git", Check: "git --version"}, {Name: "claude", Check: st.Claude + " --version"}}, st.Tools...)
	for _, t := range tools {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		out, err := exec.CommandContext(ctx, "sh", "-c", t.Check).CombinedOutput()
		cancel()
		first, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
		b.emit(boxEvent{Event: "tool", Name: t.Name, OK: err == nil, Output: clip(first, 200)})
	}
	b.emit(boxEvent{Event: "checked"})
	return 0
}

// tailBuf keeps the last 16 KB written to it.
type tailBuf struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tailBuf) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if over := len(t.buf) - 16<<10; over > 0 {
		t.buf = t.buf[over:]
	}
	return len(p), nil
}

func (t *tailBuf) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}

var _ io.Writer = (*tailBuf)(nil)
