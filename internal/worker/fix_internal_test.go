package worker

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// C47: the fix prompt explains WK-52 and WK-56, and the report form has
// changed tests with a reason. Build prompts explain WK-52 where they ask
// for the project's test command.
func TestC47_FixPromptExplainsResultsAndTestChanges(t *testing.T) {
	s := &BoxSettings{Projects: []ProjectBox{{ProjectID: 1, Repo: "r", Image: "i@sha256:" + strings.Repeat("a", 64)}}}
	if err := s.check(); err != nil {
		t.Fatal(err)
	}
	c := &Claim{Kind: "fix", TaskID: 9, Fix: &FixClaim{Title: "Snake stuck", Brief: "b", Criteria: "T3 passes", TestCommand: "npm test",
		Tests: []FailedTest{{Number: 3, Title: "moves", Requirement: 1, Result: "blocked", Log: "Missing: no result for T3"}}}}
	c.Project.Name = "snake"
	w := &Worker{boxes: s, boxChecks: map[int64]*boxCheck{}}
	r := &buildRun{w: w, c: c, pb: &s.Projects[0]}
	role, prompt := r.fixRole(), fixPrompt(c, false)
	for _, want := range []string{"FACTORY_RESULTS", "JUnit XML", "whole word", "TestT3_Grows", "Never weaken, skip or delete a test", "to make an unreliable test reliable", "without changing what it checks", "changed_tests", "project_test_command", "1h0m0s"} {
		if !strings.Contains(role, want) {
			t.Errorf("the fix role misses %q", want)
		}
	}
	for _, want := range []string{"T3", "Missing: no result for T3", "npm test", "Snake stuck"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("the fix prompt misses %q", want)
		}
	}
	var schema struct {
		Required   []string `json:"required"`
		Properties map[string]struct {
			Items struct {
				Required []string `json:"required"`
			} `json:"items"`
		} `json:"properties"`
	}
	if err := json.Unmarshal([]byte(fixSchema), &schema); err != nil {
		t.Fatal(err)
	}
	ct := schema.Properties["changed_tests"].Items.Required
	if !strings.Contains(strings.Join(schema.Required, ","), "changed_tests") || strings.Join(ct, ",") != "test,reason" {
		t.Errorf("changed_tests in the form: required %v, items %v", schema.Required, ct)
	}
	if _, ok := schema.Properties["new_tasks"]; ok {
		t.Error("a fix may not add tasks")
	}
	c.Kind, c.Build, c.Fix = "build", &BuildClaim{}, nil
	if b := r.role(); !strings.Contains(b, "FACTORY_RESULTS") || !strings.Contains(b, "whole word") {
		t.Error("the build role asks for the project's test command without WK-52")
	}
	if !strings.Contains(buildSchema, "FACTORY_RESULTS") || !strings.Contains(fixSchema, "FACTORY_RESULTS") {
		t.Error("the forms ask for a test command without FACTORY_RESULTS")
	}
	if strings.Contains(splitRole("p"), "TestT12_SavesTheGame,") || !strings.Contains(splitRole("p"), "whole word") {
		t.Error("the split role still names tests without a whole-word T number")
	}
}

// WK-29: triage keeps to the weekly pace, as planning does.
func TestWK29_TriageKeepsThePace(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	u := &Usage{FiveHour: 0.1, Week: 0.8, FiveReset: now.Add(time.Hour), WeekReset: now.Add(6 * 24 * time.Hour), Status: "allowed"}
	if until, _, _ := gate("triage", u, Limits{PaceAhead: 0.25, CapWeek: 0.9, Cap5h: 0.9}, now); until.IsZero() {
		t.Error("triage ran ahead of the weekly pace")
	}
	if until, _, _ := gate("write", u, Limits{PaceAhead: 0.25, CapWeek: 0.9, Cap5h: 0.9}, now); !until.IsZero() {
		t.Error("write was held back")
	}
}

// The triage form allows titles of at most 60 characters, as the hub
// does; a longer one goes back to Claude before it reaches the hub.
func TestTriageTitleLimitIs60(t *testing.T) {
	var schema struct {
		Properties map[string]struct {
			Items struct {
				Properties map[string]struct {
					MaxLength int `json:"maxLength"`
				} `json:"properties"`
			} `json:"items"`
		} `json:"properties"`
	}
	if err := json.Unmarshal([]byte(triageSchema), &schema); err != nil {
		t.Fatal(err)
	}
	if n := schema.Properties["fixes"].Items.Properties["title"].MaxLength; n != 60 {
		t.Fatalf("the form allows %d characters", n)
	}
	answer := func(title string) json.RawMessage {
		b, _ := json.Marshal(triageAnswer{Summary: "s", Fixes: []FixOut{{Title: title, Brief: "b", Criteria: "c", Priority: 3, Tests: []int64{1}}}})
		return b
	}
	if _, p := buildTriage(answer(strings.Repeat("é", 60))); p != nil {
		t.Fatalf("60 characters refused: %v", p)
	}
	if _, p := buildTriage(answer(strings.Repeat("é", 61))); len(p) != 1 || !strings.Contains(p[0], "at most 60") {
		t.Fatalf("61 characters: %v", p)
	}
}
