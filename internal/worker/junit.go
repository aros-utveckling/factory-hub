package worker

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Limits when reading result files from a box (WK-52).
const (
	maxXMLDepth = 64
	maxCases    = 20000
	// maxLog is the longest log sent for one test; the hub takes 64 KB.
	maxLog = 60 << 10
)

// testNumber finds test numbers like T3 as whole words in a case name.
var testNumber = regexp.MustCompile(`\bT([0-9]{1,9})\b`)

// Test results as the hub names them.
const (
	resultPass    = "pass"
	resultFail    = "fail"
	resultBlocked = "blocked"
)

// TestResult is one test's result in a test report (RQ-14).
type TestResult struct {
	Test   int64  `json:"test"`
	Result string `json:"result"`
	Log    string `json:"log,omitempty"`
}

// junitCase is one test case as read from a result file.
type junitCase struct {
	Name    string
	State   string // pass, fail, error or skip
	Message string
}

// resultFile is a result file a box sent.
type resultFile struct {
	Name string
	Data []byte
}

// readJUnit reads the cases of one JUnit file. It refuses a file that is
// too deep or has too many cases, and only reads what it needs.
func readJUnit(data []byte, budget *int) ([]junitCase, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = true
	dec.Entity = map[string]string{}
	dec.CharsetReader = func(label string, r io.Reader) (io.Reader, error) {
		if strings.EqualFold(label, "utf-8") || strings.EqualFold(label, "us-ascii") {
			return r, nil
		}
		return nil, fmt.Errorf("charset %q is not supported", label)
	}
	var cases []junitCase
	var cur *junitCase
	var inside string // failure, error or skipped while in one
	var text strings.Builder
	depth := 0
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if depth > maxXMLDepth {
				return nil, fmt.Errorf("nested more than %d deep", maxXMLDepth)
			}
			switch {
			case t.Name.Local == "testcase" && cur == nil:
				if *budget <= 0 {
					return nil, fmt.Errorf("more than %d test cases", maxCases)
				}
				*budget--
				// Only the name counts (WK-52); a class name may be a
				// file name that holds a number.
				cases = append(cases, junitCase{Name: attr(t, "name"), State: "pass"})
				cur = &cases[len(cases)-1]
			case cur != nil && inside == "" && (t.Name.Local == "failure" || t.Name.Local == "error" || t.Name.Local == "skipped"):
				inside = t.Name.Local
				text.Reset()
				state := map[string]string{"failure": "fail", "error": "error", "skipped": "skip"}[t.Name.Local]
				if rank(state) > rank(cur.State) {
					cur.State = state
				}
				if m := attr(t, "message"); m != "" {
					cur.Message += t.Name.Local + ": " + m + "\n"
				} else {
					cur.Message += t.Name.Local + "\n"
				}
			}
		case xml.CharData:
			if inside != "" && text.Len() < maxLog {
				text.Write(t)
			}
		case xml.EndElement:
			depth--
			switch {
			case cur != nil && t.Name.Local == inside:
				if s := strings.TrimSpace(text.String()); s != "" {
					cur.Message += s + "\n"
				}
				inside = ""
			case cur != nil && t.Name.Local == "testcase" && inside == "":
				cur = nil
			}
		}
	}
	return cases, nil
}

func attr(t xml.StartElement, name string) string {
	for _, a := range t.Attr {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

// rank orders a case's states: any failure wins, then error or skip.
func rank(state string) int {
	switch state {
	case "fail":
		return 3
	case "error":
		return 2
	case "skip":
		return 1
	}
	return 0
}

// testRunEnd is how the test command ended, for the logs of blocked
// tests (WK-53).
type testRunEnd struct {
	TimedOut bool
	Limit    string
	OOM      bool
	DiskFull bool
	Exit     int
	Output   string
	Problems []string // result files that were refused
}

// note says why tests may be blocked, or nothing.
func (e testRunEnd) note() string {
	var n []string
	if e.TimedOut {
		n = append(n, "Time ran out: the test command was stopped after "+e.Limit+".")
	}
	if e.OOM {
		n = append(n, "The test box ran out of memory: a process was killed by the memory limit.")
	}
	if e.DiskFull {
		n = append(n, "The test box ran out of disk space.")
	}
	return strings.Join(n, "\n")
}

// testResults turns the result files into one result per given test
// (WK-52). A test with no case is blocked as missing.
func testResults(tests []int64, files []resultFile, end testRunEnd) []TestResult {
	byTest := map[int64][]junitCase{}
	budget := maxCases
	for _, f := range files {
		cases, err := readJUnit(f.Data, &budget)
		if err != nil {
			end.Problems = append(end.Problems, fmt.Sprintf("%s was refused: %v", f.Name, err))
			continue
		}
		for _, c := range cases {
			seen := map[int64]bool{}
			for _, m := range testNumber.FindAllStringSubmatch(c.Name, -1) {
				n, err := strconv.ParseInt(m[1], 10, 64)
				if err != nil || seen[n] {
					continue
				}
				seen[n] = true
				byTest[n] = append(byTest[n], c)
			}
		}
	}
	note := end.note()
	refused := strings.Join(end.Problems, "\n")
	var out []TestResult
	for _, t := range tests {
		cases := byTest[t]
		if len(cases) == 0 {
			log := fmt.Sprintf("Missing: no result for T%d. No test case had T%d as a whole word in its name, or the test command did not write it to FACTORY_RESULTS as JUnit XML.", t, t)
			out = append(out, TestResult{Test: t, Result: resultBlocked, Log: cutLog(joinLog(note, log, refused, outputTail(end)))})
			continue
		}
		worst := 0
		for _, c := range cases {
			worst = max(worst, rank(c.State))
		}
		r := TestResult{Test: t, Result: resultPass}
		switch {
		case worst == 3:
			r.Result = resultFail
		case worst > 0:
			r.Result = resultBlocked
		}
		if r.Result != resultPass {
			var lines []string
			for _, c := range cases {
				if c.State != "pass" {
					lines = append(lines, c.State+": "+c.Name+"\n"+strings.TrimSpace(c.Message))
				}
			}
			extra := ""
			if r.Result == resultBlocked {
				extra = note
			}
			r.Log = cutLog(joinLog(extra, strings.Join(lines, "\n\n")))
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Test < out[j].Test })
	return out
}

func outputTail(e testRunEnd) string {
	if strings.TrimSpace(e.Output) == "" {
		return ""
	}
	return fmt.Sprintf("Exit code %d. End of the output:\n%s", e.Exit, lastBytes(e.Output, 8<<10))
}

func joinLog(parts ...string) string {
	var keep []string
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			keep = append(keep, p)
		}
	}
	return strings.Join(keep, "\n\n")
}

func lastBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[len(s)-n:]
	for !utf8.ValidString(s[:min(4, len(s))]) && len(s) > 0 {
		s = s[1:]
	}
	return "…" + s
}

// cutLog removes control characters, apart from new lines and tabs, and
// cuts the log to what the hub keeps.
func cutLog(s string) string {
	s = strings.ToValidUTF8(s, "?")
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if len(s) <= maxLog {
		return s
	}
	cut := maxLog
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "\n… (cut)"
}
