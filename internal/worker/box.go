package worker

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Box kinds: Claude's box has the login; a test box and a check box
// have none (WK-40, WK-37).
const (
	boxClaude  = "run"
	boxTest    = "test"
	boxTestRun = "testrun" // a test task's run of the whole suite (WK-53)
	boxChecker = "check"
)

// boxLabel marks this worker's boxes, so its next start can remove any
// that are left (WK-34). It differs per worker folder.
func (w *Worker) boxLabel() string {
	sum := sha256.Sum256([]byte(w.cfg.Dir))
	return "factory-worker=" + hex.EncodeToString(sum[:6])
}

// podmanEnv is the worker's environment without its secrets.
func podmanEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch k {
		case EnvToken, EnvBoxToken, EnvOAuthToken:
			continue
		}
		env = append(env, kv)
	}
	return env
}

func (w *Worker) podman(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, w.cfg.Podman, args...)
	cmd.Env = podmanEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("%s %s: %v: %s", filepath.Base(w.cfg.Podman), args[0], err, lastLines(string(out), 3))
	}
	return string(out), nil
}

// removeBoxes removes every box of this worker that is left, for
// example after the worker was killed (WK-34).
func (w *Worker) removeBoxes(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	out, err := w.podman(ctx, "ps", "-a", "-q", "--filter", "label="+w.boxLabel())
	if err != nil {
		return
	}
	ids := strings.Fields(out)
	if len(ids) == 0 {
		return
	}
	if _, err := w.podman(ctx, append([]string{"rm", "-f", "-t", "0"}, ids...)...); err != nil {
		w.logf("could not remove %d boxes left from before: %v", len(ids), err)
		return
	}
	w.logf("removed %d boxes left from before", len(ids))
}

// boxArgs is the podman command line for one box (WK-30 to WK-34, WK-36).
// runDir holds in/ (read-only), out/ (Claude's box only) and sock/.
func (w *Worker) boxArgs(name, kind string, pb *ProjectBox, runDir, sockDir string, limit time.Duration) []string {
	l := w.boxes.Limits
	memory, cpus := l.Memory, l.CPUs
	if kind == boxTestRun {
		memory, cpus = l.TestMemory, l.TestCPUs
	}
	// --log-driver none: podman keeps no copy of what the box prints, which
	// can hold work output; the worker reads it over stdout itself.
	a := []string{"run", "--rm", "-i", "--init", "--pull", "never", "--log-driver", "none", "--name", name, "--label", w.boxLabel(),
		"--network", "none", "--user", "1000:1000", "--cap-drop", "all", "--security-opt", "no-new-privileges",
		"--read-only",
		"--tmpfs", "/tmp:rw,size=" + l.Tmp + ",exec", "--tmpfs", "/work:rw,size=" + l.Workspace + ",exec,U",
		"--tmpfs", boxHome + ":rw,size=" + l.Home + ",U",
		"--shm-size", l.Shm, "--memory", memory, "--memory-swap", memory,
		"--cpus", strconv.FormatFloat(cpus, 'f', -1, 64), "--pids-limit", strconv.Itoa(l.Processes),
		"--timeout", strconv.Itoa(int(limit.Seconds()) + 60),
		"--env", "HOME=" + boxHome, "--workdir", "/work",
		"-v", w.cfg.Self + ":" + boxBin + ":ro"}
	if kind != boxChecker {
		a = append(a, "-v", filepath.Join(runDir, "in")+":"+boxIn+":ro")
	}
	if sockDir != "" {
		a = append(a, "-v", filepath.Join(runDir, sockDir)+":"+boxSockDir+":ro")
	}
	if kind == boxClaude {
		// Claude's Bash runs commands in Claude Code's sandbox, which
		// mounts a fresh /proc so they can't see Claude's environment and
		// the login in it. bubblewrap can mount it only with /proc
		// unmasked. Only this box has a login, and only this box gets it.
		a = append(a, "-v", filepath.Join(runDir, "out")+":"+boxOut+":rw", "--security-opt", "unmask=/proc/*")
		if pb.TestMount != "" {
			a = append(a, "-v", pb.TestMount+":"+boxFake+":rw")
		}
	}
	if kind == boxChecker && pb.TestMount != "" {
		a = append(a, "-v", pb.TestMount+":"+boxFake+":ro")
	}
	return append(a, pb.Image, boxBin, BoxInitArg, kind)
}

// box is one running box and its box-init.
type box struct {
	w      *Worker
	name   string
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	lines  chan map[string]json.RawMessage
	exited chan struct{} // closed when the output has ended
	waited chan struct{} // closed when err is set
	err    error
	stderr tailBuf
}

