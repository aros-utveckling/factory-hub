package worker

import (
	"context"
	"io"
	"log"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/clock"
)

// TestEveryOutputLineIsRead runs Claude many times with short output that
// ends as Claude exits. The result line, the last one, must always be
// read: no run may lose it.
func TestEveryOutputLineIsRead(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "claude")
	if out, err := exec.Command("go", "build", "-o", bin, "./fakeclaude").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	home := t.TempDir()
	w := New(Config{Claude: bin, ClaudeEnv: []string{"HOME=" + home}, RunLimit: time.Hour, Tick: 5 * time.Millisecond},
		clock.Real{}, log.New(io.Discard, "", 0))
	lost := 0
	for i := 0; i < 300; i++ {
		res, err := w.runClaude(context.Background(), home, []string{"-p"}, "x")
		if err != nil {
			t.Fatal(err)
		}
		if res.Subtype != "success" {
			lost++
		}
	}
	if lost > 0 {
		t.Fatalf("the result line was lost in %d of 300 runs", lost)
	}
}
