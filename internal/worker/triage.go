package worker

import (
	"encoding/json"
	"fmt"
	"strings"
)

// FailedTest is a failed or blocked test with its newest result from a
// test run (RQ-32).
type FailedTest struct {
	Number         int64  `json:"number"`
	Title          string `json:"title"`
	Requirement    int64  `json:"requirement"`
	ReqTitle       string `json:"requirement_title"`
	Result         string `json:"result"`
	Log            string `json:"log"`
	Commit         string `json:"commit"`
	At             string `json:"at"`
	LastPassCommit string `json:"last_pass_commit"`
	LastPassAt     string `json:"last_pass_at"`
}

// FixSummary is a fix task in a triage claim.
type FixSummary struct {
	TaskID int64   `json:"task_id"`
	State  string  `json:"state"`
	Title  string  `json:"title"`
	Brief  string  `json:"brief"`
	Tests  []int64 `json:"tests"`
}

// TriageClaim is a triage claim's content (RQ-32).
type TriageClaim struct {
	Tests  []FailedTest `json:"tests"`
	Merged []struct {
		TaskID  int64  `json:"task_id"`
		Kind    string `json:"kind"`
		Commit  string `json:"commit"`
		Summary string `json:"summary"`
		At      string `json:"at"`
	} `json:"merged_since"`
	Queue        []FixSummary `json:"bugfix_queue"`
	Cancelled    []FixSummary `json:"cancelled_fixes"`
	Capabilities []string     `json:"capabilities"`
}

// FixOut is a new fix task in a triage report (RQ-33).
type FixOut struct {
	Title        string   `json:"title"`
	Brief        string   `json:"brief"`
	Criteria     string   `json:"criteria"`
	Priority     int      `json:"priority"`
	Tests        []int64  `json:"tests"`
	Capabilities []string `json:"capabilities,omitempty"`
}

// AddTo adds tests to an unfinished fix task.
type AddTo struct {
	Task  int64   `json:"task"`
	Tests []int64 `json:"tests"`
}

// NotFixed is a test that gets no fix task, and why.
type NotFixed struct {
	Test   int64  `json:"test"`
	Reason string `json:"reason"`
}

type triageAnswer struct {
	Summary  string     `json:"summary"`
	Fixes    []FixOut   `json:"fixes"`
	AddTo    []AddTo    `json:"add_to"`
	NotFixed []NotFixed `json:"not_fixed"`
}

const triageSchema = `{"type":"object","additionalProperties":false,"required":["summary","fixes","add_to","not_fixed"],"properties":{` +
	`"summary":{"type":"string","description":"One line for the log."},` +
	`"fixes":{"type":"array","items":{"type":"object","additionalProperties":false,"required":["title","brief","criteria","priority","tests"],"properties":{` +
	`"title":{"type":"string","maxLength":80},"brief":{"type":"string","description":"What fails, the likely cause and where to look."},` +
	`"criteria":{"type":"string","description":"Acceptance criteria: at least that the covered tests pass."},` +
	`"priority":{"type":"integer","minimum":1,"maximum":5},` +
	`"tests":{"type":"array","items":{"type":"integer"},"description":"Numbers of the failed tests this fix covers."},` +
	`"capabilities":{"type":"array","items":{"type":"string"},"description":"From the capability list only. Leave it out if the fix needs none."}}}},` +
	`"add_to":{"type":"array","items":{"type":"object","additionalProperties":false,"required":["task","tests"],"properties":{` +
	`"task":{"type":"integer","description":"An unfinished fix task from the bugfix queue."},"tests":{"type":"array","items":{"type":"integer"}}}}},` +
	`"not_fixed":{"type":"array","items":{"type":"object","additionalProperties":false,"required":["test","reason"],"properties":{` +
	`"test":{"type":"integer"},"reason":{"type":"string","description":"Why no fix task: what the human must decide or do."}}}}}}`

