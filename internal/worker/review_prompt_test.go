package worker_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aros-utveckling/factory-hub/internal/store"
)

func TestReviewScreenshotPrompt(t *testing.T) {
	needSocket(t)
	b := newStandInEnv(t, run{Sh: commit("a.txt", "a", "add a"), Output: doneAnswer("test -f a.txt")}, run{Output: fullReview()})
	_, _, rt := b.buildAndReview("epic/e1-t118")
	if rt.State != store.TaskDone {
		t.Fatalf("review task is %s\n%s", rt.State, b.log.String())
	}
	calls := b.boxCalls()
	prompt := calls[1].Stdin
	has := func(t *testing.T, want ...string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(prompt, w) {
				t.Errorf("the review prompt lacks %q", w)
			}
		}
	}

	t.Run("T118: the prompt asks for screenshots from the commit under review in both sizes, or a reason", func(t *testing.T) {
		has(t, "screenshot of each changed view from the commit under review", "caption", "phone size (390 wide)", "computer size (1280 wide)", "no_screenshots", "Never leave out both")
	})
	t.Run("T132: the prompt asks for before pictures from the base branch in the same size, or the new view mark", func(t *testing.T) {
		has(t, "before picture of the same view in the same size from the base branch", "refs/remotes/in/r", "new_view: true", "git worktree")
	})
	t.Run("browser, folder, limits and tools are in the prompt", func(t *testing.T) {
		has(t, "Chromium", "Firefox", "$PLAYWRIGHT_BROWSERS_PATH", "--no-sandbox", "/out", "Read tool", "PNG, JPEG or WebP, 10 MB each, 40 pictures",
			"Tools and versions:", "- git: ", "Network: none")
		if strings.Contains(prompt, "Do not change files that run outside the box") {
			t.Error("a review got the rules on protected files")
		}
	})
	t.Run("only a review may write to /out", func(t *testing.T) {
		writes := func(c call) []string {
			var s struct {
				Sandbox struct {
					Filesystem struct {
						AllowWrite []string `json:"allowWrite"`
					} `json:"filesystem"`
				} `json:"sandbox"`
			}
			if err := json.Unmarshal([]byte(c.arg("--settings")), &s); err != nil {
				t.Fatal(err)
			}
			return s.Sandbox.Filesystem.AllowWrite
		}
		in := func(l []string) bool {
			for _, x := range l {
				if x == "/out" {
					return true
				}
			}
			return false
		}
		if !in(writes(calls[1])) {
			t.Errorf("the review may not write to /out: %v", writes(calls[1]))
		}
		if in(writes(calls[0])) {
			t.Errorf("the build may write to /out: %v", writes(calls[0]))
		}
	})
}
