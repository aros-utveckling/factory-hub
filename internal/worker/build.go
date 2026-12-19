package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// buildTools are exactly the tools a build run has: the normal ones, and
// StructuredOutput for the answer (WK-26).
var buildTools = []string{"Bash", "Edit", "Glob", "Grep", "Read", "StructuredOutput", "Write"}

// BuildClaim is a build claim's content (TQ-34).
type BuildClaim struct {
	Epic         ClaimEpic          `json:"epic"`
	Approach     string             `json:"approach"`
	Requirements []ClaimRequirement `json:"requirements"`
	Title        string             `json:"title"`
	Brief        string             `json:"brief"`
	Criteria     string             `json:"criteria"`
	Tests        string             `json:"tests"`
	Capabilities []string           `json:"capabilities"`
	Comments     []ClaimComment     `json:"comments"`
	Dependencies []struct {
		TaskID      int64    `json:"task_id"`
		Title       string   `json:"title"`
		State       string   `json:"state"`
		Summaries   []string `json:"summaries"`
		SkipReasons []string `json:"skip_reasons"`
	} `json:"dependencies"`
	TestCommand string `json:"test_command"`
	Instruction string `json:"instruction"`
}

// ClaimComment is a human's comment on a build task. Answer is set when an
// earlier run answered it already.
type ClaimComment struct {
	ID     int64  `json:"id"`
	Text   string `json:"text"`
	At     string `json:"at"`
	Answer string `json:"answer,omitempty"`
}

// rescueBranch keeps a task's unfinished work (WK-44).
func rescueBranch(taskID int64) string { return "factory/t" + strconv.FormatInt(taskID, 10) }

// buildRun is one build run: its box, its own clone and its state.
type buildRun struct {
	w       *Worker
	c       *Claim
	pb      *ProjectBox
	repo    string // the own clone
	dir     string // the run's folder: in/, out/, sock/, tsock/
	refs    string // the run's refs in the own clone
	epic    string // the epic branch
	rescue  string // the rescue branch
	start   string // the commit the work builds on
	resumed bool   // continuing from the rescue branch
	// merge is set for a merge run, which works like a build run on the
	// base branch (WK-47): epic is then the base branch.
	merge *mergeRun

	proxy     *boxProxy
	box       *box
	seq       int
	gitMu     sync.Mutex
	saved     string // the last rescue commit taken from the box
	pushed    string // the last rescue commit pushed
	pushedKey string // its tree and parent
	deadline  time.Time
	tests     int
	suites    int
}

func (r *buildRun) logf(format string, args ...any) {
	r.w.logf("run %d: "+format, append([]any{r.c.RunID}, args...)...)
}

// handleBuild runs a build task in a box (WK-30 to WK-45). Without a
// working box the task is given back and Claude never starts.
func (w *Worker) handleBuild(ctx context.Context, c *Claim) {
	pb, why := w.workingBox(c)
	if pb == nil {
		w.giveBack(c.RunID, why+", so it can't build", w.clk.Now().Add(time.Hour))
		return
	}
	branch := ""
	if c.Build != nil {
		branch = c.Build.Epic.Branch
	} else {
		// WK-55: a fix starts from the newest base commit and goes there.
		branch = c.readBranch()
	}
	r := w.newBuildRun(c, pb, branch)
	defer r.cleanup()
	if reason := r.setup(ctx); reason != "" {
		if w.ended(ctx, c.RunID) {
			return
		}
		r.logf("%s", reason)
		w.giveBack(c.RunID, reason, w.clk.Now().Add(15*time.Minute))
		return
	}
	r.work(ctx)
}

// workingBox returns the project's box if it passed the start check, or
// why there is none.
func (w *Worker) workingBox(c *Claim) (*ProjectBox, string) {
	pb := w.boxes.boxFor(c.Project.ID, c.Project.RepoURL)
	if pb == nil {
		return nil, "this worker has no box for this project in its local settings"
	}
	if ck := w.boxChecks[pb.ProjectID]; ck == nil || !ck.OK {
		why := "it was not checked"
		if ck != nil {
			why = ck.Problem
		}
		return nil, "this project's box failed the worker's start check: " + why
	}
	return pb, ""
}

