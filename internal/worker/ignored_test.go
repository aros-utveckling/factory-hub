package worker_test

import (
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/worker"
)

func TestIgnoreLimitSettings(t *testing.T) {
	vars := map[string]string{worker.EnvPaceAhead: "5", worker.EnvCapWeek: "abc", worker.EnvCap5h: "", worker.EnvToken: "t"}
	get, set := worker.IgnoreLimitSettings(func(k string) string { return vars[k] })
	if strings.Join(set, ",") != worker.EnvPaceAhead+","+worker.EnvCapWeek {
		t.Fatalf("set = %v", set)
	}
	for _, k := range []string{worker.EnvPaceAhead, worker.EnvCapWeek, worker.EnvCap5h} {
		if get(k) != "" {
			t.Errorf("%s not hidden", k)
		}
	}
	if get(worker.EnvToken) != "t" {
		t.Error("other names must pass through")
	}
}

func TestIgnoredLimitSettingEachAlone(t *testing.T) {
	e := newEnv(t)
	for _, c := range []struct{ key, value string }{{worker.EnvCap5h, "150"}, {worker.EnvCapWeek, "abc"}, {worker.EnvPaceAhead, "-5"}} {
		t.Run(c.key, func(t *testing.T) {
			out := e.logOfStart(t, e.vars(c.key, c.value))
			if !strings.Contains(out, "ignored settings: "+c.key+";") || !strings.Contains(out, "the hub sets the limits") {
				t.Fatalf("log: %s", out)
			}
			for _, o := range []string{worker.EnvCap5h, worker.EnvCapWeek, worker.EnvPaceAhead} {
				if o != c.key && strings.Contains(out, o) {
					t.Fatalf("log names %s: %s", o, out)
				}
			}
		})
	}
}

func TestIgnoredLimitSettingsLoggedWhenAnotherStopsTheStart(t *testing.T) {
	e := newEnv(t)
	out, err := e.runOnce(e.vars(worker.EnvCap5h, "150", worker.EnvRunLimit, "soon"))
	if err == nil || !strings.Contains(out, worker.EnvRunLimit) || !strings.Contains(out, "ignored settings: "+worker.EnvCap5h) {
		t.Fatalf("%v: %s", err, out)
	}
}

func TestHelpSaysTheHubSetsTheLimits(t *testing.T) {
	out, err := exec.Command(bins.worker, "--help").CombinedOutput()
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	if strings.Contains(s, "cap on the") || !strings.Contains(s, "hub sets the pace slack and the usage caps") {
		t.Fatalf("help: %s", s)
	}
}

func TestT77_T78(t *testing.T) {
	e := newEnv(t)
	all := []string{worker.EnvPaceAhead, worker.EnvCapWeek, worker.EnvCap5h}
	t.Run("T77: old local limits are ignored and logged", func(t *testing.T) {
		for _, weekly := range []string{"90", "abc"} {
			out := e.logOfStart(t, e.vars(worker.EnvPaceAhead, "30", worker.EnvCapWeek, weekly, worker.EnvCap5h, "80"))
			want := "ignored settings: " + strings.Join(all, ", ") + "; the hub sets the limits"
			if !strings.Contains(out, want) {
				t.Fatalf("weekly cap %q: log lacks %q:\n%s", weekly, want, out)
			}
		}
	})
	t.Run("T78: no local limits, no message", func(t *testing.T) {
		out := e.logOfStart(t, e.vars())
		if strings.Contains(out, "ignored settings") {
			t.Fatalf("log: %s", out)
		}
	})
}

// logOfStart starts the program, waits until it has logged that it started,
// stops it and returns its log.
func (e *env) logOfStart(t *testing.T, vars map[string]string) string {
	t.Helper()
	var kv []string
	for k, v := range vars {
		kv = append(kv, k, v)
	}
	p := e.startBinary(kv...)
	e.waitFor("the worker to start", 10*time.Second, func() bool { return strings.Contains(p.out.String(), "starting; hub") })
	p.cmd.Process.Signal(syscall.SIGTERM)
	p.cmd.Wait()
	return p.out.String()
}
