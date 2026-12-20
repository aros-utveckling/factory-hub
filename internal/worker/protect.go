package worker

// This file decides which files work may change (WK-43, RL-28 to RL-33).
// It is on factory-hub's never list: the factory must not change it.

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// protectedChanges lists the files changed from one commit to another in
// repo that pb does not let work change (WK-43, WK-51, RL-28). pb may be
// nil. allowAsk lets ask files through (RL-29). With --no-renames a moved
// file shows at both names, and a file put in place of a folder, like a
// link or a submodule, shows at the folder's name, so each is checked.
func (w *Worker) protectedChanges(ctx context.Context, repo string, pb *ProjectBox, from, to string, allowAsk bool) ([]string, error) {
	names, err := w.changedNames(ctx, repo, from, to)
	if err != nil {
		return nil, err
	}
	var bad []string
	for _, f := range names {
		if pb.refused(f, allowAsk) {
			bad = append(bad, f)
		}
	}
	return bad, nil
}

// askChanges lists the files changed from one commit to another that are
// under pb's ask list and not refused otherwise (RL-29).
func (w *Worker) askChanges(ctx context.Context, repo string, pb *ProjectBox, from, to string) ([]string, error) {
	if pb == nil || len(pb.AskPaths) == 0 {
		return nil, nil
	}
	names, err := w.changedNames(ctx, repo, from, to)
	if err != nil {
		return nil, err
	}
	var ask []string
	for _, f := range names {
		if underPath(pb.AskPaths, f) && !pb.refused(f, true) {
			ask = append(ask, f)
		}
	}
	return ask, nil
}

// changedNames lists the files changed from one commit to another. Names
// are read with -z: without it git quotes names with special or
// non-ASCII characters, and a quoted name would not match.
func (w *Worker) changedNames(ctx context.Context, repo, from, to string) ([]string, error) {
	out, err := w.gitRaw(ctx, repo, nil, "diff", "-z", "--no-ext-diff", "--name-only", "--no-renames", from, to)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, f := range strings.Split(out, "\x00") {
		if f != "" {
			names = append(names, f)
		}
	}
	return names, nil
}

// neverChanges lists the files changed from one commit to another that
// are on pb's never list (RL-22). pb may be nil.
func (w *Worker) neverChanges(ctx context.Context, repo string, pb *ProjectBox, from, to string) ([]string, error) {
	if pb == nil {
		return nil, nil
	}
	names, err := w.changedNames(ctx, repo, from, to)
	if err != nil {
		return nil, err
	}
	var bad []string
	for _, f := range names {
		if underPath(pb.NeverPaths, f) {
			bad = append(bad, f)
		}
	}
	return bad, nil
}

// quoteAll shows file names safely in a message: a newline in a name
// can't start a new line.
func quoteAll(names []string) string {
	q := make([]string, len(names))
	for i, n := range names {
		q[i] = strconv.Quote(n)
	}
	return strings.Join(q, ", ")
}

// refused says whether work may not change f: a path under the
// project's never list, which allow_paths can't open; one under the ask
// list unless allowAsk; or a protected file (WK-43) not under
// allow_paths. pb may be nil.
func (pb *ProjectBox) refused(f string, allowAsk bool) bool {
	if pb == nil {
		return protectedPath(f)
	}
	return underPath(pb.NeverPaths, f) || !allowAsk && underPath(pb.AskPaths, f) || protectedPath(f) && !underPath(pb.AllowPaths, f)
}

// underPath says whether f is one of paths or inside one of them as a
// folder. A name that only starts the same, like deploy-notes.md for
// deploy, is not.
func underPath(paths []string, f string) bool {
	for _, a := range paths {
		a = strings.TrimSuffix(a, "/")
		if f == a || strings.HasPrefix(f, a+"/") {
			return true
		}
	}
	return false
}

// protectedDirs and protectedFiles run outside the box by themselves:
// CI, git, editors, shells and tools (WK-43). Names match at any depth.
var (
	protectedDirs = []string{".github", ".gitlab", ".circleci", ".buildkite", ".husky", ".githooks", ".vscode", ".idea", ".devcontainer",
		".claude", ".cursor", ".zed", ".fleet", ".lefthook", ".git", ".direnv", ".config"}
	protectedFiles = []string{".gitlab-ci.yml", ".travis.yml", "azure-pipelines.yml", "bitbucket-pipelines.yml", ".drone.yml", "Jenkinsfile",
		".gitpod.yml", ".envrc", ".env.local", ".mcp.json", ".gitmodules", ".gitattributes", ".gitconfig", ".pre-commit-config.yaml",
		"lefthook.yml", "lefthook.yaml", ".lefthook.yml", ".overcommit.yml", ".devcontainer.json", ".npmrc", ".yarnrc", ".yarnrc.yml",
		".pnpmfile.cjs", ".bashrc", ".bash_profile", ".profile", ".zshrc", ".zshenv", ".zprofile", ".inputrc", ".tool-versions", ".mise.toml",
		"mise.toml", ".clang-format", "CLAUDE.local.md"}
	// safeDotFiles are read, never run; any other new dot entry is
	// protected too.
	safeDotFiles = []string{".gitignore", ".editorconfig", ".prettierrc", ".prettierignore", ".eslintrc", ".eslintignore", ".nvmrc",
		".node-version", ".dockerignore", ".gitkeep", ".keep", ".browserslistrc", ".stylelintrc"}
)

