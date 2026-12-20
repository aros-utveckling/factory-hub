package worker

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// RL-28: a path on both lists counts as never; the old list counts as
// never; ask files are refused only where ask is not allowed.
func TestR9_NeverAndAskLists(t *testing.T) {
	s := &BoxSettings{Projects: []ProjectBox{{ProjectID: 1, Repo: "r", Image: "x@sha256:" + strings.Repeat("0", 64),
		NeverPaths: []string{"go.mod"}, AskPaths: []string{"internal/worker", "reqs", "go.mod"}, ProtectPaths: []string{".claude/"}}}}
	if err := s.check(); err != nil {
		t.Fatal(err)
	}
	pb := &s.Projects[0]
	if !slices.Equal(pb.NeverPaths, []string{"go.mod", ".claude"}) || pb.ProtectPaths != nil {
		t.Fatalf("never %q, old list %q", pb.NeverPaths, pb.ProtectPaths)
	}
	for _, c := range []struct {
		f             string
		build, fixRun bool // refused?
	}{
		{"go.mod", true, true},
		{"internal/worker/merge.go", false, true},
		{"reqs/req-x.md", false, true},
		{"internal/workerx/a.go", false, false},
		{"main.go", false, false},
	} {
		if got := pb.refused(c.f, true); got != c.build {
			t.Errorf("%s in a build: refused %v, want %v", c.f, got, c.build)
		}
		if got := pb.refused(c.f, false); got != c.fixRun {
			t.Errorf("%s in a fix: refused %v, want %v", c.f, got, c.fixRun)
		}
	}
}

// RL-29, RL-31: ask changes are listed; a merge passes only with the tick
// for exactly the accepted commit and the files as in that commit.
func TestR9_AskChangesAndApproval(t *testing.T) {
	pb := &ProjectBox{NeverPaths: []string{"go.mod"}, AskPaths: []string{"reqs", "go.mod"}}
	dir := t.TempDir()
	git(t, dir, "init", "-q")
	write(t, dir, "reqs/req-a.md", "a")
	write(t, dir, "main.go", "package main")
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-qm", "start")
	base := strings.TrimSpace(git(t, dir, "rev-parse", "HEAD"))
	write(t, dir, "reqs/req-a.md", "a2")
	write(t, dir, "main.go", "package main // 2")
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-qm", "epic")
	accepted := strings.TrimSpace(git(t, dir, "rev-parse", "HEAD"))
	w, ctx := &Worker{}, context.Background()

	ask, err := w.askChanges(ctx, dir, pb, base, accepted)
	if err != nil || !slices.Equal(ask, []string{"reqs/req-a.md"}) {
		t.Fatalf("ask changes %q %v", ask, err)
	}
	if bad, _ := w.askOK(ctx, dir, pb, base, accepted, accepted, ""); !slices.Equal(bad, []string{"reqs/req-a.md"}) {
		t.Errorf("no tick: %q", bad)
	}
	if bad, _ := w.askOK(ctx, dir, pb, base, accepted, accepted, "0123"); len(bad) != 1 {
		t.Errorf("tick for another commit: %q", bad)
	}
	if bad, err := w.askOK(ctx, dir, pb, base, accepted, accepted, accepted); err != nil || len(bad) != 0 {
		t.Errorf("tick for the commit: %q %v", bad, err)
	}
	// A merge with Claude that changes the approved file further.
	write(t, dir, "reqs/req-a.md", "a3")
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-qm", "merge fixup")
	if bad, _ := w.askOK(ctx, dir, pb, base, "HEAD", accepted, accepted); !slices.Equal(bad, []string{"reqs/req-a.md"}) {
		t.Errorf("a changed approved file: %q", bad)
	}
}

// RL-33: every kind of run is told both lists, in its own words.
func TestR10_ListsInPrompts(t *testing.T) {
	pb := &ProjectBox{NeverPaths: []string{"go.mod"}, AskPaths: []string{"reqs"}}
	for kind, want := range map[string]string{
		"build": "must approve it separately",
		"fix":   "say in needs_planning",
		"merge": "sends your tested merge back to the human for review",
		"plan":  "approve each change at review",
		"check": "approve each change at review",
	} {
		got := protectRules(pb, kind)
		if !strings.Contains(got, "go.mod") || !strings.Contains(got, "reqs") || !strings.Contains(got, want) {
			t.Errorf("%s:\n%s", kind, got)
		}
	}
	if protectRules(&ProjectBox{}, "build") != "" {
		t.Error("no lists, no rules")
	}
}

// RL-32: needs_planning goes only with a failed fix.
func TestR10_NeedsPlanningOnlyWithAFailedFix(t *testing.T) {
	a := buildAnswer{Outcome: "failed", Summary: "s", NeedsPlanning: "reqs/req-a.md must say X"}
	if p := a.check(true); len(p) != 0 {
		t.Errorf("a failed fix: %q", p)
	}
	if p := a.check(false); len(p) == 0 {
		t.Error("a build with needs_planning was accepted")
	}
	a.Outcome, a.TestCommand = "done", "go test"
	if p := a.check(true); len(p) == 0 {
		t.Error("a done fix with needs_planning was accepted")
	}
}

// The example recipe in deploy/release loads and passes the checks.
func TestExampleRecipeLoads(t *testing.T) {
	r, err := loadRecipes("../../deploy/release/recipes.example.json")
	if err != nil {
		t.Fatal(err)
	}
	rc := r.recipeFor(2, "git@github.com:aros-utveckling/factory-hub.git")
	if rc == nil || !rc.UpdateWorker || len(rc.Steps) != 5 || !rc.Steps[2].AfterTag || !rc.Steps[3].Deploy {
		t.Fatalf("recipe %+v", rc)
	}
}

// The example's image wait stops at once when the build failed.
func TestExampleRecipeStopsAFailedImageBuild(t *testing.T) {
	r, err := loadRecipes("../../deploy/release/recipes.example.json")
	if err != nil {
		t.Fatal(err)
	}
	s := r.recipeFor(2, "git@github.com:aros-utveckling/factory-hub.git").Steps[2]
	if s.Name != "wait for the image" || len(s.StopOnExit) != 1 || s.StopOnExit[0] != 2 {
		t.Fatalf("step %+v", s)
	}
}
