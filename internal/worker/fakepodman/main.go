// Command fakepodman stands in for podman in worker tests, so that box
// runs can be tested where podman is missing. For `run` it maps the
// box's /in, /out and /opt/fake mounts to their host folders and speaks
// box-init's JSON protocol itself (see boxinit.go), in a temporary
// workspace instead of /work/repo. Every other subcommand succeeds and
// prints nothing.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

type start struct {
	Bundle  string `json:"bundle,omitempty"`
	Start   string `json:"start,omitempty"`
	Claude  string `json:"claude,omitempty"`
	Commit  string `json:"commit,omitempty"`
	Command string `json:"command,omitempty"`
	Timeout string `json:"timeout,omitempty"`
	Tools   []struct {
		Name  string `json:"name"`
		Check string `json:"check"`
	} `json:"tools,omitempty"`
}

type op struct {
	Op     string   `json:"op"`
	Seq    int      `json:"seq,omitempty"`
	Args   []string `json:"args,omitempty"`
	Prompt string   `json:"prompt,omitempty"`
}

type event struct {
	Type   string `json:"type"`
	Event  string `json:"event"`
	Seq    int    `json:"seq,omitempty"`
	Error  string `json:"error,omitempty"`
	Head   string `json:"head,omitempty"`
	Exit   int    `json:"exit,omitempty"`
	OK     bool   `json:"ok,omitempty"`
	Output string `json:"output,omitempty"`
	Name   string `json:"name,omitempty"`
	// A test run's result files and what stopped it.
	Data     string `json:"data,omitempty"`
	TimedOut bool   `json:"timed_out,omitempty"`
}

var (
	mu     sync.Mutex
	out    = bufio.NewWriter(os.Stdout)
	mounts = map[string]string{} // box path -> host folder
	repo   string
	home   string
	tmp    string
	begin  string
)

func emit(e event) {
	e.Type = "factory_box"
	line, _ := json.Marshal(e)
	rawLine(line)
}

func rawLine(l []byte) {
	mu.Lock()
	defer mu.Unlock()
	out.Write(l)
	out.WriteByte('\n')
	out.Flush()
}

// host maps a path in the box to the host.
func host(p string) string {
	for box, h := range mounts {
		if p == box || strings.HasPrefix(p, box+"/") {
			return h + strings.TrimPrefix(p, box)
		}
	}
	return p
}

func main() {
	args := os.Args[1:]
	if len(args) > 0 && args[0] == fakeChromiumArg {
		os.Exit(fakeChromium(args[1:]))
	}
	if len(args) == 0 || args[0] != "run" {
		return
	}
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "-v" {
			parts := strings.Split(args[i+1], ":")
			if len(parts) >= 2 {
				mounts[parts[1]] = parts[0]
			}
		}
	}
	kind := args[len(args)-1]
	var err error
	if tmp, err = os.MkdirTemp("", "fakepodman"); err != nil {
		panic(err)
	}
	defer os.RemoveAll(tmp)
	repo, home = filepath.Join(tmp, "repo"), filepath.Join(tmp, "home")
	os.MkdirAll(home, 0o755)
	dec := json.NewDecoder(os.Stdin)
	var st start
	if err := dec.Decode(&st); err != nil {
		emit(event{Event: "error", Error: "no start message: " + err.Error()})
		os.Exit(2)
	}
	switch kind {
	case "check":
		os.Exit(check(st))
	case "test":
		os.Exit(test(st))
	case "testrun":
		os.Exit(testRun(st))
	case "run":
		os.Exit(runBox(st, dec))
	}
	emit(event{Event: "error", Error: "unknown mode " + kind})
	os.Exit(2)
}

func env(extra ...string) []string {
	e := []string{}
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "HOME=") {
			continue
		}
		e = append(e, kv)
	}
	return append(e, "HOME="+home, "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=factory-worker", "GIT_AUTHOR_EMAIL=factory-worker@localhost",
		"GIT_COMMITTER_NAME=factory-worker", "GIT_COMMITTER_EMAIL=factory-worker@localhost", "GIT_CONFIG_NOSYSTEM=1")
}

func git(extra []string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-c", "commit.gpgSign=false", "-c", "protocol.file.allow=always"}, args...)...)
	cmd.Dir = repo
	cmd.Env = env(extra...)
	b, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(b)), err
}

func workspace(st start, commit string) error {
	os.MkdirAll(repo, 0o755)
	for _, s := range [][]string{{"init", "-q", "-b", "work"}, {"fetch", "-q", "--no-tags", host(st.Bundle), "refs/fh/*:refs/remotes/in/*"}} {
		if o, err := git(nil, s...); err != nil {
			return &exec.ExitError{Stderr: []byte(o)}
		}
	}
	// Like box-init: the sandbox's placeholders are not work.
	os.WriteFile(filepath.Join(repo, ".git", "info", "exclude"), []byte("/.bashrc\n/.claude/\n/.gitconfig\n/.vscode\n/.mcp.json\n"), 0o644)
	var o string
	var err error
	if commit != "" {
		o, err = git(nil, "checkout", "-q", "--detach", commit)
	} else {
		o, err = git(nil, "checkout", "-q", "-B", "work", st.Start)
	}
	if err != nil {
		return &exec.ExitError{Stderr: []byte(o)}
	}
	return nil
}

func msg(err error) string {
	if x, ok := err.(*exec.ExitError); ok && len(x.Stderr) > 0 {
		return string(x.Stderr)
	}
	return err.Error()
}

