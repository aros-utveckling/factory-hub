// Command test-results runs `go test -json ./...` in the current directory and
// writes JUnit XML, plus one whole-suite case (T10), to $FACTORY_RESULTS.
package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/suiterun"
)

func main() {
	code, err := run()
	if err != nil {
		fmt.Fprintf(os.Stderr, "test-results: %v\n", err)
	}
	os.Exit(code)
}

func run() (int, error) {
	for _, arg := range os.Args[1:] {
		switch arg {
		case "--help", "-h":
			fmt.Println("usage: test-results\n\nRuns go test -json ./... in the current directory and writes\ngo-test.xml and suite.xml (case T10) to the folder in FACTORY_RESULTS.\nExit 0 if the suite passes, 1 if not, 2 on a usage error.")
			return 0, nil
		default:
			return 2, fmt.Errorf("unknown argument %q\nrun test-results --help for usage", arg)
		}
	}
	dir := os.Getenv("FACTORY_RESULTS")
	if dir == "" {
		return 2, fmt.Errorf("FACTORY_RESULTS is not set: set it to the folder for the JUnit XML")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 2, err
	}
	raw, err := os.Create(filepath.Join(dir, "go-test.json"))
	if err != nil {
		return 2, err
	}
	defer raw.Close()
	var stdout, stderr bytes.Buffer
	cmd := exec.Command("go", "test", "-json", "./...")
	cmd.Stdout, cmd.Stderr = io.MultiWriter(&stdout, raw), &stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = 5 * time.Second
	sigs := make(chan os.Signal, 2)
	signal.Notify(sigs, syscall.SIGTERM, syscall.SIGINT)
	defer signal.Stop(sigs)
	if err := cmd.Start(); err != nil {
		return 2, fmt.Errorf("run go test: %w", err)
	}
	pgid := cmd.Process.Pid
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var stopped string
	var werr error
	select {
	case werr = <-done:
	case sig := <-sigs:
		stopped = sig.String()
		if s, ok := sig.(syscall.Signal); ok {
			stopped = s.String()
		}
		syscall.Kill(-pgid, syscall.SIGTERM)
		select {
		case werr = <-done:
		case <-time.After(3 * time.Second):
			syscall.Kill(-pgid, syscall.SIGKILL)
			werr = <-done
		}
	}
	// Clean up orphans; ESRCH is fine.
	syscall.Kill(-pgid, syscall.SIGKILL)
	exit := suiterun.Exit{Stopped: stopped}
	if werr != nil {
		ee, ok := werr.(*exec.ExitError)
		if !ok {
			return 2, fmt.Errorf("run go test: %w", werr)
		}
		exit.Code = ee.ExitCode()
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			exit.Signal = ws.Signal().String()
		}
	}
	rep, err := suiterun.Parse(&stdout)
	if err != nil {
		return 2, err
	}
	rep.Stderr = stderr.String()
	rep.Exit = exit
	sum := rep.Summarize()
	if err := rep.WriteXML(dir, sum); err != nil {
		return 2, err
	}
	if !sum.Passed {
		fmt.Fprint(os.Stderr, sum.Log)
		return 1, nil
	}
	return 0, nil
}