func (w *Worker) newBuildRun(c *Claim, pb *ProjectBox, branch string) *buildRun {
	return &buildRun{w: w, c: c, pb: pb, epic: branch, rescue: rescueBranch(c.TaskID),
		dir: filepath.Join(w.cfg.Dir, "b", strconv.FormatInt(c.RunID, 10)), refs: "refs/fh/r" + strconv.FormatInt(c.RunID, 10),
		deadline: w.clk.Now().Add(w.cfg.RunLimit)}
}

// setup brings the own clone up to date, makes the start bundle, the
// network and the box. It returns why it could not (WK-30).
func (r *buildRun) setup(ctx context.Context) string {
	w, c := r.w, r.c
	repo, err := w.updateClone(ctx, c)
	if err != nil {
		w.gitFails++
		w.retryWait = w.clk.Now().Add(retryAfter(w.gitFails))
		return "could not update the project's repo: " + cleanErr(err)
	}
	w.gitFails = 0
	r.repo = repo
	base := c.Project.BaseBranch
	if base == "" {
		base = "main"
	}
	// WK-38: the newest commit of the epic branch, or of the base branch.
	tips, err := r.remoteTips(ctx, r.epic, r.rescue)
	if err != nil {
		return "could not read the project's branches: " + cleanErr(err)
	}
	if r.start = tips[r.epic]; r.start == "" {
		if r.start, err = w.gitOut(ctx, repo, "rev-parse", "--verify", "refs/remotes/origin/"+base+"^{commit}"); err != nil {
			return "could not find the base branch: " + cleanErr(err)
		}
	}
	rescue := tips[r.rescue]
	if rescue != "" {
		if _, err := w.gitOut(ctx, repo, "rev-parse", "--verify", rescue+"^1"); err != nil {
			r.logf("rescue branch %s has no parent commit; starting fresh", r.rescue)
			rescue = ""
		}
	}
	r.resumed = rescue != ""
	for _, d := range []struct {
		name string
		mode os.FileMode
	}{{"", 0o700}, {"in", 0o755}, {"out", 0o777}, {"sock", 0o755}, {"tsock", 0o755}} {
		p := filepath.Join(r.dir, d.name)
		if err := os.MkdirAll(p, d.mode); err != nil {
			return "could not make the run's folder: " + err.Error()
		}
		os.Chmod(p, d.mode)
	}
	refs := []string{r.refs + "/start"}
	if err := w.safeGit(ctx, repo, "update-ref", r.refs+"/start", r.start); err != nil {
		return "git: " + cleanErr(err)
	}
	if rescue != "" {
		if err := w.safeGit(ctx, repo, "update-ref", r.refs+"/rescue", rescue); err != nil {
			return "git: " + cleanErr(err)
		}
		refs = append(refs, r.refs+"/rescue")
	}
	if r.merge != nil {
		// The accepted commit goes in too, for Claude to merge.
		if err := w.safeGit(ctx, repo, "update-ref", r.refs+"/epic", r.merge.m.Commit); err != nil {
			return "git: " + cleanErr(err)
		}
		refs = append(refs, r.refs+"/epic")
	}
	if err := r.bundle(ctx, "start.bundle", refs...); err != nil {
		return "git: " + cleanErr(err)
	}
	// WK-32: the box's only way out.
	r.proxy, err = startProxy(filepath.Join(r.dir, "sock", "p.sock"), append(append([]string{}, claudeHosts...), r.pb.AllowHosts...), w.cfg.HubURL, r.logf)
	if err != nil {
		return "the box's network limit could not be set up: " + err.Error()
	}
	name := r.boxName("c")
	st := boxStart{Token: w.cfg.BoxToken, Bundle: boxIn + "/start.bundle", Start: r.start, SaveEvery: w.boxes.Limits.SaveEvery, Claude: r.pb.Claude}
	if st.SaveEvery == "" {
		st.SaveEvery = w.boxes.Limits.saveEvery.String()
	}
	if rescue != "" {
		st.Rescue = rescue
	}
	limit := w.cfg.RunLimit + 2*w.boxes.Limits.testLimit + 15*time.Minute
	r.box, err = w.startBox(name, w.boxArgs(name, boxClaude, r.pb, r.dir, "sock", limit), st)
	if err != nil {
		return "the box could not be started: " + err.Error()
	}
	wctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	if _, err := r.box.wait(wctx, "ready"); err != nil {
		r.box.kill()
		r.box = nil
		return "the box could not be started: " + err.Error()
	}
	if r.resumed {
		r.logf("continuing from rescue branch %s (%s)", r.rescue, short(rescue))
	}
	r.logf("box %s ready on %s (%s)", name, short(r.start), r.pb.Image)
	return ""
}