func check(st start) int {
	claude := host(st.Claude)
	type tool struct{ name, check string }
	tools := []tool{{"git", "git --version"}, {"claude", claude + " --version"}}
	for _, t := range st.Tools {
		tools = append(tools, tool{t.Name, t.Check})
	}
	for _, t := range tools {
		o, err := exec.Command("sh", "-c", t.check).CombinedOutput()
		first, _, _ := strings.Cut(strings.TrimSpace(string(o)), "\n")
		emit(event{Event: "tool", Name: t.name, OK: err == nil, Output: first})
	}
	emit(event{Event: "checked"})
	return 0
}

func test(st start) int {
	if err := workspace(st, st.Commit); err != nil {
		emit(event{Event: "error", Error: "workspace: " + msg(err)})
		return 3
	}
	limit, err := time.ParseDuration(st.Timeout)
	if err != nil || limit <= 0 || limit > 10*time.Minute {
		limit = 10 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", st.Command)
	cmd.Dir = repo
	cmd.Env = env("CI=1")
	o, err := cmd.CombinedOutput()
	e := event{Event: "test_done", OK: err == nil, Output: string(o)}
	if x, ok := err.(*exec.ExitError); ok {
		e.Exit = x.ExitCode()
	}
	emit(e)
	return 0
}

// save makes the same snapshot as box-init: a commit with every file,
// whose parent is the last commit, as refs/fh/rescue in /out/work.bundle.
func save() (string, error) {
	head, err := git(nil, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		head = begin
	}
	idx := []string{"GIT_INDEX_FILE=" + filepath.Join(tmp, "save.idx")}
	os.Remove(filepath.Join(tmp, "save.idx"))
	for _, s := range [][]string{{"read-tree", head}, {"add", "-A"}} {
		if o, err := git(idx, s...); err != nil {
			return "", &exec.ExitError{Stderr: []byte(o)}
		}
	}
	tree, err := git(idx, "write-tree")
	if err != nil {
		return "", &exec.ExitError{Stderr: []byte(tree)}
	}
	snap, err := git(nil, "commit-tree", tree, "-p", head, "-m", "factory-worker: all work so far, also uncommitted")
	if err != nil {
		return "", &exec.ExitError{Stderr: []byte(snap)}
	}
	if o, err := git(nil, "update-ref", "refs/fh/rescue", snap); err != nil {
		return "", &exec.ExitError{Stderr: []byte(o)}
	}
	dir := host("/out")
	tmpB := filepath.Join(dir, "work.bundle.tmp")
	if o, err := git(nil, "bundle", "create", "-q", tmpB, "refs/fh/rescue", "^"+begin); err != nil {
		return "", &exec.ExitError{Stderr: []byte(o)}
	}
	os.Chmod(tmpB, 0o644)
	return head, os.Rename(tmpB, filepath.Join(dir, "work.bundle"))
}

func saved(seq int) {
	h, err := save()
	e := event{Event: "saved", Head: h, Seq: seq}
	if err != nil {
		e.Error = msg(err)
	}
	emit(e)
}

func runBox(st start, dec *json.Decoder) int {
	begin = st.Start
	if err := workspace(st, ""); err != nil {
		emit(event{Event: "error", Error: "workspace: " + msg(err)})
		return 3
	}
	head, _ := git(nil, "rev-parse", "HEAD")
	emit(event{Event: "ready", Head: head})
	ops := make(chan op)
	go func() {
		defer close(ops)
		for {
			var o op
			if dec.Decode(&o) != nil {
				return
			}
			ops <- o
		}
	}()
	var claude *exec.Cmd
	done := make(chan event, 1)
	stop := func() {
		if claude != nil && claude.Process != nil {
			syscall.Kill(-claude.Process.Pid, syscall.SIGKILL)
		}
	}
loop:
	for {
		select {
		case e := <-done:
			claude = nil
			emit(e)
		case o, ok := <-ops:
			if !ok {
				break loop
			}
			switch o.Op {
			case "claude":
				if claude != nil {
					emit(event{Event: "error", Error: "claude is already running"})
					continue
				}
				claude = startClaude(host(st.Claude), o, done)
				if claude == nil {
					emit(<-done)
				}
			case "stop":
				stop()
			case "save":
				saved(o.Seq)
			case "exit":
				break loop
			}
		}
	}
	stop()
	if claude != nil {
		select {
		case <-done:
		case <-time.After(10 * time.Second):
		}
	}
	saved(0)
	return 0
}

// hostImages maps the box's /in/images, where the feedback's images are
// read-only, to the host folder behind the /in mount, in a prompt or an
// argument.
func hostImages(s string) string {
	h, ok := mounts["/in"]
	if !ok {
		return s
	}
	return strings.ReplaceAll(s, "/in/images", h+"/images")
}

func startClaude(program string, o op, done chan<- event) *exec.Cmd {
	args := make([]string, len(o.Args))
	for i, a := range o.Args {
		args[i] = hostImages(a)
	}
	cmd := exec.Command(program, args...)
	cmd.Dir = repo
	cmd.Env = append(env("CLAUDE_CONFIG_DIR="+filepath.Join(home, ".claude")), "FACTORY_TEST_OUT="+host("/out"))
	cmd.Stdin = strings.NewReader(hostImages(o.Prompt))
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		done <- event{Event: "claude_done", Seq: o.Seq, Exit: -1, Error: err.Error()}
		return nil
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		done <- event{Event: "claude_done", Seq: o.Seq, Exit: -1, Error: err.Error()}
		return nil
	}
	go func() {
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 1<<20), 64<<20)
		for sc.Scan() {
			rawLine(sc.Bytes())
		}
		err := cmd.Wait()
		e := event{Event: "claude_done", Seq: o.Seq, Output: stderr.String()}
		if x, ok := err.(*exec.ExitError); ok {
			e.Exit = x.ExitCode()
		}
		done <- e
	}()
	return cmd
}
