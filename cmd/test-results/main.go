// Command test-results runs `go test -json ./...` in the current directory and
// writes JUnit XML, plus one whole-suite case (T10), to $FACTORY_RESULTS.
package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"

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
	var stdout, stderr bytes.Buffer
	cmd := exec.Command("go", "test", "-json", "./...")
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if _, ok := err.(*exec.ExitError); !ok {
			return 2, fmt.Errorf("run go test: %w", err)
		}
	}
	rep, err := suiterun.Parse(&stdout)
	if err != nil {
		return 2, err
	}
	rep.Stderr = stderr.String()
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
