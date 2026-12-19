package worker

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Limits on the result files of a test run (WK-52). box-init keeps to
// them, and the worker checks them again: nothing from a box is trusted.
const (
	maxResultFiles     = 200
	maxResultFileBytes = 1 << 20
	maxResultBytes     = 8 << 20
	// boxResults is FACTORY_RESULTS in the box: in /tmp, so its size
	// counts against the box's tmp limit.
	boxResults = "/tmp/factory-results"
	// maxTestRunLimit is the longest a test run may be set to.
	maxTestRunLimit = 6 * time.Hour
)

// testRun runs the project's test command on a commit for a test task
// (WK-53): no Claude, no login, the project's hosts only. It sends each
// JUnit file as data, then test_done with what stopped the command.
func (b *boxInit) testRun(st boxStart) int {
	if err := b.netReady(); err != nil {
		b.emit(boxEvent{Event: "error", Error: err.Error()})
		return 3
	}
	if err := b.workspace(st, st.Commit); err != nil {
		b.emit(boxEvent{Event: "error", Error: "workspace: " + err.Error()})
		return 3
	}
	if err := os.MkdirAll(boxResults, 0o755); err != nil {
		b.emit(boxEvent{Event: "error", Error: "results folder: " + err.Error()})
		return 3
	}
	limit, err := time.ParseDuration(st.Timeout)
	if err != nil || limit <= 0 || limit > maxTestRunLimit {
		limit = time.Hour
	}
	oomBefore := oomKills()
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	cmd := exec.Command("sh", "-c", st.Command)
	cmd.Dir = boxRepo
	cmd.Env = boxEnv("CI=1", "FACTORY_RESULTS="+boxResults)
	var out tailBuf
	cmd.Stdout, cmd.Stderr = &out, &out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	e := boxEvent{Event: "test_done"}
	if err := cmd.Start(); err != nil {
		e.Exit, e.Output = 127, err.Error()
		b.emit(e)
		return 0
	}
	// A lower priority, so a build box beside it is not slowed much.
	syscall.Setpriority(syscall.PRIO_PROCESS, cmd.Process.Pid, 10)
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	select {
	case err = <-exited:
	case <-ctx.Done():
		syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		err = <-exited
		e.TimedOut = true
	}
	syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) // what it left running
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		e.Exit = exit.ExitCode()
	}
	e.Output = out.String()
	e.OOM = oomKills() > oomBefore
	e.DiskFull = diskFull() || strings.Contains(e.Output, "No space left on device") || strings.Contains(e.Output, "ENOSPC")
	b.sendResults()
	b.emit(e)
	return 0
}

// sendResults sends each regular .xml file under FACTORY_RESULTS, within
// the limits. Links and other special files are skipped.
func (b *boxInit) sendResults() {
	n, total := 0, 0
	filepath.WalkDir(boxResults, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(boxResults, path)
		if !d.Type().IsRegular() || !strings.HasSuffix(strings.ToLower(path), ".xml") {
			return nil
		}
		if n >= maxResultFiles {
			b.emit(boxEvent{Event: "result_skipped", Name: rel, Error: "more than " + strconv.Itoa(maxResultFiles) + " result files"})
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > maxResultFileBytes || total+int(info.Size()) > maxResultBytes {
			b.emit(boxEvent{Event: "result_skipped", Name: rel, Error: "over the size limit"})
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil || len(data) > maxResultFileBytes {
			return nil
		}
		n++
		total += len(data)
		b.emit(boxEvent{Event: "result_file", Name: rel, Data: string(data)})
		return nil
	})
}

// oomKills reads how often the box's memory limit killed a process.
func oomKills() int {
	data, err := os.ReadFile("/sys/fs/cgroup/memory.events")
	if err != nil {
		return 0
	}
	for _, line := range bytes.Split(data, []byte("\n")) {
		if k, v, ok := strings.Cut(string(line), " "); ok && k == "oom_kill" {
			n, _ := strconv.Atoi(v)
			return n
		}
	}
	return 0
}

// diskFull says whether one of the box's writable folders is full.
func diskFull() bool {
	for _, d := range []string{"/work", "/tmp", boxHome} {
		var st syscall.Statfs_t
		if syscall.Statfs(d, &st) == nil && st.Bavail*uint64(st.Bsize) < 1<<20 {
			return true
		}
	}
	return false
}