func triageRole(project string) string {
	return `You triage failed tests of the project "` + project + `": you turn them into fix tasks for unattended workers, or say why a test gets none. ` + readOnly + `

How to work:
- Read each test's log, its requirement, and the commits merged since it last passed. Read the code to find the likely cause.
- Group tests that fail for the same cause into one fix task. Few, focused fix tasks are best.
- Give each fix task a title, a brief (what fails, the likely cause, where to look), acceptance criteria (at least: the covered tests pass), a priority from 1 (lowest) to 5 (highest), the numbers of the tests it covers, and the capabilities it needs from the capability list only, if any.
- If an unfinished fix task in the bugfix queue has the same cause, add the test to it with add_to instead of a new task.
- The human cancelled the fix tasks listed as cancelled. Do not make the same fix again: try another way, or say why not.
- A test is "blocked" when it could not run or gave no result: an error, a skip, time or memory that ran out, or no result at all. A test with no result usually has a name without its T number as a whole word, such as TestT3_Moves: a fix must rename it, for example to "T3 the snake moves".
- Give a reason in not_fixed instead of a fix when the test can't be fixed by changing code: the requirement is unclear or contradicts another, the test needs a human, or the failure is outside the project, like a registry that is down. Say what the human must decide or do.
- Cover each failed test exactly once: in one fix, one add_to, or not_fixed.
- Write in the language of the requirements.

Put your whole answer in the structured output: summary, fixes, add_to and not_fixed (each may be empty).`
}

func writeFailedTest(b *strings.Builder, t FailedTest) {
	fmt.Fprintf(b, "## T%d: %s (requirement R%d: %s)\n\nResult: %s at %s on commit %s\n", t.Number, t.Title, t.Requirement, t.ReqTitle, t.Result, t.At, t.Commit)
	if t.LastPassCommit != "" {
		fmt.Fprintf(b, "Last passed: %s on commit %s\n", t.LastPassAt, t.LastPassCommit)
	} else {
		b.WriteString("Never passed in a test run.\n")
	}
	if l := strings.TrimSpace(t.Log); l != "" {
		fmt.Fprintf(b, "Log:\n```\n%s\n```\n", clip(l, 8000))
	}
	b.WriteString("\n")
}

func writeFixes(b *strings.Builder, fs []FixSummary) {
	if len(fs) == 0 {
		b.WriteString("None.\n\n")
	}
	for _, f := range fs {
		fmt.Fprintf(b, "- #%d %s (%s), tests %s: %s\n", f.TaskID, f.Title, f.State, testList(f.Tests), clip(f.Brief, 500))
	}
	b.WriteString("\n")
}

func testList(ns []int64) string {
	var s []string
	for _, n := range ns {
		s = append(s, fmt.Sprintf("T%d", n))
	}
	return orNone(s)
}

// triagePrompt is the task for one triage run, built only from the claim
// (WK-15).
func triagePrompt(c *Claim) string {
	var b strings.Builder
	b.WriteString(projectHead(c))
	t := c.Triage
	if t == nil {
		return b.String()
	}
	b.WriteString("# Failed tests\n\n")
	for _, ft := range t.Tests {
		writeFailedTest(&b, ft)
	}
	b.WriteString("# Merged since the first of these tests last passed\n\n")
	if len(t.Merged) == 0 {
		b.WriteString("None.\n")
	}
	for _, m := range t.Merged {
		fmt.Fprintf(&b, "- %s task #%d, commit %s at %s: %s\n", m.Kind, m.TaskID, m.Commit, m.At, clip(m.Summary, 500))
	}
	b.WriteString("\n# Bugfix queue: unfinished fix tasks\n\n")
	writeFixes(&b, t.Queue)
	b.WriteString("# Fix tasks the human cancelled\n\n")
	writeFixes(&b, t.Cancelled)
	fmt.Fprintf(&b, "# Capability list\n\n%s\n\n", orNone(t.Capabilities))
	b.WriteString("Cover each failed test exactly once: in a fix task, added to an unfinished one, or with a reason why not.\n")
	return b.String()
}

func buildTriage(output json.RawMessage) (report, []string) {
	var a triageAnswer
	if p := decodeAnswer(output, &a); p != nil {
		return report{}, p
	}
	var p []string
	for i, f := range a.Fixes {
		l := fmt.Sprintf("fix %d", i+1)
		if strings.TrimSpace(f.Title) == "" || strings.TrimSpace(f.Brief) == "" || strings.TrimSpace(f.Criteria) == "" {
			p = append(p, l+": title, brief and criteria are all required")
		}
		if f.Priority < 1 || f.Priority > 5 {
			p = append(p, l+": priority must be 1 to 5")
		}
		if len(f.Tests) == 0 {
			p = append(p, l+": name the tests it covers")
		}
	}
	for i, n := range a.NotFixed {
		if strings.TrimSpace(n.Reason) == "" {
			p = append(p, fmt.Sprintf("not_fixed %d: give the reason", i+1))
		}
	}
	if len(p) > 0 {
		return report{}, p
	}
	return report{Outcome: "success", Summary: summaryOr(a.Summary, "Triaged the failed tests."), Fixes: a.Fixes, AddTo: a.AddTo, NotFixed: a.NotFixed}, nil
}
