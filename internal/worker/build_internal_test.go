package worker

import (
	"strings"
	"testing"
)

// WK-43: files that run outside the box by themselves are protected,
// also new dot files nobody listed; plain project files are not.
func TestWK43_ProtectedPaths(t *testing.T) {
	for _, f := range []string{".github/workflows/ci.yml", ".husky/pre-commit", ".githooks/pre-push", ".vscode/tasks.json", ".idea/workspace.xml",
		".envrc", "web/.envrc", ".devcontainer/devcontainer.json", ".claude/settings.json", ".mcp.json", ".gitmodules", ".gitattributes",
		"sub/.gitattributes", ".gitlab-ci.yml", ".npmrc", ".pre-commit-config.yaml", "lefthook.yml", "Jenkinsfile", "x.code-workspace",
		".newtool/config", ".somethingrc"} {
		if !protectedPath(f) {
			t.Errorf("%s is not protected", f)
		}
	}
	for _, f := range []string{"index.html", "src/game.js", "tests/unit/T1.test.js", ".gitignore", ".editorconfig", ".prettierrc.json", "README.md", "package.json"} {
		if protectedPath(f) {
			t.Errorf("%s is protected", f)
		}
	}
}

// The role prompt says everything the human asked of a build run.
func TestBuildRoleSaysEveryRule(t *testing.T) {
	w := &Worker{boxes: &BoxSettings{}, boxChecks: map[int64]*boxCheck{1: {OK: true, Tools: map[string]string{"git": "git version 2.43.0", "claude": "2.1.352 (Claude Code)", "node": "v26.15.1"}, Missing: map[string]bool{}}}}
	w.boxes.check()
	r := &buildRun{w: w, c: &Claim{}, pb: &ProjectBox{ProjectID: 1, AllowHosts: []string{"registry.npmjs.org"}, Tools: []BoxTool{{Name: "node", Check: "node --version"}},
		Notes: `Use "@playwright/test": "1.66.1" exactly.`}}
	r.c.Project.Name = "snake"
	role := r.role()
	for _, want := range []string{"Read the task's comments first", "Do this task only, and follow the epic's approach", "skip_reason", "task_change",
		"T number", "Run only the tests that concern your change", "Commit in small steps", "Never say a test passed unless you ran it",
		"Read the repository's CLAUDE.md yourself", "git: git version 2.43.0", "node: v26.15.1", "claude: 2.1.352",
		"only HTTPS (port 443) to registry.npmjs.org", `"@playwright/test": "1.66.1"`, "install scripts are off",
		"That box starts empty", "must install what the tests need itself, for example npm install && npm test"} {
		if !strings.Contains(role, want) {
			t.Errorf("the role lacks %q", want)
		}
	}
}
