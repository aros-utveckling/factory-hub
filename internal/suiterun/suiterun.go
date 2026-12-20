// Package suiterun turns `go test -json` events into JUnit XML: one case per
// test, plus one case for the whole suite.
package suiterun

import (
	"bufio"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// SuiteCaseName is the name of the whole-suite case.
const SuiteCaseName = "T10: the whole test suite passes"

type event struct {
	Action      string
	Package     string
	ImportPath  string
	Test        string
	Output      string
	FailedBuild string
}

type testResult struct {
	Pkg, Name, Result string
	Output            strings.Builder
}

type pkgResult struct {
	Name   string
	Result string
	Build  strings.Builder
	Output strings.Builder // package-level output
	Failed bool
	Tests  []*testResult
	byName map[string]*testResult
}

// Report holds everything read from one run.
type Report struct {
	pkgs   map[string]*pkgResult
	order  []string
	Stderr string
}

// Parse reads test2json events. Lines that are not JSON are kept as package
// output of no package (ignored) so a stray line never aborts the run.
func Parse(r io.Reader) (*Report, error) {
	rep := &Report{pkgs: map[string]*pkgResult{}}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		var ev event
		if json.Unmarshal(sc.Bytes(), &ev) != nil {
			continue
		}
		name := ev.Package
		if name == "" {
			name = ev.ImportPath
		}
		if name == "" {
			continue
		}
		// build events carry an ImportPath like "pkg [pkg.test]"
		name, _, _ = strings.Cut(name, " [")
		p := rep.pkg(name)
		switch ev.Action {
		case "build-output":
			p.Build.WriteString(ev.Output)
			continue
		case "build-fail":
			p.Failed = true
			continue
		}
		if ev.FailedBuild != "" {
			p.Failed = true
		}
		if ev.Test == "" {
			switch ev.Action {
			case "output":
				p.Output.WriteString(ev.Output)
			case "pass", "fail", "skip":
				p.Result = ev.Action
			}
			continue
		}
		t := p.byName[ev.Test]
		if t == nil {
			t = &testResult{Pkg: name, Name: ev.Test}
			p.byName[ev.Test] = t
			p.Tests = append(p.Tests, t)
		}
		switch ev.Action {
		case "output":
			t.Output.WriteString(ev.Output)
		case "pass", "fail", "skip":
			t.Result = ev.Action
		}
	}
	return rep, sc.Err()
}

func (r *Report) pkg(name string) *pkgResult {
	p := r.pkgs[name]
	if p == nil {
		p = &pkgResult{Name: name, byName: map[string]*testResult{}}
		r.pkgs[name] = p
		r.order = append(r.order, name)
	}
	return p
}

func isPodmanSkip(t *testResult) bool {
	return t.Result == "skip" && strings.Contains(strings.ToLower(t.Output.String()), "podman")
}

// Summary is the verdict of the suite.
type Summary struct {
	Passed bool
	Log    string
}

// Summarize builds the suite verdict and its log.
func (r *Report) Summarize() Summary {
	var failedTests, builds, failedPkgs, podman []string
	for _, n := range r.order {
		p := r.pkgs[n]
		hasFailedTest := false
		for _, t := range p.Tests {
			switch {
			case t.Result == "fail":
				hasFailedTest = true
				failedTests = append(failedTests, p.Name+" "+t.Name)
			case isPodmanSkip(t):
				podman = append(podman, p.Name+" "+t.Name)
			}
		}
		if p.Build.Len() > 0 && (p.Failed || p.Result == "fail") {
			builds = append(builds, p.Name+":\n"+p.Build.String())
		} else if p.Failed || p.Result == "fail" {
			if !hasFailedTest {
				failedPkgs = append(failedPkgs, p.Name+":\n"+strings.TrimSpace(p.Output.String()))
			}
		}
	}
	if len(builds) == 0 && len(failedTests) == 0 && len(failedPkgs) == 0 && strings.TrimSpace(r.Stderr) != "" && len(r.pkgs) == 0 {
		builds = append(builds, "go test:\n"+r.Stderr)
	}
	var b strings.Builder
	section := func(title string, items []string) {
		if len(items) == 0 {
			return
		}
		fmt.Fprintf(&b, "%s\n", title)
		for _, it := range items {
			fmt.Fprintf(&b, "  %s\n", strings.ReplaceAll(strings.TrimRight(it, "\n"), "\n", "\n    "))
		}
	}
	section("Failed tests:", failedTests)
	section("Build errors:", builds)
	section("Failed packages:", failedPkgs)
	section("Skipped, podman missing:", podman)
	return Summary{Passed: len(failedTests)+len(builds)+len(failedPkgs) == 0, Log: b.String()}
}

type junitFailure struct {
	Message string `xml:"message,attr"`
	Text    string `xml:",chardata"`
}
type junitSkipped struct {
	Message string `xml:"message,attr,omitempty"`
}
type junitCase struct {
	Name      string        `xml:"name,attr"`
	Classname string        `xml:"classname,attr"`
	Failure   *junitFailure `xml:"failure,omitempty"`
	Skipped   *junitSkipped `xml:"skipped,omitempty"`
	SystemOut string        `xml:"system-out,omitempty"`
}
type junitSuite struct {
	Name     string      `xml:"name,attr"`
	Tests    int         `xml:"tests,attr"`
	Failures int         `xml:"failures,attr"`
	Skipped  int         `xml:"skipped,attr"`
	Cases    []junitCase `xml:"testcase"`
}
type junitSuites struct {
	XMLName xml.Name     `xml:"testsuites"`
	Suites  []junitSuite `xml:"testsuite"`
}

func skipMessage(t *testResult) string {
	var lines []string
	for _, l := range strings.Split(t.Output.String(), "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "=== ") || strings.HasPrefix(l, "--- ") {
			continue
		}
		lines = append(lines, l)
	}
	return strings.Join(lines, "\n")
}

func xmlSafe(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' || r == '\r' || r >= 0x20 && r != 0xFFFE && r != 0xFFFF {
			return r
		}
		return -1
	}, s)
}

// WriteXML writes go-test.xml and suite.xml into dir.
func (r *Report) WriteXML(dir string, s Summary) error {
	var all junitSuites
	names := append([]string(nil), r.order...)
	sort.Strings(names)
	for _, n := range names {
		p := r.pkgs[n]
		js := junitSuite{Name: p.Name}
		for _, t := range p.Tests {
			c := junitCase{Name: t.Name, Classname: p.Name}
			switch t.Result {
			case "fail":
				c.Failure = &junitFailure{Message: "test failed", Text: xmlSafe(t.Output.String())}
				js.Failures++
			case "skip":
				c.Skipped = &junitSkipped{Message: xmlSafe(skipMessage(t))}
				js.Skipped++
			}
			js.Cases = append(js.Cases, c)
		}
		js.Tests = len(js.Cases)
		all.Suites = append(all.Suites, js)
	}
	suite := junitSuite{Name: "suite", Tests: 1, Cases: []junitCase{{Name: SuiteCaseName, Classname: "suite"}}}
	if s.Passed {
		suite.Cases[0].SystemOut = xmlSafe(s.Log)
	} else {
		suite.Failures = 1
		suite.Cases[0].Failure = &junitFailure{Message: "the test suite failed", Text: xmlSafe(s.Log)}
	}
	write := func(file string, v any) error {
		out, err := xml.MarshalIndent(v, "", "  ")
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, file), append([]byte(xml.Header), out...), 0o644)
	}
	if err := write("go-test.xml", all); err != nil {
		return err
	}
	return write("suite.xml", junitSuites{Suites: []junitSuite{suite}})
}