// startBox starts a box and sends box-init its start message. It goes
// through the guard, which removes the box if the worker dies (WK-34).
func (w *Worker) startBox(name string, args []string, st boxStart) (*box, error) {
	argv := []string{w.cfg.Podman}
	if len(w.cfg.Guard) > 0 {
		argv = append(append(append([]string{}, w.cfg.Guard...), "--box", name, w.cfg.Podman), args...)
	} else {
		argv = append(argv, args...)
	}
	b := &box{w: w, name: name, lines: make(chan map[string]json.RawMessage, 64), exited: make(chan struct{}), waited: make(chan struct{})}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = podmanEnv()
	cmd.Stderr = &b.stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGTERM}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, pw, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd.Stdout = pw
	started := make(chan error, 1)
	go func() {
		runtime.LockOSThread() // the parent-death signal belongs to this thread
		if err := cmd.Start(); err != nil {
			started <- err
			return
		}
		started <- nil
		b.err = cmd.Wait()
		close(b.waited)
	}()
	err = <-started
	pw.Close()
	if err != nil {
		stdout.Close()
		return nil, fmt.Errorf("start the box: %w", err)
	}
	b.cmd, b.stdin = cmd, stdin
	go func() {
		defer close(b.exited)
		defer stdout.Close()
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 1<<20), 64<<20)
		for sc.Scan() {
			var e map[string]json.RawMessage
			if json.Unmarshal(sc.Bytes(), &e) == nil {
				b.lines <- e
			}
		}
		close(b.lines)
	}()
	if err := b.send(st); err != nil {
		b.kill()
		return nil, err
	}
	return b, nil
}

func (b *box) send(v any) error {
	line, _ := json.Marshal(v)
	_, err := b.stdin.Write(append(line, '\n'))
	return err
}

// next waits for the next box-init event, passing Claude's lines to
// onLine. It returns an error when the box ended or ctx ended.
func (b *box) next(ctx context.Context, onLine func(map[string]json.RawMessage)) (boxEvent, error) {
	for {
		select {
		case <-ctx.Done():
			return boxEvent{}, ctx.Err()
		case e, ok := <-b.lines:
			if !ok {
				<-b.exited
				return boxEvent{}, b.ended()
			}
			var typ string
			json.Unmarshal(e["type"], &typ)
			if typ != boxEventType {
				if onLine != nil {
					onLine(e)
				}
				continue
			}
			var be boxEvent
			json.Unmarshal(mustJSON(e), &be)
			if be.Event == "error" {
				return be, errors.New(be.Error)
			}
			return be, nil
		}
	}
}

// wait waits for an event of the given name.
func (b *box) wait(ctx context.Context, event string) (boxEvent, error) {
	for {
		e, err := b.next(ctx, nil)
		if err != nil || e.Event == event {
			return e, err
		}
	}
}

func (b *box) ended() error {
	<-b.exited
	<-b.waited
	msg := lastLines(b.stderr.String(), 3)
	if msg == "" {
		msg = "no message"
	}
	return fmt.Errorf("the box ended (%v): %s", b.err, msg)
}

// close asks box-init to save and end, and removes the box if it does
// not end in time.
func (b *box) close() {
	b.send(boxOp{Op: "exit"})
	b.stdin.Close()
	go func() {
		for range b.lines {
		}
	}()
	select {
	case <-b.exited:
	case <-time.After(90 * time.Second):
		b.kill()
	}
}

func (b *box) kill() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	b.w.podman(ctx, "rm", "-f", "-t", "0", b.name)
	if b.cmd != nil && b.cmd.Process != nil {
		syscall.Kill(-b.cmd.Process.Pid, syscall.SIGKILL)
	}
}

// boxCheck is what the start check found for one project (WK-37).
type boxCheck struct {
	OK      bool
	Problem string
	Tools   map[string]string // tool name to the first line of its check
	Missing map[string]bool   // tools whose check failed
}

// checkBoxes starts each project's box once and checks its tools. A
// capability counts only if every box has its tools (WK-37).
func (w *Worker) checkBoxes(ctx context.Context) {
	w.boxChecks = map[int64]*boxCheck{}
	w.boxCaps = nil
	if w.boxes == nil {
		return
	}
	if w.cfg.BoxToken == "" {
		w.logf("box settings are given but %s is not set: no build tasks", EnvBoxToken)
		return
	}
	w.removeBoxes(ctx)
	caps := map[string]bool{}
	missingCap := map[string]bool{}
	for i := range w.boxes.Projects {
		pb := &w.boxes.Projects[i]
		ck := w.checkBox(ctx, pb)
		w.boxChecks[pb.ProjectID] = ck
		if !ck.OK {
			w.logf("box for project %d can't be used, so no build tasks of that project: %s", pb.ProjectID, ck.Problem)
			continue
		}
		var tools []string
		for _, t := range append([]BoxTool{{Name: "git"}, {Name: "claude"}}, pb.Tools...) {
			tools = append(tools, t.Name+" "+ck.Tools[t.Name])
		}
		w.logf("box for project %d is ready (%s): %s", pb.ProjectID, pb.Image, strings.Join(tools, "; "))
		for _, t := range pb.Tools {
			if t.Capability == "" {
				continue
			}
			if ck.Missing[t.Name] {
				missingCap[t.Capability] = true
				w.logf("box for project %d is missing tool %s (%q failed), so this worker claims no task that needs %s", pb.ProjectID, t.Name, t.Check, t.Capability)
			} else {
				caps[t.Capability] = true
			}
		}
	}
	for c := range caps {
		if !missingCap[c] {
			w.boxCaps = append(w.boxCaps, c)
		}
	}
	sort.Strings(w.boxCaps)
}

