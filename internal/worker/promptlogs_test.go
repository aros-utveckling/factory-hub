package worker

import (
	"fmt"
	"strings"
	"testing"
)

// bigLog is an output of n characters with a marked start and end.
func bigLog(tag string, n int) string {
	body := strings.Repeat("npm ERR! network request failed\n", n/32+1)
	return "START " + tag + "\n" + body[:n-len("START "+tag+"\n")-len("\nEND "+tag)] + "\nEND " + tag
}

// Prompt size: 100 blocked tests that share one output list every test,
// show the output once with the tests it belongs to, and stay within the
// log limit. Different big logs share the limit fairly and say when they
// are cut.
func TestPromptLogs_100BlockedTestsShareOneOutput(t *testing.T) {
	shared := bigLog("shared", 30000)
	var tests []FailedTest
	var results []TestResult
	for n := int64(1); n <= 100; n++ {
		tests = append(tests, FailedTest{Number: n, Title: fmt.Sprintf("test %d", n), Requirement: 1, Result: "blocked", Log: shared})
		results = append(results, TestResult{Test: n, Result: "blocked", Log: shared})
	}
	c := &Claim{Kind: "triage", Triage: &TriageClaim{Tests: tests}}
	f := &Claim{Kind: "fix", Fix: &FixClaim{Title: "t", Tests: tests}}
	for name, text := range map[string]string{"triage prompt": triagePrompt(c), "fix prompt": fixPrompt(f, false), "fix test output": notPassed(results)} {
		if n := strings.Count(text, "START shared"); n != 1 {
			t.Errorf("%s: the shared output is shown %d times", name, n)
		}
		for n := 1; n <= 100; n++ {
			if !strings.Contains(text, fmt.Sprintf("T%d ", n)) && !strings.Contains(text, fmt.Sprintf("T%d:", n)) {
				t.Errorf("%s: T%d is not listed", name, n)
			}
		}
		if !strings.Contains(text, "Log 1, of T1, T2, T3") || !strings.Contains(text, "T99, T100") {
			t.Errorf("%s: the log does not name its tests", name)
		}
		if len(text) > promptLogLimit+30000 {
			t.Errorf("%s: %d characters", name, len(text))
		}
	}

	// Three different logs: the short one whole, the two long ones cut to
	// equal shares, within the limit, each saying it was cut.
	small, a, b := bigLog("small", 1000), bigLog("a", 50000), bigLog("b", 80000)
	var sb strings.Builder
	writeFailedTests(&sb, []FailedTest{{Number: 1, Log: a}, {Number: 2, Log: small}, {Number: 3, Log: b}, {Number: 4, Log: a}})
	text := sb.String()
	if !strings.Contains(text, small) {
		t.Error("the short log is cut")
	}
	for _, tag := range []string{"a", "b"} {
		if !strings.Contains(text, "START "+tag) || !strings.Contains(text, "END "+tag) {
			t.Errorf("log %s lost its start or end", tag)
		}
	}
	if strings.Count(text, "characters cut here") != 2 {
		t.Errorf("want 2 cut notes:\n%s", text[:500])
	}
	share := (promptLogLimit - 1000) / 2
	for _, l := range []string{a, b} {
		cut := len([]rune(l)) - share
		if !strings.Contains(text, fmt.Sprintf("[... %d of %d characters cut here", cut, len([]rune(l)))) {
			t.Errorf("a long log does not get an equal share: want %d cut", cut)
		}
	}
	if !strings.Contains(text, "Log 1, of T1, T4") {
		t.Error("T1 and T4 share log 1")
	}
	if got := shareBudget([]int{10, 100, 100}, 110); got[0] != 10 || got[1] != 50 || got[2] != 50 {
		t.Errorf("shares %v", got)
	}
}
