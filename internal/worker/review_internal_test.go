package worker

import (
	"slices"
	"strings"
	"testing"
)

func reviewRunFor(model string) *buildRun {
	w := &Worker{boxes: &BoxSettings{}, cfg: Config{Model: model}, boxChecks: map[int64]*boxCheck{1: {OK: true, Tools: map[string]string{}, Missing: map[string]bool{}}}}
	w.boxes.check()
	c := &Claim{RunID: 7, Kind: "review", Review: &ReviewClaim{Commit: "abc", BaseBranch: "main"}}
	c.Project.Name = "snake"
	return &buildRun{w: w, c: c, pb: &ProjectBox{ProjectID: 1}, reviewing: true}
}

func argAfter(a []string, name string) string {
	if i := slices.Index(a, name); i >= 0 && i+1 < len(a) {
		return a[i+1]
	}
	return ""
}

// reviewArgs: a new session, opus whatever the worker's model, the review's
// schema and role; only a correction resumes.
func TestReviewArgs(t *testing.T) {
	for _, model := range []string{"", "haiku"} {
		r := reviewRunFor(model)
		a := r.reviewArgs("sess-1", false)
		if argAfter(a, "--session-id") != "sess-1" || slices.Contains(a, "--resume") {
			t.Errorf("model %q: want --session-id and no --resume: %v", model, a)
		}
		if argAfter(a, "--model") != "opus" || strings.Contains(strings.Join(a, " "), "haiku") {
			t.Errorf("model %q: want one --model opus: %v", model, a)
		}
		if argAfter(a, "--json-schema") != reviewSchema || !strings.Contains(argAfter(a, "--append-system-prompt"), "fresh reviewer") {
			t.Errorf("model %q: the review's schema and role are not in the args", model)
		}
		if b := r.reviewArgs("sess-1", true); argAfter(b, "--resume") != "sess-1" || slices.Contains(b, "--session-id") || argAfter(b, "--model") != "opus" {
			t.Errorf("a correction must resume the review's session with opus: %v", b)
		}
	}
}

func TestReviewPromptBaseRef(t *testing.T) {
	p := reviewPrompt(reviewRunFor("").c)
	if !strings.Contains(p, "refs/remotes/in/r7/base") || !strings.Contains(p, "abc") {
		t.Errorf("the prompt lacks the base ref or the commit:\n%s", p)
	}
}