// protectedPath says whether a changed file runs outside the box by
// itself (WK-43): a known name at any depth, or any dot file or folder
// that is not known to be only read.
func protectedPath(f string) bool {
	parts := strings.Split(f, "/")
	name := parts[len(parts)-1]
	for _, d := range parts[:len(parts)-1] {
		for _, p := range protectedDirs {
			if d == p {
				return true
			}
		}
		if strings.HasPrefix(d, ".") {
			return true
		}
	}
	for _, p := range protectedFiles {
		if name == p {
			return true
		}
	}
	if strings.HasSuffix(name, ".code-workspace") || strings.HasSuffix(name, ".sublime-project") {
		return true
	}
	if strings.HasPrefix(name, ".") {
		for _, s := range safeDotFiles {
			if name == s || strings.HasPrefix(name, s+".") {
				return false
			}
		}
		return true
	}
	return false
}

// protectRules tells Claude both lists and what each means for its kind
// of run (RL-33).
func protectRules(pb *ProjectBox, kind string) string {
	if pb == nil || len(pb.NeverPaths) == 0 && len(pb.AskPaths) == 0 {
		return ""
	}
	var b strings.Builder
	if len(pb.NeverPaths) > 0 {
		b.WriteString("- Never list: never change, add, delete, move or replace anything at or under these paths: " + strings.Join(pb.NeverPaths, ", ") + ". The worker refuses work that does, and no approval opens them.\n")
	}
	if len(pb.AskPaths) > 0 {
		ask := strings.Join(pb.AskPaths, ", ")
		switch kind {
		case "build":
			b.WriteString("- Ask list: " + ask + ". You may change these only when the task needs it. The human sees every change to them first at review and must approve it separately, so keep such changes small and say why in your summary.\n")
		case "merge":
			b.WriteString("- Ask list: " + ask + ". The human approved the epic's changes to these for the accepted commit only. Merge them as you would any file, keeping what both sides meant. If the base branch changed them too, the worker sends your tested merge back to the human for review instead of to the base branch.\n")
		case "fix":
			b.WriteString("- Ask list: " + ask + ". A fix may not change these either. If the fix needs to change a file on either list, do not change it: report outcome failed and say in needs_planning which files, what must change and why. The human can then start planning from it.\n")
		default: // plan, split, check: read-only
			b.WriteString("- Ask list: " + ask + ". An epic may change these, but the human must approve each change at review, separately from accepting the epic. Say in the epic or task when it changes one, and why.\n")
		}
	}
	return b.String()
}

// maxAskDiff caps one ask file's diff in a report.
const maxAskDiff = 60 << 10

// askFiles lists every ask file the epic branch at commit changes against
// the base branch, with its diff (RL-29).
func (r *buildRun) askFiles(ctx context.Context, commit string) ([]AskFile, error) {
	if r.pb == nil || len(r.pb.AskPaths) == 0 {
		return nil, nil
	}
	base := r.c.Project.BaseBranch
	if base == "" {
		base = "main"
	}
	tips, err := r.remoteTips(ctx, base)
	if err != nil {
		return nil, err
	}
	if tips[base] == "" {
		return nil, fmt.Errorf("the base branch %s is not on the remote", base)
	}
	from, err := r.w.gitOut(ctx, r.repo, "merge-base", tips[base], commit)
	if err != nil {
		return nil, err
	}
	names, err := r.w.askChanges(ctx, r.repo, r.pb, from, commit)
	if err != nil {
		return nil, err
	}
	out := []AskFile{}
	for _, f := range names {
		d, err := r.w.gitRaw(ctx, r.repo, nil, "diff", "--no-ext-diff", "--no-textconv", "--no-renames", from, commit, "--", ":(literal)"+f)
		if err != nil {
			return nil, err
		}
		if len(d) > maxAskDiff {
			d = d[:maxAskDiff] + "\n… diff cut at 60 KB"
		}
		out = append(out, AskFile{Path: f, Diff: d})
	}
	return out, nil
}

// askOK checks a merge's ask files (RL-31): when the merge brings any into
// the base branch, the human must have approved exactly the accepted
// commit, and each must be as in that commit. It returns the files that
// are not.
func (w *Worker) askOK(ctx context.Context, repo string, pb *ProjectBox, from, head, accepted, approved string) ([]string, error) {
	ask, err := w.askChanges(ctx, repo, pb, from, head)
	if err != nil || len(ask) == 0 {
		return nil, err
	}
	if approved != accepted {
		return ask, nil
	}
	var bad []string
	for _, f := range ask {
		d, err := w.gitRaw(ctx, repo, nil, "diff", "--no-ext-diff", "--name-only", accepted, head, "--", ":(literal)"+f)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(d) != "" {
			bad = append(bad, f)
		}
	}
	return bad, nil
}
