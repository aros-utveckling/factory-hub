package release_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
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
