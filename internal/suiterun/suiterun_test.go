package suiterun_test

import (
	"encoding/xml"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/aros-utveckling/factory-hub/internal/suiterun"
)

type result struct {
	Suites []struct {
		Name  string `xml:"name,attr"`
		Cases []struct {
			Name    string  `xml:"name,attr"`
			Failure *string `xml:"failure"`
			Skipped *string `xml:"skipped"`
			Error   *string `xml:"error"`
		} `xml:"testcase"`
	} `xml:"testsuite"`
}

func readXML(t *testing.T, path string) result {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var r result
	if err := xml.Unmarshal(b, &r); err != nil {
		t.Fatal(err)
	}
	return r
}

// runSample runs scripts/test-results.sh on a sample and returns the exit
// code and the results folder.
func runSample(t *testing.T, sample string) (int, string) {
	t.Helper()
	out := t.TempDir()
	script, _ := filepath.Abs("../../scripts/test-results.sh")
	dir, _ := filepath.Abs(filepath.Join("testdata", sample))
	cmd := exec.Command(script, dir)
	cmd.Env = append(os.Environ(), "FACTORY_RESULTS="+out)
	if b, err := cmd.CombinedOutput(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return ee.ExitCode(), out
		}
		t.Fatalf("%v\n%s", err, b)
	}
	return 0, out
}

var t10 = regexp.MustCompile(`\bT10\b`)

func suiteCase(t *testing.T, out string) (failure *string, found bool) {
	t.Helper()
	for _, s := range readXML(t, filepath.Join(out, "suite.xml")).Suites {
		for _, c := range s.Cases {
			if t10.MatchString(c.Name) {
				return c.Failure, true
			}
		}
	}
	return nil, false
}

func names(t *testing.T, out string) string {
	t.Helper()
	var all []string
	for _, s := range readXML(t, filepath.Join(out, "go-test.xml")).Suites {
		for _, c := range s.Cases {
			all = append(all, c.Name)
		}
	}
	return strings.Join(all, "\n")
}

func TestSuiteRun(t *testing.T) {
	t.Run("T1: all tests pass, so the suite passes", func(t *testing.T) {
		code, out := runSample(t, "allpass")
		if code != 0 {
			t.Fatalf("exit code %d, want 0", code)
		}
		got := names(t, out)
		for _, want := range []string{"TestNumbered/T5:_adds", "TestNumbered/T6:_subtracts", "TestUntagged"} {
			if !strings.Contains(got, want) {
				t.Errorf("no case %q in:\n%s", want, got)
			}
		}
		f, found := suiteCase(t, out)
		if !found {
			t.Fatal("no T10 case")
		}
		if f != nil {
			t.Errorf("T10 case failed: %s", *f)
		}
	})
	t.Run("T2: a test without a T number fails the suite", func(t *testing.T) {
		code, out := runSample(t, "untagged-fail")
		if code == 0 {
			t.Fatal("exit code 0, want non-zero")
		}
		got := names(t, out)
		for _, want := range []string{"TestNumbered/T5:_adds", "TestUntaggedBreaks"} {
			if !strings.Contains(got, want) {
				t.Errorf("no case %q in:\n%s", want, got)
			}
		}
		f, found := suiteCase(t, out)
		if !found || f == nil {
			t.Fatalf("T10 case should fail (found=%v)", found)
		}
		if !strings.Contains(*f, "TestUntaggedBreaks") {
			t.Errorf("failure log does not name the test: %s", *f)
		}
	})
}

func TestSuiteRunBuildAndPodman(t *testing.T) {
	t.Run("T3: the code does not build", func(t *testing.T) {
		code, out := runSample(t, "nobuild")
		if code == 0 {
			t.Fatal("exit code 0, want non-zero")
		}
		f, found := suiteCase(t, out)
		if !found || f == nil {
			t.Fatalf("T10 case should fail (found=%v)", found)
		}
		for _, want := range []string{"Build errors:", "nobuild/bad", "undefined"} {
			if !strings.Contains(*f, want) {
				t.Errorf("failure log lacks %q: %s", want, *f)
			}
		}
	})
	t.Run("T4: podman skips are listed but do not fail", func(t *testing.T) {
		code, out := runSample(t, "podman-only")
		if code != 0 {
			t.Fatalf("exit code %d, want 0", code)
		}
		f, found := suiteCase(t, out)
		if !found {
			t.Fatal("no T10 case")
		}
		if f != nil {
			t.Fatalf("T10 case failed: %s", *f)
		}
		b, _ := os.ReadFile(filepath.Join(out, "suite.xml"))
		if !strings.Contains(string(b), "TestNeedsPodman") || !strings.Contains(string(b), "Skipped, podman missing:") {
			t.Errorf("log does not list the skip:\n%s", b)
		}
	})
}

