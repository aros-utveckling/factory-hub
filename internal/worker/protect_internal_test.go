package worker

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// C49 (WK-43): protect_paths wins over allow_paths; a name that only
// starts the same as a protected path is not refused.
func TestC49_ProtectPathsWinOverAllowPaths(t *testing.T) {
	pb := &ProjectBox{NeverPaths: []string{"deploy", "internal/worker", "vendor", "go.work", "Dockerfile"},
		AllowPaths: []string{"deploy", ".github/workflows"}}
	for _, f := range []string{"deploy/x.sh", "deploy", "internal/worker/new.go", "internal/worker", "vendor/x/y.go", "go.work", "Dockerfile", ".husky/pre-commit"} {
		if !pb.refused(f, false) {
			t.Errorf("%s is not refused", f)
		}
	}
	for _, f := range []string{"deploy-notes.md", "internal/workerx/a.go", "internal/work", "vendorx", "go.work.bak", "Dockerfile.old", ".github/workflows/ci.yml", "src/a.go"} {
		if pb.refused(f, false) {
			t.Errorf("%s is refused", f)
		}
	}
	var none *ProjectBox
	if !none.refused(".github/workflows/ci.yml", false) || none.refused("deploy/x.sh", false) {
		t.Error("without a box only the built-in protected files count")
	}
}

// C49 with real git: a changed, deleted, moved-out or new file under a
// protected path, a protected path that did not exist, and a link or a
// submodule put in place of a protected folder are all refused. Look-alike
// names pass.
func TestC49_ProtectPathsInGit(t *testing.T) {
	pb := &ProjectBox{NeverPaths: []string{"deploy", "internal/worker", "vendor", "go.work", "go.work.sum"}, AllowPaths: []string{"deploy"}}
	sub := t.TempDir()
	git(t, sub, "init", "-q")
	write(t, sub, "s.txt", "s")
	git(t, sub, "add", "-A")
	git(t, sub, "commit", "-qm", "s")
	subHead := strings.TrimSpace(git(t, sub, "rev-parse", "HEAD"))

	cases := []struct {
		name   string
		change func(dir string)
		want   []string
	}{
		{"change", func(d string) { write(t, d, "deploy/run.sh", "changed") }, []string{"deploy/run.sh"}},
		{"delete", func(d string) { os.Remove(filepath.Join(d, "internal/worker/w.go")) }, []string{"internal/worker/w.go"}},
		{"move out", func(d string) { git(t, d, "mv", "internal/worker/w.go", "w.go") }, []string{"internal/worker/w.go"}},
		{"new file", func(d string) { write(t, d, "internal/worker/new.go", "package worker") }, []string{"internal/worker/new.go"}},
		{"not there yet", func(d string) { write(t, d, "vendor/x/x.go", "package x"); write(t, d, "go.work", "go 1.25") }, []string{"go.work", "vendor/x/x.go"}},
		{"link for folder", func(d string) {
			os.RemoveAll(filepath.Join(d, "internal/worker"))
			os.Symlink("/tmp", filepath.Join(d, "internal/worker"))
		}, []string{"internal/worker", "internal/worker/w.go"}},
		{"submodule for folder", func(d string) {
			git(t, d, "rm", "-rq", "deploy")
			git(t, d, "update-index", "--add", "--cacheinfo", "160000,"+subHead+",deploy")
			os.Mkdir(filepath.Join(d, "deploy"), 0o755) // an unfilled submodule, so add -A keeps it
		}, []string{"deploy", "deploy/run.sh"}},
		{"look-alikes", func(d string) {
			write(t, d, "deploy-notes.md", "n")
			write(t, d, "internal/workerx/a.go", "package workerx")
			write(t, d, "go.work.bak", "x")
		}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			git(t, dir, "init", "-q")
			write(t, dir, "deploy/run.sh", "run")
			write(t, dir, "internal/worker/w.go", "package worker")
			write(t, dir, "main.go", "package main")
			git(t, dir, "add", "-A")
			git(t, dir, "commit", "-qm", "start")
			from := strings.TrimSpace(git(t, dir, "rev-parse", "HEAD"))
			c.change(dir)
			git(t, dir, "add", "-A")
			git(t, dir, "commit", "-qm", "change")
			got, err := (&Worker{}).protectedChanges(context.Background(), dir, pb, from, "HEAD", false)
			if err != nil {
				t.Fatal(err)
			}
			slices.Sort(got)
			if !slices.Equal(got, c.want) {
				t.Errorf("refused %q, want %q", got, c.want)
			}
		})
	}
}

// protect_paths entries are cleaned, and ones that leave the repo or
// name all of it are refused.
func TestProtectPathsSettings(t *testing.T) {
	ok := ProjectBox{ProjectID: 1, Repo: "r", Image: "x@sha256:" + strings.Repeat("0", 64), ProtectPaths: []string{"deploy/", "./CLAUDE.md", " reqs "}}
	s := &BoxSettings{Projects: []ProjectBox{ok}}
	if err := s.check(); err != nil {
		t.Fatal(err)
	}
	if got := s.Projects[0].NeverPaths; !slices.Equal(got, []string{"deploy", "CLAUDE.md", "reqs"}) {
		t.Errorf("cleaned to %q", got)
	}
	for _, bad := range []string{"", " ", ".", "/etc", "..", "../x"} {
		p := ok
		p.ProtectPaths = []string{bad}
		if err := (&BoxSettings{Projects: []ProjectBox{p}}).check(); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

// The role prompt of build, fix and merge runs names the protected paths.
func TestProtectPathsInRole(t *testing.T) {
	r := &buildRun{w: &Worker{boxes: &BoxSettings{}}, c: &Claim{}, pb: &ProjectBox{NeverPaths: []string{"reqs", "internal/worker"}}}
	var b strings.Builder
	r.boxRules(&b)
	if !strings.Contains(b.String(), "at or under these paths: reqs, internal/worker") {
		t.Errorf("the role does not name them:\n%s", b.String())
	}
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "core.hooksPath=/dev/null"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func write(t *testing.T, dir, name, text string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}
