package worker_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aros-utveckling/factory-hub/internal/worker"
)

// healthEnv runs the real deploy/release/check-health.sh as the recipe's
// running and check steps. A fake ssh answers like the live hub, whose
// image adds a build number: "ok 0.6.0.0". It answers "ok 0.6.10.0" once
// 0.6.1 is deployed, a version that only starts like it.
func healthEnv(t *testing.T) *releaseEnv {
	script, err := os.ReadFile("../../deploy/release/check-health.sh")
	if err != nil {
		t.Fatal(err)
	}
	e := newReleaseEnv(t, string(script))
	fake := t.TempDir()
	ssh := "#!/bin/sh\nv=$(cat " + filepath.Join(e.steps, "running") + ")\n" +
		"case \"$v\" in 0.6.1) echo ok 0.6.10.0 ;; *) echo \"ok $v.0\" ;; esac\n"
	if err := os.WriteFile(filepath.Join(fake, "ssh"), []byte(ssh), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fake+":"+os.Getenv("PATH"))
	return e
}

// RL-12: the installed health check reads "ok 0.6.0.0" as 0.6.0, and a
// check step's expect compares whole versions: 0.6.1 never matches 0.6.10.
func TestR14_HealthCheckBuildNumberAndWholeVersion(t *testing.T) {
	e := healthEnv(t)
	e.start(e.config(worker.EnvRecipes, e.recipes))
	r := e.waitReported(e.startRelease("0.6.0", e.head()))
	if r.Outcome != "success" || r.Previous != "0.5.1" || e.running() != "0.6.0" {
		t.Fatalf("release of 0.6.0 %+v, running %q", r, e.running())
	}
	if first := r.Steps[0]; first.Name != "which version runs" || strings.TrimSpace(first.Log) != "ok 0.5.1" {
		t.Errorf("running step %+v", first)
	}
	r = e.waitReported(e.startRelease("0.6.1", e.head()))
	if r.Outcome != "failure" || e.running() != "0.6.0" {
		t.Fatalf("0.6.10 was taken for 0.6.1: %+v, running %q", r, e.running())
	}
}
