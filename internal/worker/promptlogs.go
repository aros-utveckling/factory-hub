package worker

import (
	"fmt"
	"sort"
	"strings"
)

// promptLogLimit is the most characters of test logs one prompt holds,
// all logs together.
const promptLogLimit = 60000

// testLog is one test's log for a prompt.
type testLog struct {
	Test int64
	Log  string
}

// logGroup is one log text and the tests that share it.
type logGroup struct {
	N     int // 1, 2, ...: "log 1"
	Tests []int64
	Log   string
}

// groupLogs puts tests with the same log together, in the order the logs
// first appear. Tests with an empty log are in no group. It also returns
// each test's group number.
func groupLogs(ls []testLog) ([]logGroup, map[int64]int) {
	var groups []logGroup
	byText := map[string]int{}
	of := map[int64]int{}
	for _, l := range ls {
		text := strings.TrimSpace(l.Log)
		if text == "" {
			continue
		}
		i, ok := byText[text]
		if !ok {
			i = len(groups)
			byText[text] = i
			groups = append(groups, logGroup{N: i + 1, Log: text})
		}
		groups[i].Tests = append(groups[i].Tests, l.Test)
		of[l.Test] = i + 1
	}
	return groups, of
}

// shareBudget splits total characters fairly between texts of the given
// lengths: short ones get all they need, and the rest share what is left
// equally.
func shareBudget(lens []int, total int) []int {
	out := make([]int, len(lens))
	order := make([]int, len(lens))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool { return lens[order[a]] < lens[order[b]] })
	left := total
	for k, i := range order {
		share := left / (len(order) - k)
		out[i] = min(lens[i], share)
		left -= out[i]
	}
	return out
}

// cutMiddle keeps the start and the end of s within n characters and
// says how much it cut.
func cutMiddle(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	note := fmt.Sprintf("\n[... %d of %d characters cut here: all logs in this prompt share a limit of %d ...]\n", len(r)-n, len(r), promptLogLimit)
	head := n / 2
	return string(r[:head]) + note + string(r[len(r)-(n-head):])
}

// writeLogGroups writes each log once, with the tests it belongs to,
// within promptLogLimit characters in all.
func writeLogGroups(b *strings.Builder, groups []logGroup) {
	lens := make([]int, len(groups))
	for i, g := range groups {
		lens[i] = len([]rune(g.Log))
	}
	shares := shareBudget(lens, promptLogLimit)
	for i, g := range groups {
		fmt.Fprintf(b, "## Log %d, of %s\n\n```\n%s\n```\n\n", g.N, testList(g.Tests), cutMiddle(g.Log, shares[i]))
	}
}

// writeFailedTests lists every test with its result, then each distinct
// log once (RQ-32, TQ-34).
func writeFailedTests(b *strings.Builder, ts []FailedTest) {
	var ls []testLog
	for _, t := range ts {
		ls = append(ls, testLog{t.Number, t.Log})
	}
	groups, of := groupLogs(ls)
	for _, t := range ts {
		fmt.Fprintf(b, "## T%d: %s (requirement R%d: %s)\n\nResult: %s at %s on commit %s\n", t.Number, t.Title, t.Requirement, t.ReqTitle, t.Result, t.At, t.Commit)
		if t.LastPassCommit != "" {
			fmt.Fprintf(b, "Last passed: %s on commit %s\n", t.LastPassAt, t.LastPassCommit)
		} else {
			b.WriteString("Never passed in a test run.\n")
		}
		if n := of[t.Number]; n > 0 {
			fmt.Fprintf(b, "Log: log %d below.\n", n)
		} else {
			b.WriteString("No log.\n")
		}
		b.WriteString("\n")
	}
	if len(groups) > 0 {
		b.WriteString("# Logs\n\nEach log is shown once, with the tests it belongs to.\n\n")
		writeLogGroups(b, groups)
	}
}
