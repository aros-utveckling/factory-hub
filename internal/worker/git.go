package worker

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// checkRepoURL refuses a repo address that carries a secret. Git keeps
// the address in .git/config, which Claude can read (WK-13).
func checkRepoURL(v string) error {
	if v == "" {
		return fmt.Errorf("the project has no repo address")
	}
	if u, err := url.Parse(v); err == nil && u.User != nil {
		if _, has := u.User.Password(); has {
			return fmt.Errorf("the repo address holds a password, which Claude could read; use an SSH key or a credential helper")
		}
		if u.Scheme == "http" || u.Scheme == "https" {
			return fmt.Errorf("the repo address holds a user name or token, which Claude could read; use a credential helper")
		}
	}
	return nil
}

// updateClone brings the project's own clone up to date with its base
// branch and returns its folder (WK-23). Submodules are never fetched.
func (w *Worker) updateClone(ctx context.Context, c *Claim) (string, error) {
	p := c.Project
	if err := checkRepoURL(p.RepoURL); err != nil {
		return "", err
	}
	base := p.BaseBranch
	if base == "" {
		base = "main"
	}
	dir := filepath.Join(w.cfg.Dir, "repos", strconv.FormatInt(p.ID, 10))
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		os.RemoveAll(dir)
		if err := w.git(ctx, "", "clone", "--no-checkout", "--no-recurse-submodules", "--", p.RepoURL, dir); err != nil {
			os.RemoveAll(dir)
			return "", err
		}
	} else if err := w.git(ctx, dir, "remote", "set-url", "origin", p.RepoURL); err != nil {
		return "", err
	}
	steps := [][]string{
		{"fetch", "--prune", "--no-recurse-submodules", "origin", "+refs/heads/" + base + ":refs/remotes/origin/" + base},
		{"checkout", "--force", "--detach", "refs/remotes/origin/" + base},
		{"clean", "-ffdx"},
	}
	for _, s := range steps {
		if err := w.git(ctx, dir, s...); err != nil {
			return "", err
		}
	}
	return dir, nil
}

func (w *Worker) git(ctx context.Context, dir string, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	full := append([]string{"-c", "submodule.recurse=false"}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=", "SSH_ASKPASS=",
		"GIT_SSH_COMMAND=ssh -o BatchMode=yes")
	for _, k := range []string{EnvToken, EnvOAuthToken, EnvBoxToken} {
		cmd.Env = append(cmd.Env, k+"=")
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("git %s failed: %s", args[0], lastLines(string(out), 3))
	}
	return nil
}

// retryAfter is how long to wait after the n-th failure in a row of git
// or of Claude for a passing reason: 1, 2, 4, 8, then 15 minutes (WK-23,
// WK-27).
func retryAfter(n int) time.Duration {
	d := time.Minute << min(n-1, 4)
	return min(d, 15*time.Minute)
}

func cleanErr(err error) string { return strings.TrimSpace(err.Error()) }
