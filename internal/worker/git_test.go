package worker_test

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// C39: a base branch holds a symbolic link to a file outside the repo, and
// a .gitattributes that names a filter set in the user's global git
// config. When a plan run starts, the filter does not run and the link
// can't be followed, also in a clone an older worker checked out with the
// link in place.
func TestC39_HostCheckoutRunsNoFilterAndFollowsNoLink(t *testing.T) {
	e := planningEnv(t, run{Usage: nil})
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("not for Claude\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.repo, ".gitattributes"), []byte("*.txt filter=spy\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(e.repo, "notes.txt"), []byte("notes\n"), 0o644)
	if err := os.Symlink(outside, filepath.Join(e.repo, "link")); err != nil {
		t.Fatal(err)
	}
	gitIn(t, e.repo, "add", "-A")
	gitIn(t, e.repo, "commit", "-q", "-m", "link and filter")

	// An older worker's clone, with the link checked out as a link.
	clone := filepath.Join(e.dir, "repos", strconv.FormatInt(e.pid, 10))
	gitIn(t, e.dir, "clone", "-q", e.repo, clone)
	if fi, err := os.Lstat(filepath.Join(clone, "link")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the old clone has no link to start from: %v", err)
	}

	// A file the checkout must write, so the filter would run on it.
	os.WriteFile(filepath.Join(e.repo, "later.txt"), []byte("later\n"), 0o644)
	gitIn(t, e.repo, "add", "-A")
	gitIn(t, e.repo, "commit", "-q", "-m", "later")

	marker := filepath.Join(t.TempDir(), "filter-ran")
	global := filepath.Join(t.TempDir(), "gitconfig")
	cfg := "[filter \"spy\"]\n\tsmudge = sh -c 'touch " + marker + "; cat'\n\tclean = cat\n\trequired = true\n"
	if err := os.WriteFile(global, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", global)

	e.script(run{Usage: e.okUsage(), Output: planOut})
	e.start(e.config())
	e.waitFor("the proposed epic", 5*time.Second, func() bool { return len(e.epics()) == 1 })
	if _, err := os.Stat(marker); err == nil {
		t.Error("the filter from the global git config ran on the checkout")
	}
	fi, err := os.Lstat(filepath.Join(clone, "link"))
	if err != nil || !fi.Mode().IsRegular() {
		t.Fatalf("link in the checkout is not a plain file: %v %v", fi, err)
	}
	if b, _ := os.ReadFile(filepath.Join(clone, "link")); string(b) != outside {
		t.Errorf("link holds %q, want the target's path as text", b)
	}
	if b, _ := os.ReadFile(filepath.Join(clone, "later.txt")); string(b) != "later\n" {
		t.Errorf("later.txt holds %q", b)
	}
}
