package release_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// wait-image.sh with fake gh and docker: 0 when the image is there, 1
// while the build runs, 2 at once when the build failed (so the recipe's
// stop_on_exit ends the wait).
func TestWaitImageExitCodes(t *testing.T) {
	for _, c := range []struct {
		name, manifest, run string
		want                int
	}{
		{"there", "0", "", 0},
		{"building", "1", "in_progress ", 1},
		{"no build yet", "1", "null null", 1},
		{"build failed", "1", "completed failure", 2},
		{"build cancelled", "1", "completed cancelled", 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			bin := t.TempDir()
			fake := map[string]string{
				"gh": `#!/bin/sh
case "$1 $2" in
  "api user") echo me ;;
  "auth token") echo not-a-token ;;
  "run list") printf '%s\n' "$FAKE_RUN" ;;
esac
`,
				"docker": `#!/bin/sh
case "$1" in
  login) cat >/dev/null; exit 0 ;;
  manifest) exit "$FAKE_MANIFEST" ;;
esac
`,
			}
			for name, script := range fake {
				os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755)
			}
			cmd := exec.Command("./wait-image.sh", "0.6.0")
			cmd.Env = []string{"PATH=" + bin + ":/usr/bin:/bin", "FAKE_RUN=" + c.run, "FAKE_MANIFEST=" + c.manifest}
			out, err := cmd.CombinedOutput()
			code := 0
			if ee, ok := err.(*exec.ExitError); ok {
				code = ee.ExitCode()
			}
			if code != c.want {
				t.Fatalf("exit %d, want %d:\n%s", code, c.want, out)
			}
			if c.run == "null null" && !strings.Contains(string(out), "build: not started") {
				t.Errorf("output %s", out)
			}
		})
	}
}

// upgrade-check.sh takes the newest timed backup, never another folder in
// the backups, such as a copy fetched from the NAS.
func TestUpgradeCheckTakesTheNewestTimedBackup(t *testing.T) {
	home := t.TempDir()
	for _, d := range []string{"20261219T010000Z", "20261220T144249Z", "nas-2026-12-18"} {
		dir := filepath.Join(home, "backups", "factory-hub", d)
		os.MkdirAll(dir, 0o700)
		os.WriteFile(filepath.Join(dir, "factory-hub.db"), []byte("x"), 0o600)
	}
	cmd := exec.Command("./upgrade-check.sh", filepath.Join(home, "no-repo"), "0.5.1", "HEAD")
	cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
	out, _ := cmd.CombinedOutput()
	if !strings.Contains(string(out), "copy of "+filepath.Join(home, "backups", "factory-hub", "20261220T144249Z")) {
		t.Fatalf("output:\n%s", out)
	}
}

// check-health.sh drops the build number the image adds, and nothing else.
func TestCheckHealthDropsTheBuildNumber(t *testing.T) {
	for answer, want := range map[string]string{
		"ok 0.6.1.0": "ok 0.6.1", "ok 0.6.10.3": "ok 0.6.10", "ok 0.6.1": "ok 0.6.1", "ok": "ok", "starting": "starting",
	} {
		fake := t.TempDir()
		os.WriteFile(filepath.Join(fake, "ssh"), []byte("#!/bin/sh\necho '"+answer+"'\n"), 0o755)
		cmd := exec.Command("./check-health.sh")
		cmd.Env = []string{"PATH=" + fake + ":/usr/bin:/bin"}
		out, err := cmd.Output()
		if err != nil || strings.TrimSpace(string(out)) != want {
			t.Errorf("%q: got %q %v, want %q", answer, out, err, want)
		}
	}
	fake := t.TempDir()
	os.WriteFile(filepath.Join(fake, "ssh"), []byte("#!/bin/sh\nexit 255\n"), 0o755)
	cmd := exec.Command("./check-health.sh")
	cmd.Env = []string{"PATH=" + fake + ":/usr/bin:/bin"}
	if err := cmd.Run(); err == nil {
		t.Errorf("a failed ssh passed")
	}
}

