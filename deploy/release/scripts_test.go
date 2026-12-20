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