func TestSuiteRunUnfinished(t *testing.T) {
	t.Run("T12: a panic while a parallel test is still running", func(t *testing.T) {
		code, out := runSample(t, "parallel-panic")
		if code == 0 {
			t.Fatal("exit code 0, want non-zero")
		}
		found := false
		for _, s := range readXML(t, filepath.Join(out, "go-test.xml")).Suites {
			for _, c := range s.Cases {
				if c.Name == "TestSlow/T5:_waits" {
					found = true
					if c.Error == nil || c.Failure != nil || c.Skipped != nil {
						t.Errorf("want only an error element: %+v", c)
					}
				}
			}
		}
		if !found {
			t.Fatalf("no case TestSlow/T5:_waits in:\n%s", names(t, out))
		}
		raw, _ := os.ReadFile(filepath.Join(out, "go-test.xml"))
		if !regexp.MustCompile(`errors="[1-9]`).Match(raw) {
			t.Errorf("no suite with errors >= 1:\n%s", raw)
		}
		f, ok := suiteCase(t, out)
		if !ok || f == nil {
			t.Fatalf("T10 case should fail (found=%v)", ok)
		}
		for _, want := range []string{"Unfinished tests:", "TestSlow/T5:_waits"} {
			if !strings.Contains(*f, want) {
				t.Errorf("log lacks %q: %s", want, *f)
			}
		}
	})
	t.Run("T13: a project with no tests", func(t *testing.T) {
		code, out := runSample(t, "notests")
		if code == 0 {
			t.Fatal("exit code 0, want non-zero")
		}
		f, ok := suiteCase(t, out)
		if !ok || f == nil {
			t.Fatalf("T10 case should fail (found=%v)", ok)
		}
		if !strings.Contains(*f, "No tests ran:") {
			t.Errorf("log lacks 'No tests ran:': %s", *f)
		}
	})
}

func parseCanned(t *testing.T, lines ...string) *suiterun.Report {
	t.Helper()
	r, err := suiterun.Parse(strings.NewReader(strings.Join(lines, "\n") + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

const (
	evRun  = `{"Action":"run","Package":"p","Test":"TestA"}`
	evPass = `{"Action":"pass","Package":"p","Test":"TestA"}`
	evFail = `{"Action":"fail","Package":"p","Test":"TestA"}`
	pkgOK  = `{"Action":"pass","Package":"p"}`
	pkgBad = `{"Action":"fail","Package":"p"}`
)

func TestSummarizeExit(t *testing.T) {
	t.Run("signal", func(t *testing.T) {
		r := parseCanned(t, evRun, evPass, pkgOK)
		r.Exit.Signal = "killed"
		s := r.Summarize()
		if s.Passed || !strings.Contains(s.Log, "go test was killed:") || !strings.Contains(s.Log, "killed") {
			t.Errorf("%+v", s)
		}
	})
	t.Run("stopped", func(t *testing.T) {
		r := parseCanned(t, evRun, evPass, pkgOK)
		r.Exit.Stopped = "terminated"
		s := r.Summarize()
		if s.Passed || !strings.Contains(s.Log, "go test was killed:") || !strings.Contains(s.Log, "terminated") {
			t.Errorf("%+v", s)
		}
	})
	t.Run("error code without failures", func(t *testing.T) {
		r := parseCanned(t, evRun, evPass, pkgOK)
		r.Exit.Code = 3
		r.Stderr = "oops\n"
		s := r.Summarize()
		if s.Passed || !strings.Contains(s.Log, "go test ended with an error:") || !strings.Contains(s.Log, "exit code 3") || !strings.Contains(s.Log, "oops") {
			t.Errorf("%+v", s)
		}
	})
	t.Run("error code with a failed test", func(t *testing.T) {
		r := parseCanned(t, evRun, evFail, pkgBad)
		r.Exit.Code = 1
		s := r.Summarize()
		if s.Passed || strings.Contains(s.Log, "ended with an error") {
			t.Errorf("%+v", s)
		}
	})
	t.Run("package without a final result", func(t *testing.T) {
		r := parseCanned(t, evRun, evPass)
		s := r.Summarize()
		if s.Passed || !strings.Contains(s.Log, "Packages without a final result:") || !strings.Contains(s.Log, "p\n") {
			t.Errorf("%+v", s)
		}
	})
	t.Run("unfinished test and errors count", func(t *testing.T) {
		r := parseCanned(t, evRun, `{"Action":"output","Package":"p","Test":"TestA","Output":"partial\n"}`)
		s := r.Summarize()
		if s.Passed || !strings.Contains(s.Log, "Unfinished tests:") || !strings.Contains(s.Log, "p TestA") {
			t.Errorf("%+v", s)
		}
		dir := t.TempDir()
		if err := r.WriteXML(dir, s); err != nil {
			t.Fatal(err)
		}
		raw, _ := os.ReadFile(filepath.Join(dir, "go-test.xml"))
		x := string(raw)
		if !strings.Contains(x, `errors="1"`) || !strings.Contains(x, `<error message="test did not finish">`) || strings.Contains(x, "<failure") {
			t.Errorf("bad xml:\n%s", x)
		}
	})
	t.Run("clean run passes", func(t *testing.T) {
		if s := parseCanned(t, evRun, evPass, pkgOK).Summarize(); !s.Passed {
			t.Errorf("%+v", s)
		}
	})
}
