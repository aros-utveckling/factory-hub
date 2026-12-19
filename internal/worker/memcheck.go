package worker

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// sizeBytes turns a box size such as 6g into bytes; podman counts k, m
// and g in powers of 1024. Sizes are checked when the settings load.
func sizeBytes(s string) int64 {
	if s == "" {
		return 0
	}
	n, _ := strconv.ParseInt(s[:len(s)-1], 10, 64)
	switch s[len(s)-1] {
	case 'k':
		return n << 10
	case 'm':
		return n << 20
	}
	return n << 30
}

// memTotal reads the machine's total memory in bytes from a file in the
// form of /proc/meminfo.
func memTotal(path string) (int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) >= 2 && fields[0] == "MemTotal:" {
			kb, err := strconv.ParseInt(fields[1], 10, 64)
			return kb << 10, err
		}
	}
	return 0, fmt.Errorf("no MemTotal in %s", path)
}

func gib(b int64) string { return fmt.Sprintf("%.1f GiB", float64(b)/(1<<30)) }

// checkMemory logs, at start, what a build box and a test box may use
// together, as both loops may run one at once, and warns if that is more
// than the machine has.
func (w *Worker) checkMemory(meminfo string) {
	l := w.boxes.Limits
	sum := sizeBytes(l.Memory) + sizeBytes(l.TestMemory)
	total, err := memTotal(meminfo)
	if err != nil {
		w.logf("could not read this machine's memory, so the box limits are not checked against it: %v", err)
		return
	}
	if sum > total {
		w.logf("WARNING: a build box (memory %s) and a test box (test_memory %s) may together use %s, more than this machine's %s. Lower memory or test_memory in the box settings.",
			l.Memory, l.TestMemory, gib(sum), gib(total))
		return
	}
	w.logf("a build box (memory %s) and a test box (test_memory %s) may together use %s of this machine's %s", l.Memory, l.TestMemory, gib(sum), gib(total))
}
