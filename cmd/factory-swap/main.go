// factory-swap starts factory-worker and swaps it for a new version when
// the worker asks, putting the old one back if the new one is not good
// within 5 minutes (reqs/req-release.md, RL-23, RL-24).
//
// It is small on purpose, uses only the standard library and shares no
// code with the worker. It is on factory-hub's never list: the factory
// must not change it, and the worker's update never replaces it.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// Version is set at build time, like the worker's.
var Version = "dev"

// The worker's side of the handshake; keep in step with
// internal/worker/selfupdate.go.
const (
	swapExit    = 75 // the worker asks for a swap
	requestFile = "request.json"
	resultFile  = "result.json"
	failedFile  = "trial-failed"
	trialOKFile = "trial-ok"
	program     = "factory-worker"
)

type request struct {
	Action  string `json:"action"` // update or back
	Version string `json:"version"`
}

type result struct {
	Action  string `json:"action"`
	OK      bool   `json:"ok"`
	Version string `json:"version"`
	Reason  string `json:"reason"`
	At      string `json:"at"`
}

func main() {
	dir := os.Getenv("FACTORY_SWAP_DIR")
	if dir == "" {
		dir = filepath.Join(os.Getenv("HOME"), ".local", "lib", "factory-worker")
	}
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "--version", "-v":
			fmt.Printf("factory-swap %s\n", Version)
			return
		case "--status":
			status(dir)
			return
		case "--restore":
			if err := restore(dir, "put back by hand with factory-swap --restore", "back"); err != nil {
				log.Fatalf("factory-swap: %v", err)
			}
			fmt.Println("The previous worker is current again. Start it with: systemctl --user restart factory-worker")
			return
		case "--help", "-h":
			fmt.Print(usage)
			return
		default:
			log.Fatalf("factory-swap: unknown argument %q; see factory-swap --help", os.Args[1])
		}
	}
	trial := 5 * time.Minute
	if v := os.Getenv("FACTORY_SWAP_TRIAL_TIME"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < time.Second || d > 5*time.Minute {
			log.Fatalf("factory-swap: FACTORY_SWAP_TRIAL_TIME=%q must be a duration of at most 5m", v)
		}
		trial = d
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, dir, trial, log.New(os.Stderr, "factory-swap: ", log.LstdFlags)))
}

const usage = `factory-swap - starts factory-worker and swaps it for a new version

Usage:
  factory-swap             run the worker in <dir>/current (the service runs this)
  factory-swap --status    show the versions in <dir>
  factory-swap --restore   make <dir>/previous current again, then restart the service
  factory-swap --version

<dir> is FACTORY_SWAP_DIR, or ~/.local/lib/factory-worker.
`