func (r *buildRun) boxName(kind string) string {
	return fmt.Sprintf("fw-%s-r%d-%s", r.w.boxLabel()[len("factory-worker="):], r.c.RunID, kind)
}

// remoteTips returns the commits of the named branches that exist on the
// remote, fetched into the own clone with every object checked.
func (r *buildRun) remoteTips(ctx context.Context, branches ...string) (map[string]string, error) {
	var refs []string
	for _, b := range branches {
		refs = append(refs, "refs/heads/"+b)
	}
	out, err := r.w.gitOut(ctx, r.repo, append([]string{"ls-remote", "origin"}, refs...)...)
	if err != nil {
		return nil, err
	}
	tips := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		sha, ref, ok := strings.Cut(strings.TrimSpace(line), "\t")
		if !ok {
			continue
		}
		b := strings.TrimPrefix(ref, "refs/heads/")
		if err := r.w.safeGit(ctx, r.repo, "fetch", "--no-tags", "--no-recurse-submodules", "--no-write-fetch-head", "origin", "+"+ref+":refs/remotes/origin/"+b); err != nil {
			return nil, err
		}
		tips[b] = sha
	}
	return tips, nil
}

// bundle writes in/<file> with the given refs of the own clone.
func (r *buildRun) bundle(ctx context.Context, file string, refs ...string) error {
	path := filepath.Join(r.dir, "in", file)
	os.Remove(path)
	if err := r.w.safeGit(ctx, r.repo, append([]string{"bundle", "create", "-q", path}, refs...)...); err != nil {
		return err
	}
	return os.Chmod(path, 0o644)
}

func (r *buildRun) cleanup() {
	if r.box != nil {
		r.box.close()
	}
	r.proxy.Close()
	if r.repo != "" {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if out, err := r.w.gitOut(ctx, r.repo, "for-each-ref", "--format=%(refname)", r.refs+"/"); err == nil {
			for _, ref := range strings.Fields(out) {
				r.w.safeGit(ctx, r.repo, "update-ref", "-d", ref)
			}
		}
	}
	// WK-34: the workspace goes with the box (--rm); this is the rest.
	os.RemoveAll(r.dir)
}

// op sends an op to box-init and waits for its answer. Claude's lines
// and periodic saves on the way are handled too.
func (r *buildRun) op(ctx context.Context, op boxOp, onLine func(map[string]json.RawMessage)) (boxEvent, error) {
	r.seq++
	op.Seq = r.seq
	if err := r.box.send(op); err != nil {
		return boxEvent{}, r.box.ended()
	}
	for {
		e, err := r.box.next(ctx, onLine)
		if err != nil {
			return e, err
		}
		if e.Event == "saved" && e.Seq == 0 {
			r.pushRescue(ctx, false)
			continue
		}
		if e.Seq == op.Seq {
			return e, nil
		}
	}
}

// save asks box-init to save all work now and takes it.
func (r *buildRun) save(ctx context.Context) error {
	e, err := r.op(ctx, boxOp{Op: "save"}, nil)
	if err == nil && e.Error != "" {
		err = errors.New(e.Error)
	}
	if err != nil {
		return err
	}
	return r.pushRescue(ctx, true)
}

