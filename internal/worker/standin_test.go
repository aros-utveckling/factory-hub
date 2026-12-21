package worker_test

import (
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/store"
)

// A build runs through the fake podman: the done report's commit is the new
// tip of the epic branch on the remote.
func TestStandInBuild(t *testing.T) {
	needSocket(t)
	b := newStandInEnv(t, run{Sh: commit("a.txt", "a", "add a"), Output: doneAnswer("test -f a.txt")})
	_, ids := b.epic("epic/e1-stand", "First")
	b.start(b.boxConfig())
	task := b.waitState(ids[0], 60*time.Second, store.TaskDone, store.TaskFailed)
	if task.State != store.TaskDone {
		t.Fatalf("task is %s\n%s", task.State, b.log.String())
	}
	tip := b.branchTip("epic/e1-stand")
	if tip == "" || b.fileAt("epic/e1-stand", "a.txt") != "a" {
		t.Fatalf("epic branch tip %q lacks the work\n%s", tip, b.log.String())
	}
	b.waitFor("the rescue branch to go", 20*time.Second, func() bool { return b.branchTip("factory/t"+itoa(ids[0])) == "" })
}

// {{sh}} in a run's output is the output of its sh command, JSON-escaped.
func TestStandInShPlaceholder(t *testing.T) {
	needSocket(t)
	b := newStandInEnv(t, run{Sh: commit("b.txt", "b", "add b") + `; printf 'he said "hi"\nline2'`,
		Output: map[string]any{"outcome": "done", "summary": "{{sh}}", "test_command": "true"}})
	_, ids := b.epic("epic/e1-sh", "First")
	b.start(b.boxConfig())
	b.waitRuns(ids[0], 1, 60*time.Second)
	r := b.runs(ids[0])[0]
	if !strings.Contains(r.Summary, "he said \"hi\"\nline2") {
		t.Errorf("summary %q lacks the sh output\n%s", r.Summary, b.log.String())
	}
}

// needSocket skips a test in a place that forbids unix sockets, which the
// worker's box proxy needs.
func needSocket(t *testing.T) {
	t.Helper()
	l, err := net.Listen("unix", filepath.Join(t.TempDir(), "s"))
	if err != nil {
		t.Skip("unix sockets are not allowed here: " + err.Error())
	}
	l.Close()
}
