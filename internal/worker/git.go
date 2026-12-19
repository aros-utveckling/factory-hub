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

// updateClone brings the project's own clone up to date with the branch
// the run reads, mostly the base branch, and returns its folder (WK-23).
// Submodules are never fetched.
// The checkout is safe for work from a box (WK-49): no filter, hook or
// submodule runs, and symbolic links are written as plain files holding
// the link's target, so they can't be followed.
func (w *Worker) updateClone(ctx context.Context, c *Claim) (string, error) {
	return w.updateCloneAt(ctx, c, filepath.Join(w.cfg.Dir, "repos", strconv.FormatInt(c.Project.ID, 10)))
}

// updateCloneAt is updateClone for the clone in dir. The test loop has a
// clone of its own, so it never waits for, or changes, the work loop's
// (WK-25).
func (w *Worker) updateCloneAt(ctx context.Context, c *Claim, dir string) (string, error) {
	p := c.Project
	if err := checkRepoURL(p.RepoURL); err != nil {
		return "", err
	}
	base := c.readBranch()
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		os.RemoveAll(dir)
		if err := w.git(ctx, "", "clone", "--no-checkout", "--no-recurse-submodules", "--", p.RepoURL, dir); err != nil {
			os.RemoveAll(dir)
			return "", err
		}
	} else if err := w.git(ctx, dir, "remote", "set-url", "origin", p.RepoURL); err != nil {
		return "", err
	}
	if err := w.git(ctx, dir, "fetch", "--prune", "--no-recurse-submodules", "origin", "+refs/heads/"+base+":refs/remotes/origin/"+base); err != nil {
		return "", err
	}
	// Without the index every file is written again, so a link an older
	// worker checked out becomes a plain file too.
	if err := os.Remove(filepath.Join(dir, ".git", "index")); err != nil && !os.IsNotExist(err) {
		return "", err
	}
	for _, s := range [][]string{{"checkout", "--force", "--detach", "refs/remotes/origin/" + base}, {"clean", "-ffdx"}} {
		if err := w.gitSealed(ctx, dir, s...); err != nil {
			return "", err
		}
	}
	return dir, nil
}

// noHooks keeps git from running anything from the repo or its config on
// any command: hooks, the file system monitor, submodules.
var noHooks = []string{"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "submodule.recurse=false"}

// sealed is what a checkout on the host also needs (WK-49): no symbolic
// links and no attributes file of the user's own. With sealedEnv the
// user's global and the system git config are left out, so no filter they
// define, such as git-lfs, runs.
var sealed = []string{"-c", "core.symlinks=false", "-c", "core.attributesFile=/dev/null", "-c", "core.sparseCheckout=false"}

var sealedEnv = []string{"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_ATTR_NOSYSTEM=1"}

// git runs git with the user's own config, which a fetch needs for its
// credentials, but with hooks off.
func (w *Worker) git(ctx context.Context, dir string, args ...string) error {
	return w.runGit(ctx, dir, nil, append(noHooks, args...)...)
}

// gitSealed runs git for a checkout on the host (WK-49).
func (w *Worker) gitSealed(ctx context.Context, dir string, args ...string) error {
	return w.runGit(ctx, dir, sealedEnv, append(append(append([]string{}, noHooks...), sealed...), args...)...)
}

func (w *Worker) runGit(ctx context.Context, dir string, env []string, full ...string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=", "SSH_ASKPASS=",
		"GIT_SSH_COMMAND=ssh -o BatchMode=yes")
	for _, k := range []string{EnvToken, EnvOAuthToken, EnvBoxToken} {
		cmd.Env = append(cmd.Env, k+"=")
	}
	cmd.Env = append(cmd.Env, env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("git %s failed: %s", gitVerb(full), lastLines(string(out), 3))
	}
	return nil
}

// gitVerb is the git command's name, after its -c options.
func gitVerb(full []string) string {
	for i := 0; i < len(full); i++ {
		if full[i] == "-c" {
			i++
			continue
		}
		return full[i]
	}
	return ""
}

// retryAfter is how long to wait after the n-th failure in a row of git
// or of Claude for a passing reason: 1, 2, 4, 8, then 15 minutes (WK-23,
// WK-27).
func retryAfter(n int) time.Duration {
	d := time.Minute << min(n-1, 4)
	return min(d, 15*time.Minute)
}

func cleanErr(err error) string { return strings.TrimSpace(err.Error()) }