// install-worker.sh never deletes a worker: the old previous and failed
// ones move to kept/ under a name with the time and version, and a name
// that exists stops it before the worker is stopped.
func TestInstallWorkerKeepsOldWorkers(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the worker")
	}
	src, _ := filepath.Abs("../..")
	if err := exec.Command("git", "-C", src, "rev-parse", "--verify", "refs/tags/0.6.0").Run(); err != nil {
		t.Skip("no tag 0.6.0 in this checkout")
	}
	home := t.TempDir()
	repo := filepath.Join(home, "repo")
	if out, err := exec.Command("git", "clone", "-q", src, repo).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	fake := filepath.Join(home, "fake")
	os.MkdirAll(fake, 0o755)
	os.WriteFile(filepath.Join(fake, "systemctl"), []byte("#!/bin/sh\necho \"$@\" >> "+filepath.Join(home, "systemctl.log")+"\n"), 0o755)
	dir := filepath.Join(home, "swap")
	worker := func(slot, v string) {
		os.MkdirAll(filepath.Join(dir, slot), 0o755)
		os.WriteFile(filepath.Join(dir, slot, "factory-worker"), []byte("#!/bin/sh\necho 'factory-worker "+v+" (x)'\n"), 0o755)
	}
	worker("current", "0.5.9")
	worker("previous", "0.5.1")
	worker("failed", "0.5.5")
	gocache, _ := exec.Command("go", "env", "GOCACHE").Output()
	gomod, _ := exec.Command("go", "env", "GOMODCACHE").Output()
	goBin, _ := exec.LookPath("go")
	env := []string{"HOME=" + home, "PATH=" + fake + ":" + filepath.Dir(goBin) + ":/usr/bin:/bin", "FACTORY_HUB_REPO=" + repo, "FACTORY_SWAP_DIR=" + dir,
		"GOCACHE=" + strings.TrimSpace(string(gocache)), "GOMODCACHE=" + strings.TrimSpace(string(gomod))}
	install := func() (string, error) {
		cmd := exec.Command("./install-worker.sh", "0.6.0")
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	// Names for the next minute exist: it stops and changes nothing.
	now := time.Now().UTC()
	for s := 0; s < 90; s++ {
		os.MkdirAll(filepath.Join(dir, "kept", now.Add(time.Duration(s)*time.Second).Format("20060102T150405Z")+"-previous-0.5.1"), 0o755)
	}
	if out, err := install(); err == nil || !strings.Contains(out, "exists; nothing changed") {
		t.Fatalf("install over a kept name: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(home, "systemctl.log")); err == nil {
		t.Errorf("the worker was stopped")
	}
	os.RemoveAll(filepath.Join(dir, "kept"))
	if out, err := install(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, g := range []string{"*-previous-0.5.1", "*-failed-0.5.5"} {
		if m, _ := filepath.Glob(filepath.Join(dir, "kept", g)); len(m) != 1 {
			t.Errorf("kept %s: %v", g, m)
		}
	}
	if out, _ := exec.Command(filepath.Join(dir, "previous", "factory-worker"), "--version").Output(); !strings.HasPrefix(string(out), "factory-worker 0.5.9") {
		t.Errorf("previous says %q", out)
	}
	if out, _ := exec.Command(filepath.Join(dir, "current", "factory-worker"), "--version").Output(); !strings.HasPrefix(string(out), "factory-worker 0.6.0") {
		t.Errorf("current says %q", out)
	}
}

// keep.sh copies under a name with the time, and never overwrites one.
func TestKeepNeverOverwrites(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "boxes.json"), filepath.Join(dir, "env")
	os.WriteFile(a, []byte("A"), 0o600)
	os.WriteFile(b, []byte("B"), 0o600)
	out, err := exec.Command("./keep.sh", a, b).CombinedOutput()
	names := strings.Fields(string(out))
	if err != nil || len(names) != 2 {
		t.Fatalf("%v %s", err, out)
	}
	if got, _ := os.ReadFile(names[0]); string(got) != "A" {
		t.Errorf("copy of %s holds %q", a, got)
	}
	if fi, _ := os.Stat(names[1]); fi == nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("copy of %s: %v", b, fi)
	}
	// Names for the next minute exist, for b only: nothing is copied.
	now := time.Now().UTC()
	for s := 0; s < 90; s++ {
		os.WriteFile(b+"."+now.Add(time.Duration(s)*time.Second).Format("20060102T150405Z"), []byte("old"), 0o600)
	}
	os.WriteFile(b, []byte("B2"), 0o600)
	before, _ := filepath.Glob(filepath.Join(dir, "*"))
	if out, err := exec.Command("./keep.sh", a, b).CombinedOutput(); err == nil || !strings.Contains(string(out), "nothing copied") {
		t.Fatalf("keep over an existing name: %v %s", err, out)
	}
	if after, _ := filepath.Glob(filepath.Join(dir, "*")); len(after) != len(before) {
		t.Errorf("files were copied: %d before, %d after", len(before), len(after))
	}
}