// pushRescue takes the box's last save and force-pushes it to the rescue
// branch, the only branch a force-push may go to (WK-42, WK-44). take
// false is for periodic saves, at least every 5 minutes.
func (r *buildRun) pushRescue(ctx context.Context, take bool) error {
	r.gitMu.Lock()
	defer r.gitMu.Unlock()
	sha, err := r.w.takeBundle(ctx, r.repo, r.dir, r.refs+"/saved")
	if err != nil {
		r.logf("could not take the box's work: %v", err)
		return err
	}
	// The rescue commit's parent is the last commit; both must build on
	// the start.
	if _, err := r.w.gitOut(ctx, r.repo, "merge-base", "--is-ancestor", r.start, sha); err != nil {
		if _, err2 := r.w.gitOut(ctx, r.repo, "merge-base", "--is-ancestor", r.start, sha+"^1"); err2 != nil {
			return fmt.Errorf("the work does not build on %s; do not reset or rewrite the branch", short(r.start))
		}
	}
	r.saved = sha
	push, err := r.withoutProtected(ctx, sha)
	if err != nil {
		r.logf("could not check the rescue commit: %v", err)
		return err
	}
	// A save makes a new commit each time; push only when the files or
	// the last commit changed.
	key, err := r.w.gitOut(ctx, r.repo, "rev-parse", push+"^{tree}", push+"^1")
	if err != nil {
		return err
	}
	if key == r.pushedKey {
		return nil
	}
	// Nothing new since the start: there is nothing to keep.
	if startKey, err := r.w.gitOut(ctx, r.repo, "rev-parse", r.start+"^{tree}", r.start); err == nil && key == startKey && r.pushed == "" && !r.resumed {
		return nil
	}
	if err := r.w.safeGit(ctx, r.repo, "push", "--no-verify", "--force", "origin", push+":refs/heads/"+r.rescue); err != nil {
		r.logf("could not push the rescue branch: %v", err)
		return err
	}
	r.pushed, r.pushedKey = push, key
	r.logf("saved all work to %s (%s)", r.rescue, short(push))
	return nil
}

// withoutProtected returns the rescue commit to push: sha itself, or,
// when its files include protected changes the project does not allow,
// a commit with those files as they were at the start. A branch's newest
// files can run by themselves, like a CI workflow on push (WK-43).
func (r *buildRun) withoutProtected(ctx context.Context, sha string) (string, error) {
	w := r.w
	bad, err := r.protectedChanges(ctx, r.start, sha)
	if err != nil {
		return "", err
	}
	if len(bad) == 0 {
		return sha, nil
	}
	idx := []string{"GIT_INDEX_FILE=" + filepath.Join(r.dir, "rescue.idx")}
	os.Remove(filepath.Join(r.dir, "rescue.idx"))
	if _, err := w.gitEnv(ctx, r.repo, idx, "read-tree", sha); err != nil {
		return "", err
	}
	for _, f := range bad {
		entry, _ := w.gitRaw(ctx, r.repo, []string{"GIT_LITERAL_PATHSPECS=1"}, "ls-tree", "-z", r.start, "--", f)
		if meta, _, ok := strings.Cut(entry, "\t"); ok {
			if m := strings.Fields(meta); len(m) == 3 {
				if _, err := w.gitEnv(ctx, r.repo, idx, "update-index", "--cacheinfo", m[0]+","+m[2]+","+f); err != nil {
					return "", err
				}
				continue
			}
		}
		if _, err := w.gitEnv(ctx, r.repo, idx, "update-index", "--force-remove", "--", f); err != nil {
			return "", err
		}
	}
	tree, err := w.gitEnv(ctx, r.repo, idx, "write-tree")
	if err != nil {
		return "", err
	}
	parent, err := w.gitOut(ctx, r.repo, "rev-parse", sha+"^1")
	if err != nil {
		return "", err
	}
	clean, err := w.gitEnv(ctx, r.repo, []string{"GIT_AUTHOR_NAME=factory-worker", "GIT_AUTHOR_EMAIL=factory-worker@localhost",
		"GIT_COMMITTER_NAME=factory-worker", "GIT_COMMITTER_EMAIL=factory-worker@localhost"},
		"commit-tree", tree, "-p", parent, "-m", "factory-worker: all work so far, without protected files: "+quoteAll(bad))
	if err != nil {
		return "", err
	}
	r.logf("the rescue commit leaves out protected files: %s", quoteAll(bad))
	return clean, nil
}

