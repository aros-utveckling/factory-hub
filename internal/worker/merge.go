package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// MergeClaim is a merge claim's content (TQ-34): the epic with its
// branch, the commit the human accepted, which is the one to merge, and
// the epic's build tasks, whose rescue branches go after the merge.
type MergeClaim struct {
	Epic        ClaimEpic `json:"epic"`
	Commit      string    `json:"commit"`
	BuildTasks  []int64   `json:"build_tasks"`
	Instruction string    `json:"instruction"`
}

// Conflict is one conflict a merge solved, and how (WK-47).
type Conflict struct {
	Path       string `json:"path"`
	Resolution string `json:"resolution"`
}

type mergeReport struct {
	Outcome   string     `json:"outcome"`
	Summary   string     `json:"summary"`
	Commit    string     `json:"commit,omitempty"`
	Conflicts []Conflict `json:"conflicts"`
}

// mergeTries is how often a merge starts over because the base branch
// moved while it worked (WK-48: never force).
const mergeTries = 5

// mergeRun is one merge run.
type mergeRun struct {
	w      *Worker
	c      *Claim
	m      *MergeClaim
	repo   string
	base   string
	allow  []string
	tip    string // the base branch's tip the merge builds on
	parent string // the commit on the base branch the epic last had all of
}

func (r *mergeRun) logf(format string, args ...any) {
	r.w.logf("run %d: "+format, append([]any{r.c.RunID}, args...)...)
}

// mayMerge says whether the worker claims merge tasks now: not after it
// gave one back because it needed Claude, until the time it gave.
func (w *Worker) mayMerge() bool { return !w.clk.Now().Before(w.mergeHold) }

// handleMerge merges an accepted epic into the base branch. If the base
// branch has not moved since the epic branch last had all of it, the
// worker makes the merge commit from git objects, without a checkout, a
// box or Claude, also when usage is spent (WK-46, WK-50). It never
// force-pushes (WK-48) and checks protected files again (WK-51).
func (w *Worker) handleMerge(ctx context.Context, c *Claim) {
	repo, err := w.updateClone(ctx, c)
	if err != nil {
		if w.ended(ctx, c.RunID) {
			return
		}
		w.gitFails++
		w.retryWait = w.clk.Now().Add(retryAfter(w.gitFails))
		w.logf("repo update for project %q failed: %s", c.Project.Name, cleanErr(err))
		w.giveBack(c.RunID, "could not update the project's repo: "+cleanErr(err), w.retryWait)
		return
	}
	w.gitFails = 0
	r := &mergeRun{w: w, c: c, m: c.Merge, repo: repo, base: c.readBranch()}
	if pb := w.boxes.boxFor(c.Project.ID, c.Project.RepoURL); pb != nil {
		r.allow = pb.AllowPaths
	}
	p := &pending{RunID: c.RunID, ProjectID: c.Project.ID, ProjectName: c.Project.Name, Kind: c.Kind}
	for try := 1; ; try++ {
		rep, retry, err := r.attempt(ctx)
		if err != nil {
			if w.ended(ctx, c.RunID) {
				return
			}
			r.logf("merge could not be done: %v", err)
			w.giveBack(c.RunID, "the merge could not be done: "+cleanErr(err), w.clk.Now().Add(15*time.Minute))
			return
		}
		if retry && try < mergeTries {
			r.logf("the base branch moved while merging; starting over")
			continue
		}
		if retry {
			rep = &mergeReport{Outcome: "failure", Summary: fmt.Sprintf("The base branch %s kept moving: the merge was started %d times and nothing was merged.", r.base, try)}
		}
		if rep == nil { // given back
			return
		}
		if rep.Outcome == "success" {
			r.deleteRescues(ctx)
			r.logf("merged %s as %s", short(r.m.Commit), short(rep.Commit))
		} else {
			r.logf("merge failed: %s", clip(rep.Summary, 300))
		}
		if rep.Conflicts == nil {
			rep.Conflicts = []Conflict{}
		}
		b, _ := json.Marshal(rep)
		p.Report = b
		w.save(pendingFile, p)
		if w.send(ctx, p) != nil {
			w.remove(pendingFile)
		}
		return
	}
}