func (w *Worker) checkBox(ctx context.Context, pb *ProjectBox) *boxCheck {
	ck := &boxCheck{Tools: map[string]string{}, Missing: map[string]bool{}}
	if pb.TestMount != "" {
		w.logf("box for project %d mounts %s for tests; never use test_mount on a real worker", pb.ProjectID, pb.TestMount)
	}
	name := fmt.Sprintf("fw-%s-check-%d", w.boxLabel()[len("factory-worker="):], pb.ProjectID)
	b, err := w.startBox(name, w.boxArgs(name, boxChecker, pb, "", "", 2*time.Minute), boxStart{Claude: pb.Claude, Tools: pb.Tools})
	if err != nil {
		ck.Problem = err.Error()
		return ck
	}
	defer b.close()
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	for {
		e, err := b.next(ctx, nil)
		if err != nil {
			ck.Problem = err.Error()
			return ck
		}
		switch e.Event {
		case "tool":
			ck.Tools[e.Name] = e.Output
			if !e.OK {
				ck.Missing[e.Name] = true
			}
		case "checked":
			switch {
			case ck.Missing["git"]:
				ck.Problem = "the image has no git"
			case ck.Missing["claude"]:
				ck.Problem = "the image has no " + pb.Claude
			default:
				ck.OK = true
			}
			return ck
		}
	}
}

// takeBundle copies the box's work bundle to a file of the worker's own,
// refusing links, special files and bundles over the size limit, and
// fetches it into the own clone with hooks off and every object checked.
// Nothing is checked out (WK-35). It returns the rescue commit.
func (w *Worker) takeBundle(ctx context.Context, repo, runDir string, ref string) (string, error) {
	src := filepath.Join(runDir, "out", "work.bundle")
	f, err := os.OpenFile(src, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", fmt.Errorf("the box saved no work: %w", err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return "", errors.New("the box's work bundle is not a plain file")
	}
	limit := int64(w.boxes.Limits.BundleMB) << 20
	if fi.Size() > limit {
		return "", fmt.Errorf("the box's work is %d MB, over the limit of %d MB; is build output or node_modules not in .gitignore?", fi.Size()>>20, w.boxes.Limits.BundleMB)
	}
	copyPath := filepath.Join(runDir, "work.bundle")
	dst, err := os.OpenFile(copyPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return "", err
	}
	n, err := io.Copy(dst, io.LimitReader(f, limit+1))
	dst.Close()
	if err != nil {
		return "", err
	}
	if n > limit {
		return "", fmt.Errorf("the box's work is over the limit of %d MB", w.boxes.Limits.BundleMB)
	}
	if err := w.safeGit(ctx, repo, "fetch", "--no-tags", "--no-recurse-submodules", "--no-write-fetch-head", copyPath, "+refs/fh/rescue:"+ref); err != nil {
		return "", err
	}
	return w.gitOut(ctx, repo, "rev-parse", "--verify", ref+"^{commit}")
}

// safeGit runs git on the own clone with hooks off and every received
// object checked (WK-35).
func (w *Worker) safeGit(ctx context.Context, dir string, args ...string) error {
	_, err := w.gitOut(ctx, dir, args...)
	return err
}

func (w *Worker) gitOut(ctx context.Context, dir string, args ...string) (string, error) {
	return w.gitEnv(ctx, dir, nil, args...)
}

func (w *Worker) gitEnv(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	out, err := w.gitRaw(ctx, dir, env, args...)
	return strings.TrimSpace(out), err
}

// gitRaw is gitEnv without trimming, for -z output, where a space at
// either end belongs to a file name.
func (w *Worker) gitRaw(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	full := append([]string{"-c", "core.hooksPath=/dev/null", "-c", "fetch.fsckObjects=true", "-c", "transfer.fsckObjects=true",
		"-c", "receive.fsckObjects=true", "-c", "submodule.recurse=false", "-c", "core.fsmonitor=false"}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Dir = dir
	cmd.Env = append(append(podmanEnv(), "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=", "SSH_ASKPASS=", "GIT_SSH_COMMAND=ssh -o BatchMode=yes"), env...)
	out, err := cmd.Output()
	if err != nil {
		msg := ""
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			msg = string(exit.Stderr)
		}
		return "", fmt.Errorf("git %s failed: %s", args[0], lastLines(msg, 3))
	}
	return string(out), nil
}

// canBuild says whether the worker may ask for build tasks: it has a box
// token and at least one box passed its start check.
func (w *Worker) canBuild() bool {
	if w.cfg.BoxToken == "" || w.cfg.Self == "" {
		return false
	}
	for _, ck := range w.boxChecks {
		if ck.OK {
			return true
		}
	}
	return false
}