// claude runs Claude in the box once. It stops Claude at the run's time
// limit, when ctx ends, on extra usage or an unsafe setup (WK-11, WK-22,
// WK-26). Saves box-init makes on its own are pushed on the way.
func (r *buildRun) claude(ctx context.Context, args []string, prompt string) claudeResult {
	res := claudeResult{WantTools: buildTools}
	r.seq++
	seq := r.seq
	if err := r.box.send(boxOp{Op: "claude", Seq: seq, Args: args, Prompt: prompt}); err != nil {
		res.IsError, res.Subtype, res.Text = true, "box_ended", r.box.ended().Error()
		return res
	}
	var stopAt time.Time
	stop := func(why string) {
		if res.Stopped == "" {
			res.Stopped = why
		}
		if stopAt.IsZero() {
			stopAt = time.Now()
			r.box.send(boxOp{Op: "stop"})
		}
	}
	tick := time.NewTicker(r.w.cfg.Tick)
	defer tick.Stop()
	for {
		select {
		case e, ok := <-r.box.lines:
			if !ok {
				res.IsError, res.Subtype, res.Text = true, "box_ended", r.box.ended().Error()
				return res
			}
			var typ string
			json.Unmarshal(e["type"], &typ)
			if typ != boxEventType {
				r.w.readEvent(e, &res)
				if res.Usage != nil && res.Usage.UsingOverage {
					stop("extra usage")
				}
				if res.Unsafe != "" {
					stop("unsafe")
				}
				continue
			}
			var be boxEvent
			json.Unmarshal(mustJSON(e), &be)
			switch {
			case be.Event == "saved" && be.Seq == 0:
				r.pushRescue(context.WithoutCancel(ctx), false)
			case be.Event == "claude_done" && be.Seq == seq:
				res.ExitCode = be.Exit
				res.Stderr = lastLines(be.Output, 5)
				if be.Error != "" {
					res.IsError, res.Subtype, res.Text = true, "error_start", be.Error
				}
				return res
			}
		case <-tick.C:
			switch {
			case ctx.Err() != nil:
				why := "stopped"
				if errors.Is(context.Cause(ctx), errLeaseLost) {
					why = "lease lost"
				}
				stop(why)
			case !r.w.clk.Now().Before(r.deadline):
				stop("time limit")
			}
			if !stopAt.IsZero() && time.Since(stopAt) > 30*time.Second {
				r.box.kill()
				res.IsError, res.Subtype, res.Text = true, "box_ended", "Claude did not stop; the box was removed"
				return res
			}
		}
	}
}

// buildArgs is Claude's command line in the box: the normal tools
// without prompts; repo hooks, settings and tool servers stay off.
func (r *buildRun) buildArgs(session string, resume bool) []string {
	tools := "Bash,Read,Edit,Write,Glob,Grep"
	schema, role := buildSchema, ""
	if r.merge != nil {
		schema, role = mergeSchema, r.mergeRole()
	} else if r.c.Fix != nil {
		schema, role = fixSchema, r.fixRole()
	} else {
		role = r.role()
	}
	a := []string{"-p", "--output-format", "stream-json", "--verbose",
		"--restricted", "--safe-mode", "--disable-slash-commands", "--settings", r.sandboxSettings(),
		"--tools", tools, "--allowedTools", tools, "--strict-mcp-config", "--permission-prompts", "none",
		"--json-schema", schema, "--append-system-prompt", role}
	if resume {
		a = append(a, "--resume", session)
	} else {
		a = append(a, "--session-id", session)
	}
	if r.w.cfg.Model != "" {
		a = append(a, "--model", r.w.cfg.Model)
	}
	return a
}

// sandboxCaches are the folders outside the workspace that commands in
// Claude's sandbox may write to: tool caches, Firefox's folder, and the
// box's own /tmp, which browsers need. Box-init makes them before Claude starts.
var sandboxCaches = []string{boxHome + "/.npm", boxHome + "/.cache", boxHome + "/.config/mozilla", "/tmp"}

// sandboxSettings turns plugins off and runs every command Claude starts
// in Claude Code's own sandbox, with no way around it (WK-30). Commands
// don't get the login (WK-31), and reach only the project's hosts: the
// sandbox's proxy checks each host, then goes on through the box's proxy,
// which Claude's HTTPS_PROXY names (WK-32). A fresh /proc for the sandbox
// needs unmask=/proc/* on Claude's box.
func (r *buildRun) sandboxSettings() string {
	set := map[string]any{}
	json.Unmarshal([]byte(pluginSettings()), &set)
	hosts := append([]string{}, r.pb.AllowHosts...)
	set["sandbox"] = map[string]any{
		"enabled": true, "failIfUnavailable": true, "allowUnsandboxedCommands": false, "autoAllowBashIfSandboxed": true,
		"filesystem":  map[string]any{"allowWrite": sandboxCaches},
		"network":     map[string]any{"allowedDomains": hosts, "strictAllowlist": true},
		"credentials": map[string]any{"envVars": []map[string]string{{"name": EnvOAuthToken, "mode": "deny"}}},
	}
	return string(mustJSON(set))
}