// run starts the current worker until ctx ends. It swaps when the worker
// exits with swapExit, and puts the old one back when a new one does not
// write trial-ok within trial. It returns the exit code.
func run(ctx context.Context, dir string, trial time.Duration, lg *log.Logger) int {
	onTrial := ""
	for {
		if ctx.Err() != nil {
			return 0
		}
		os.Remove(filepath.Join(dir, trialOKFile))
		env := append(os.Environ(), "FACTORY_SWAP_DIR="+dir)
		if onTrial != "" {
			env = append(env, "FACTORY_SWAP_TRIAL="+filepath.Join(dir, trialOKFile))
		}
		cmd := exec.Command(filepath.Join(dir, "current", program))
		cmd.Env, cmd.Stdout, cmd.Stderr = env, os.Stdout, os.Stderr
		// Its own process group, so what it leaves behind can be stopped.
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if err := cmd.Start(); err != nil {
			lg.Printf("could not start the current worker: %v", err)
			if onTrial != "" {
				putBack(dir, onTrial, "the new worker could not start: "+err.Error(), lg)
				onTrial = ""
				continue
			}
			return 1
		}
		lg.Printf("started %s (pid %d)%s", workerVersion(dir, "current"), cmd.Process.Pid, map[bool]string{true: " on trial", false: ""}[onTrial != ""])
		exited := make(chan int, 1)
		go func() { exited <- exitCode(cmd.Wait()) }()

		var deadline <-chan time.Time
		if onTrial != "" {
			deadline = time.After(trial)
		}
		tick := time.NewTicker(time.Second)
		code, stopped, restarted := 0, false, false
	wait:
		for {
			select {
			case code = <-exited:
				break wait
			case <-ctx.Done():
				stopped = true
				code = stopChild(cmd, exited)
				break wait
			case <-deadline:
				lg.Printf("the new worker %s was not good within %s; putting the old one back", onTrial, trial)
				stopChild(cmd, exited)
				putBack(dir, onTrial, fmt.Sprintf("the new worker did not reach the hub with every box ready within %s", trial), lg)
				onTrial, restarted = "", true
				break wait
			case <-tick.C:
				if onTrial == "" {
					continue
				}
				if b, err := os.ReadFile(filepath.Join(dir, trialOKFile)); err == nil && strings.TrimSpace(string(b)) == onTrial {
					lg.Printf("the new worker %s is good", onTrial)
					writeResult(dir, result{Action: "update", OK: true, Version: onTrial})
					onTrial, deadline = "", nil
				}
			}
		}
		tick.Stop()
		if stopped {
			return code
		}
		if restarted {
			continue
		}
		if onTrial != "" {
			why := fmt.Sprintf("the new worker exited with code %d before it was good", code)
			if b, err := os.ReadFile(filepath.Join(dir, failedFile)); err == nil {
				why = "the new worker was not good: " + strings.TrimSpace(string(b))
			}
			lg.Printf("%s; putting the old one back", why)
			putBack(dir, onTrial, why, lg)
			onTrial = ""
			continue
		}
		if code != swapExit {
			lg.Printf("the worker exited with code %d", code)
			return code
		}
		var req request
		b, err := os.ReadFile(filepath.Join(dir, requestFile))
		os.Remove(filepath.Join(dir, requestFile))
		if err != nil || json.Unmarshal(b, &req) != nil {
			lg.Printf("the worker asked for a swap without a readable %s; starting it again", requestFile)
			continue
		}
		switch req.Action {
		case "update":
			if err := update(dir, req.Version); err != nil {
				lg.Printf("no update to %s: %v", req.Version, err)
				writeResult(dir, result{Action: "update", Version: req.Version, Reason: err.Error()})
				continue
			}
			lg.Printf("swapped in the new worker %s; the old one is kept in previous/", req.Version)
			os.Remove(filepath.Join(dir, failedFile))
			onTrial = req.Version
		case "back":
			if err := checkVersion(dir, "previous", req.Version); err != nil {
				lg.Printf("no going back to %s: %v", req.Version, err)
				writeResult(dir, result{Action: "back", Version: req.Version, Reason: err.Error()})
			} else if err := restore(dir, "the worker asked to go back", "back"); err != nil {
				lg.Printf("could not put the previous worker back: %v", err)
				writeResult(dir, result{Action: "back", Version: req.Version, Reason: err.Error()})
			} else {
				lg.Printf("put the previous worker back")
			}
		default:
			lg.Printf("unknown swap action %q; starting the worker again", req.Action)
		}
	}
}

// checkVersion makes sure <slot>/factory-worker says exactly version.
func checkVersion(dir, slot, version string) error {
	if version == "" || strings.ContainsAny(version, " \n") {
		return fmt.Errorf("the version %q is not valid", version)
	}
	out, err := exec.Command(filepath.Join(dir, slot, program), "--version").Output()
	if err != nil {
		return fmt.Errorf("%s/%s does not run: %v", slot, program, err)
	}
	if !strings.HasPrefix(string(out), program+" "+version+" ") {
		return fmt.Errorf("%s/%s says %q, not version %s", slot, program, strings.TrimSpace(string(out)), version)
	}
	return nil
}

