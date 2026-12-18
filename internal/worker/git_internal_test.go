package worker

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func gitT(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// TQ-64 (worker part): after a send back, a split or check run reads the
// epic branch the claim names, not the base branch, and its prompt says
// the earlier work is built and on that branch.
func TestTQ64_SentBackSplitReadsTheEpicBranch(t *testing.T) {
	repo := t.TempDir()
	gitT(t, repo, "init", "-q", "-b", "main")
	os.WriteFile(filepath.Join(repo, "README.md"), []byte("base\n"), 0o644)
	gitT(t, repo, "add", "-A")
	gitT(t, repo, "commit", "-q", "-m", "base")
	gitT(t, repo, "checkout", "-q", "-b", "epic/1-saving")
	os.WriteFile(filepath.Join(repo, "save.js"), []byte("built\n"), 0o644)
	gitT(t, repo, "add", "-A")
	gitT(t, repo, "commit", "-q", "-m", "built")
	gitT(t, repo, "checkout", "-q", "main")

	w := &Worker{cfg: Config{Dir: t.TempDir()}}
	c := &Claim{Kind: "split", Split: &BreakdownClaim{Cycle: 2, StartFrom: "epic/1-saving", Round: 1, RoundsAllowed: 5,
		Feedback: []string{"Make it faster."}}}
	c.Project.ID, c.Project.RepoURL, c.Project.BaseBranch = 1, repo, "main"
	dir, err := w.updateClone(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "save.js")); err != nil || string(b) != "built\n" {
		t.Fatalf("the checkout is not the epic branch: %q %v", b, err)
	}
	c.Split.Breakdowns = []ClaimBreakdown{{Version: 1, Cycle: 1, Approach: "One save file."}}
	p := breakdownPrompt(c, c.Split)
	for _, want := range []string{"sent back 1 time(s)", "epic branch epic/1-saving", "covers only the work the feedback asks for",
		"Breakdown version 1 (latest, from before the send back, built)", "Make it faster."} {
		if !strings.Contains(p, want) {
			t.Errorf("the prompt lacks %q", want)
		}
	}

	// A first-cycle claim, or one from a hub before 0.4.0, reads the base.
	c.Split = &BreakdownClaim{Round: 1}
	if dir, err = w.updateClone(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "save.js")); !os.IsNotExist(err) {
		t.Fatal("a first-cycle split does not read the base branch")
	}
}

// RQ-8 (worker part): the plan prompt gives a requirement's current
// results.
func TestRQ8_PlanPromptGivesCurrentResults(t *testing.T) {
	var b strings.Builder
	r := ClaimRequirement{Number: 1, Progress: "failing", CurrentResults: []string{"T1 fail: Too dark."}}
	r.Versions = append(r.Versions, struct {
		Version  int    `json:"version"`
		State    string `json:"state"`
		Title    string `json:"title"`
		Text     string `json:"text"`
		Priority int    `json:"priority"`
		Tests    []Test `json:"tests"`
	}{Version: 1, State: "approved", Title: "Looks", Text: "It looks good.", Priority: 3})
	writeRequirement(&b, r)
	if !strings.Contains(b.String(), "Current results: T1 fail: Too dark.") || !strings.Contains(b.String(), "Progress: failing") {
		t.Fatalf("prompt:\n%s", b.String())
	}
}

// TQ-26 (worker part): after a send back with no findings to answer, the
// split prompt says the feedback is not a finding, so Claude does not
// answer it as one (seen in a real run).
func TestTQ26_FeedbackIsNotAFinding(t *testing.T) {
	c := &Claim{Kind: "split", Split: &BreakdownClaim{Cycle: 2, Round: 1, RoundsAllowed: 5, StartFrom: "epic/2-x", Feedback: []string{"Show the score."}}}
	p := splitPrompt(c)
	if !strings.Contains(p, "You were given no findings to answer: leave answers empty. The human's feedback is not a finding.") {
		t.Fatalf("prompt:\n%s", p)
	}
	c.Split.ToAnswer = []ClaimFinding{{Number: 3, Severity: "blocking", About: "D1", Text: "too big"}}
	if strings.Contains(splitPrompt(c), "no findings to answer") {
		t.Fatal("the prompt says there are no findings while it lists one")
	}
}