// attempt tries the merge once. It returns the report to send, or retry
// when the base branch moved and the merge must start over, or neither
// when the run was given back.
func (r *mergeRun) attempt(ctx context.Context) (*mergeReport, bool, error) {
	w, m := r.w, r.m
	tips, err := r.remoteTips(ctx, r.base, m.Epic.Branch)
	if err != nil {
		return nil, false, err
	}
	r.tip = tips[r.base]
	if r.tip == "" {
		return nil, false, fmt.Errorf("the base branch %s is not on the remote", r.base)
	}
	epicTip := tips[m.Epic.Branch]
	if epicTip == "" {
		return r.failure("The epic branch %s is no longer on the remote. Nothing was merged.", m.Epic.Branch), false, nil
	}
	if epicTip != m.Commit {
		return r.failure("The epic branch %s moved after the epic was accepted: it is now at %s, and the accepted commit is %s. Nothing was merged. Send the epic back to review the new work.",
			m.Epic.Branch, epicTip, m.Commit), false, nil
	}
	if merge := r.mergedAlready(ctx); merge != "" {
		r.logf("the accepted commit is already merged as %s", short(merge))
		return &mergeReport{Outcome: "success", Summary: fmt.Sprintf("Epic E%d was already merged into %s.", m.Epic.Number, r.base), Commit: merge}, false, nil
	}
	if r.parent, err = w.gitOut(ctx, r.repo, "merge-base", r.tip, m.Commit); err != nil {
		return nil, false, err
	}
	// WK-51: what the merge brings into the base branch.
	bad, err := w.protectedChanges(ctx, r.repo, r.allow, r.parent, m.Commit)
	if err != nil {
		return nil, false, err
	}
	if len(bad) > 0 {
		return r.failure("Nothing reached the base branch: the epic changes protected files, which may run outside a box: %s. The human must change them, or allow them in the worker's box settings.",
			quoteAll(bad)), false, nil
	}
	if r.parent != r.tip {
		return r.withClaude(ctx)
	}
	// WK-46: the base has not moved, so the merged tree is the epic's.
	msg := fmt.Sprintf("Merge E%d: %s\n\nAccepted commit %s of branch %s.", m.Epic.Number, m.Epic.Title, m.Commit, m.Epic.Branch)
	merge, err := w.gitEnv(ctx, r.repo, commitEnv, "commit-tree", m.Commit+"^{tree}", "-p", r.tip, "-p", m.Commit, "-m", msg)
	if err != nil {
		return nil, false, err
	}
	moved, err := r.push(ctx, merge)
	if err != nil || moved {
		return nil, moved, err
	}
	return &mergeReport{Outcome: "success", Commit: merge,
		Summary: fmt.Sprintf("Merged epic E%d into %s without a checkout: the base branch had not moved since the epic branch last had all of it.", m.Epic.Number, r.base)}, false, nil
}

// commitEnv names the worker as the merge commit's author.
var commitEnv = []string{"GIT_AUTHOR_NAME=factory-worker", "GIT_AUTHOR_EMAIL=factory-worker@localhost",
	"GIT_COMMITTER_NAME=factory-worker", "GIT_COMMITTER_EMAIL=factory-worker@localhost"}

func (r *mergeRun) failure(format string, args ...any) *mergeReport {
	return &mergeReport{Outcome: "failure", Summary: fmt.Sprintf(format, args...)}
}

// push pushes the merge commit to the base branch without force. moved
// means the remote refused because the base branch moved meanwhile.
func (r *mergeRun) push(ctx context.Context, merge string) (bool, error) {
	err := r.w.safeGit(ctx, r.repo, "push", "--no-verify", "origin", merge+":refs/heads/"+r.base)
	if err == nil {
		return false, nil
	}
	tips, terr := r.remoteTips(ctx, r.base)
	if terr == nil && tips[r.base] != r.tip {
		return true, nil
	}
	return false, err
}

// mergedAlready returns the merge commit on the base branch whose second
// parent is the accepted commit, as when a run pushed and then lost its
// report; the base's tip if the commit got there another way; or "".
func (r *mergeRun) mergedAlready(ctx context.Context) string {
	if _, err := r.w.gitOut(ctx, r.repo, "merge-base", "--is-ancestor", r.m.Commit, r.tip); err != nil {
		return ""
	}
	out, err := r.w.gitOut(ctx, r.repo, "rev-list", "--first-parent", "--merges", "--parents", "--max-count=1000", r.tip)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(out, "\n") {
		if f := strings.Fields(line); len(f) >= 3 && f[2] == r.m.Commit {
			return f[0]
		}
	}
	return r.tip
}

// remoteTips returns the commits of the named branches that exist on the
// remote, fetched into the own clone with every object checked.
func (r *mergeRun) remoteTips(ctx context.Context, branches ...string) (map[string]string, error) {
	b := &buildRun{w: r.w, c: r.c, repo: r.repo}
	return b.remoteTips(ctx, branches...)
}

// deleteRescues removes the rescue branches of the epic's build tasks,
// also of cancelled ones, once the epic is merged.
func (r *mergeRun) deleteRescues(ctx context.Context) {
	want := map[string]bool{}
	for _, id := range r.m.BuildTasks {
		want["refs/heads/"+rescueBranch(id)] = true
	}
	out, err := r.w.gitOut(ctx, r.repo, "ls-remote", "origin", "refs/heads/factory/*")
	if err != nil {
		r.logf("could not list rescue branches: %v", err)
		return
	}
	args := []string{"push", "--no-verify", "origin"}
	for _, line := range strings.Split(out, "\n") {
		if f := strings.Fields(line); len(f) == 2 && want[f[1]] {
			args = append(args, ":"+f[1])
		}
	}
	if len(args) == 3 {
		return
	}
	if err := r.w.safeGit(ctx, r.repo, args...); err != nil {
		r.logf("could not delete rescue branches: %v", err)
		return
	}
	r.logf("deleted %d rescue branches", len(args)-3)
}

// withClaude is for a merge whose base branch moved: Claude must bring the
// two together in a box (WK-47).
func (r *mergeRun) withClaude(ctx context.Context) (*mergeReport, bool, error) {
	w := r.w
	w.mergeHold = w.clk.Now().Add(time.Hour)
	why := "the base branch " + r.base + " moved since the epic branch last had all of it, so Claude must merge it, which this worker does not do yet"
	r.logf("%s; claiming no merge tasks until %s", why, stamp(w.mergeHold))
	w.giveBack(r.c.RunID, why, w.mergeHold)
	return nil, false, nil
}