// update checks next/ and makes it current, keeping current in previous/.
func update(dir, version string) error {
	if err := checkVersion(dir, "next", version); err != nil {
		return err
	}
	if err := keepSlot(dir, "previous"); err != nil {
		return err
	}
	if err := os.Rename(filepath.Join(dir, "current"), filepath.Join(dir, "previous")); err != nil {
		return err
	}
	if err := os.Rename(filepath.Join(dir, "next"), filepath.Join(dir, "current")); err != nil {
		os.Rename(filepath.Join(dir, "previous"), filepath.Join(dir, "current"))
		return err
	}
	return nil
}

// keepSlot moves a slot that would be replaced into kept/, under a name
// with the time and its version. It never overwrites: if that name exists
// it stops, and nothing changed.
func keepSlot(dir, slot string) error {
	if _, err := os.Stat(filepath.Join(dir, slot)); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	version := "unknown"
	if f := strings.Fields(workerVersion(dir, slot)); len(f) >= 2 && f[0] == program {
		version = strings.Map(func(r rune) rune {
			if r >= '0' && r <= '9' || r == '.' {
				return r
			}
			return -1
		}, f[1])
	}
	kept := filepath.Join(dir, "kept", time.Now().UTC().Format("20060102T150405Z")+"-"+slot+"-"+version)
	if _, err := os.Lstat(kept); err == nil {
		return fmt.Errorf("%s exists; nothing changed, try again in a second", kept)
	}
	if err := os.MkdirAll(filepath.Join(dir, "kept"), 0o700); err != nil {
		return err
	}
	return os.Rename(filepath.Join(dir, slot), kept)
}

// restore makes previous/ current again and keeps the one it replaces in
// failed/. There is no previous afterwards: going back further needs the
// terminal (RL-17).
func restore(dir, why, action string) error {
	if _, err := os.Stat(filepath.Join(dir, "previous", program)); err != nil {
		return fmt.Errorf("there is no previous worker in %s", filepath.Join(dir, "previous"))
	}
	if err := keepSlot(dir, "failed"); err != nil {
		return err
	}
	if err := os.Rename(filepath.Join(dir, "current"), filepath.Join(dir, "failed")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Rename(filepath.Join(dir, "previous"), filepath.Join(dir, "current")); err != nil {
		return err
	}
	writeResult(dir, result{Action: action, OK: true, Version: workerVersion(dir, "current"), Reason: why})
	return nil
}

// putBack ends a failed trial: the old worker comes back and reads why.
func putBack(dir, version, why string, lg *log.Logger) {
	if err := restore(dir, why, "update"); err != nil {
		lg.Printf("could not put the old worker back: %v; run factory-swap --status", err)
		return
	}
	writeResult(dir, result{Action: "update", OK: false, Version: version, Reason: why})
}

func writeResult(dir string, r result) {
	r.At = time.Now().UTC().Format(time.RFC3339)
	b, _ := json.MarshalIndent(r, "", "  ")
	tmp := filepath.Join(dir, resultFile+".tmp")
	if os.WriteFile(tmp, b, 0o600) == nil {
		os.Rename(tmp, filepath.Join(dir, resultFile))
	}
}

// stopChild stops the worker as systemd's KillMode=mixed would: SIGTERM
// to the worker, so it can give its task back, then SIGKILL to all it
// left behind.
func stopChild(cmd *exec.Cmd, exited chan int) int {
	cmd.Process.Signal(syscall.SIGTERM)
	var code int
	select {
	case code = <-exited:
	case <-time.After(35 * time.Second):
		syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		code = <-exited
	}
	syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	return code
}

func exitCode(err error) int {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ee.ExitCode() >= 0 {
			return ee.ExitCode()
		}
		return 1
	}
	if err != nil {
		return 1
	}
	return 0
}

func workerVersion(dir, slot string) string {
	out, err := exec.Command(filepath.Join(dir, slot, program), "--version").Output()
	if err != nil {
		return "none"
	}
	return strings.TrimSpace(string(out))
}

func status(dir string) {
	for _, slot := range []string{"current", "previous", "next", "failed"} {
		fmt.Printf("%-9s %s\n", slot, workerVersion(dir, slot))
	}
	if b, err := os.ReadFile(filepath.Join(dir, resultFile)); err == nil {
		fmt.Printf("last swap: %s\n", strings.TrimSpace(string(b)))
	}
}