// work runs Claude until its answer is accepted, or the run ends.
func (r *buildRun) work(ctx context.Context) {
	w := r.w
	p := &pending{RunID: r.c.RunID, ProjectID: r.c.Project.ID, ProjectName: r.c.Project.Name, Kind: r.c.Kind, Session: newUUID()}
	var prompt string
	if r.c.Fix != nil {
		prompt = fixPrompt(r.c, r.resumed)
	} else {
		prompt = buildPrompt(r.c, r.resumed)
	}
	resume := false
	comments := 0
	for {
		r.logf("starting Claude in the box")
		res := r.claude(ctx, r.buildArgs(p.Session, resume), prompt)
		resume = true
		if err := r.save(context.WithoutCancel(ctx)); err != nil {
			r.logf("could not save the work after Claude: %v", err)
		}
		if w.stopped(ctx, p, res, nil) {
			return
		}
		problems, fail := r.answer(ctx, p, res)
		switch {
		case fail != "":
			r.fail(ctx, p, fail)
			return
		case problems == nil:
			r.deleteRescue(ctx)
			return
		case p.refusedComments != nil && comments < 5:
			// WK-45: comments are not a correction.
			comments++
			prompt = commentsPrompt(p.refusedComments)
			p.refusedComments = nil
			continue
		}
		if p.Corrections >= maxCorrections {
			r.fail(ctx, p, fmt.Sprintf("The work was still not accepted after %d corrections: %s", maxCorrections, strings.Join(problems, "; ")))
			return
		}
		p.Corrections++
		r.logf("asking Claude for correction %d of %d: %s", p.Corrections, maxCorrections, strings.Join(problems, "; "))
		prompt = buildCorrectionPrompt(problems)
	}
}

// answer checks Claude's answer, does the work checks, pushes and
// reports. It returns problems for Claude to fix (nil when the hub
// accepted), or a failure summary.
func (r *buildRun) answer(ctx context.Context, p *pending, res claudeResult) ([]string, string) {
	switch {
	case res.Stopped == "time limit":
		return nil, fmt.Sprintf("Claude ran past the run time limit of %s and was stopped.", r.w.cfg.RunLimit)
	case res.IsError || res.Subtype != "success":
		return nil, fmt.Sprintf("Claude ended with an error (%s): %s", res.Subtype, clip(res.Text+" "+res.Stderr, 300))
	case len(res.Output) == 0 || string(res.Output) == "null":
		return nil, "Claude ended without an answer."
	}
	var a buildAnswer
	if err := json.Unmarshal(res.Output, &a); err != nil {
		return []string{"the answer does not fit the form: " + err.Error()}, ""
	}
	if problems := a.check(r.c.Fix != nil); len(problems) > 0 {
		return problems, ""
	}
	rep := a.report()
	if r.c.Fix != nil {
		rep.NewTasks, rep.TrySteps, rep.ChangedTests = nil, "", a.ChangedTests
		if rep.ChangedTests == nil {
			rep.ChangedTests = []ChangedTest{}
		}
	}
	switch a.Outcome {
	case "failed":
		return nil, a.Summary
	case "done":
		commit, tested, problems, err := r.checkWork(ctx, &a, 0)
		if err != nil {
			return nil, "The worker could not check the work: " + err.Error()
		}
		if len(problems) > 0 {
			return problems, ""
		}
		rep.Commit = commit
		rep.Summary += "\n\n" + tested
	}
	b, _ := json.Marshal(rep)
	p.Report = b
	r.w.save(pendingFile, p)
	return r.w.send(ctx, p), ""
}

// fail keeps the work on the rescue branch and reports a failure.
func (r *buildRun) fail(ctx context.Context, p *pending, summary string) {
	if r.pushed != "" {
		summary += fmt.Sprintf("\n\nAll work so far, also uncommitted, is on branch %s.", r.rescue)
	}
	r.logf("failed: %s", clip(summary, 300))
	p.Report = failureReport(summary)
	r.w.save(pendingFile, p)
	if r.w.send(ctx, p) != nil {
		r.w.remove(pendingFile)
	}
}

// deleteRescue removes the rescue branch once the task is done or
// skipped (WK-44).
func (r *buildRun) deleteRescue(ctx context.Context) {
	tips, err := r.remoteTips(ctx, r.rescue)
	if err != nil || tips[r.rescue] == "" {
		return
	}
	if err := r.w.safeGit(ctx, r.repo, "push", "--no-verify", "origin", "--delete", "refs/heads/"+r.rescue); err != nil {
		r.logf("could not delete %s: %v", r.rescue, err)
		return
	}
	r.logf("deleted %s", r.rescue)
}

// checkWork checks done work: all committed (WK-39), no protected file
// changed (WK-43), the test command passes on the committed work in a
// fresh box (WK-40), on top of the newest epic branch (WK-41). Then it
// pushes to the epic branch without force (WK-42). It returns the pushed
// commit and a line on the test.
func (r *buildRun) checkWork(ctx context.Context, a *buildAnswer, round int) (string, string, []string, error) {
	w := r.w
	if r.saved == "" {
		return "", "", nil, errors.New("no saved work")
	}
	head, err := w.gitOut(ctx, r.repo, "rev-parse", "--verify", r.saved+"^1")
	if err != nil {
		return "", "", nil, err
	}
	diff, err := w.gitOut(ctx, r.repo, "diff", "--no-ext-diff", "--no-textconv", "--name-status", "--no-renames", head, r.saved)
	if err != nil {
		return "", "", nil, err
	}
	if diff != "" {
		return "", "", []string{"These changes are not committed:\n" + clip(diff, 3000) + "\nCommit them, delete them, or add build output to .gitignore. All work must be committed before you report done."}, nil
	}
	if head == r.start {
		return "", "", []string{"You reported done but made no commit. Commit your work, or report skipped with a reason."}, nil
	}
	bad, err := r.protectedChanges(ctx, r.start, head)
	if err != nil {
		return "", "", nil, err
	}
	if len(bad) > 0 {
		r.logf("work changes protected files, not pushed: %s", quoteAll(bad))
		return "", "", []string{"Your work changes protected files, which this project does not allow: " + quoteAll(bad) +
			". Nothing was pushed. Undo these changes with a new commit, and report again."}, nil
	}
	tested := "No test command: " + a.NoTestReason
	if r.c.Fix != nil {
		line, problems, err := r.checkFixTests(ctx, head, a)
		if err != nil || len(problems) > 0 {
			return "", "", problems, err
		}
		tested = line
	} else if a.TestCommand != "" {
		ok, out, err := r.runTest(ctx, head, a.TestCommand)
		if err != nil {
			return "", "", nil, err
		}
		if !ok {
			return "", "", []string{"The worker ran your test command `" + a.TestCommand + "` on your committed work in a fresh box, and it failed:\n" + clip(out, 4000) +
				"\nFix the work or the command, commit, and report again."}, nil
		}
		tested = "The worker ran `" + a.TestCommand + "` on the committed work in a fresh box: it passed."
	}
	// WK-41: put the work on top of a moved epic branch, then test again.
	tips, err := r.remoteTips(ctx, r.epic)
	if err != nil {
		return "", "", nil, err
	}
	if tip := tips[r.epic]; tip != "" && tip != r.start {
		if _, err := w.gitOut(ctx, r.repo, "merge-base", "--is-ancestor", tip, head); err != nil {
			if round >= 3 {
				return "", "", nil, errors.New("the branch " + r.epic + " kept moving")
			}
			n := strconv.Itoa(round + 1)
			if err := w.safeGit(ctx, r.repo, "update-ref", r.refs+"/epic", tip); err != nil {
				return "", "", nil, err
			}
			if err := r.bundle(ctx, "epic-"+n+".bundle", r.refs+"/epic"); err != nil {
				return "", "", nil, err
			}
			r.logf("%s moved to %s; putting the work on top", r.epic, short(tip))
			e, err := r.op(ctx, boxOp{Op: "rebase", Bundle: boxIn + "/epic-" + n + ".bundle", Onto: tip}, nil)
			if err != nil {
				return "", "", nil, err
			}
			if !e.OK {
				return "", "", []string{"The branch " + r.epic + " moved during your run. Its new commit " + tip + " is in /in/epic-" + n + ".bundle. Run `git fetch /in/epic-" + n + ".bundle " + r.refs + "/epic` and `git rebase " + tip +
					"`, solve the conflicts, run the tests for your change again, and report again. Git said:\n" + clip(e.Output+e.Error, 2000)}, nil
			}
			r.start = tip
			if err := r.save(ctx); err != nil {
				return "", "", nil, err
			}
			return r.checkWork(ctx, a, round+1)
		}
	}
	// WK-42: only the epic branch, never forced.
	if err := w.safeGit(ctx, r.repo, "push", "--no-verify", "origin", head+":refs/heads/"+r.epic); err != nil {
		if round >= 3 {
			return "", "", nil, err
		}
		r.logf("push to %s refused (%v); looking again", r.epic, err)
		return r.checkWork(ctx, a, round+1)
	}
	r.logf("pushed %s to %s", short(head), r.epic)
	return head, tested, nil, nil
}

// runTest runs the test command on commit in a fresh box without Claude
// or a login, with the project's allowlist only (WK-40).
func (r *buildRun) runTest(ctx context.Context, commit, command string) (bool, string, error) {
	w := r.w
	r.tests++
	n := strconv.Itoa(r.tests)
	if err := w.safeGit(ctx, r.repo, "update-ref", r.refs+"/test", commit); err != nil {
		return false, "", err
	}
	if err := r.bundle(ctx, "test-"+n+".bundle", r.refs+"/test"); err != nil {
		return false, "", err
	}
	proxy, err := startProxy(filepath.Join(r.dir, "tsock", "p.sock"), r.pb.AllowHosts, w.cfg.HubURL, r.logf)
	if err != nil {
		return false, "", fmt.Errorf("the test box's network limit could not be set up: %w", err)
	}
	defer proxy.Close()
	limit := w.boxes.Limits.testLimit
	name := r.boxName("t" + n)
	r.logf("testing %s in box %s: %s", short(commit), name, command)
	b, err := w.startBox(name, w.boxArgs(name, boxTest, r.pb, r.dir, "tsock", limit), boxStart{Bundle: boxIn + "/test-" + n + ".bundle", Commit: commit, Command: command, Timeout: limit.String()})
	if err != nil {
		return false, "", err
	}
	defer b.close()
	tctx, cancel := context.WithTimeout(ctx, limit+3*time.Minute)
	defer cancel()
	e, err := b.wait(tctx, "test_done")
	if err != nil {
		return false, "", fmt.Errorf("the test box: %w", err)
	}
	out := e.Output
	if e.TimedOut {
		out += fmt.Sprintf("\n(stopped after %s)", limit)
	}
	r.logf("test %s: exit %d", map[bool]string{true: "passed", false: "failed"}[e.OK], e.Exit)
	return e.OK, out, nil
}

// protectedChanges lists the files changed from one commit to another
// that are protected and not allowed (WK-43). Names are read with -z:
// without it git quotes names with special or non-ASCII characters, and
// a quoted name would not match.
func (r *buildRun) protectedChanges(ctx context.Context, from, to string) ([]string, error) {
	return r.w.protectedChanges(ctx, r.repo, r.pb, from, to)
}

// protectedChanges lists the files changed from one commit to another in
// repo that pb does not let work change (WK-43, WK-51). pb may be nil.
// With --no-renames a moved file shows at both names, and a file put in
// place of a folder, like a link or a submodule, shows at the folder's
// name, so each is checked.
func (w *Worker) protectedChanges(ctx context.Context, repo string, pb *ProjectBox, from, to string) ([]string, error) {
	out, err := w.gitRaw(ctx, repo, nil, "diff", "-z", "--no-ext-diff", "--name-only", "--no-renames", from, to)
	if err != nil {
		return nil, err
	}
	var bad []string
	for _, f := range strings.Split(out, "\x00") {
		if f != "" && pb.refused(f) {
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
// project's protect_paths, which allow_paths can't open, or a protected
// file (WK-43) not under allow_paths. pb may be nil.
func (pb *ProjectBox) refused(f string) bool {
	if pb == nil {
		return protectedPath(f)
	}
	return underPath(pb.ProtectPaths, f) || protectedPath(f) && !underPath(pb.AllowPaths, f)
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

func short(sha string) string {
	if len(sha) > 10 {
		return sha[:10]
	}
	return sha
}
