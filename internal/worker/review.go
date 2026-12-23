package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// ReviewClaim is a review claim's content (R3): the epic, its requirements
// with their tests, each build task's text and the exact commit to review.
// It holds nothing the builders said about their own work.
type ReviewClaim struct {
	Epic         ClaimEpic          `json:"epic"`
	Requirements []ClaimRequirement `json:"requirements"`
	Tasks        []struct {
		TaskID   int64  `json:"task_id"`
		Title    string `json:"title"`
		Brief    string `json:"brief"`
		Criteria string `json:"criteria"`
		Tests    string `json:"tests"`
		State    string `json:"state"`
	} `json:"tasks"`
	Commit          string `json:"commit"`
	BaseBranch      string `json:"base_branch"`
	TestCommand     string `json:"test_command"`
	EarlierFindings []struct {
		Number       int    `json:"number"`
		Severity     string `json:"severity"`
		Text         string `json:"text"`
		ProofCommand string `json:"proof_command"`
		ProofResult  string `json:"proof_result"`
	} `json:"earlier_findings"`
	FixAnswers []struct {
		Finding int    `json:"finding"`
		Answer  string `json:"answer"`
	} `json:"fix_answers"`
	AskFiles []string `json:"ask_files"`
	Round    int      `json:"round"`
}

// ReviewTried is what a review says it tried in each of the six areas.
// Empty areas are sent as they are: the hub refuses them by name.
type ReviewTried struct {
	UntestedCases  string `json:"untested_cases"`
	FalsePasses    string `json:"false_passes"`
	WeakenedTests  string `json:"weakened_tests"`
	BrokenRules    string `json:"broken_rules"`
	OutsideChanges string `json:"outside_changes"`
	Upgrade        string `json:"upgrade"`
}

// ReviewFinding is a finding of a review, blocking or minor.
type ReviewFinding struct {
	Severity string       `json:"severity"`
	Text     string       `json:"text"`
	Proof    *ReviewProof `json:"proof,omitempty"`
}

// ReviewProof is what was run and what happened.
type ReviewProof struct {
	Command string `json:"command"`
	Result  string `json:"result"`
}

// AskFileNote is the reviewer's explanation of one changed ask file.
type AskFileNote struct {
	Path        string `json:"path"`
	Explanation string `json:"explanation"`
}

// ReviewVerdict judges an earlier blocking finding in round 2.
type ReviewVerdict struct {
	Finding int    `json:"finding"`
	Solved  bool   `json:"solved"`
	Note    string `json:"note"`
}

// reviewAnswer is what Claude hands the worker for a review.
type reviewAnswer struct {
	Summary       string          `json:"summary"`
	Tried         *ReviewTried    `json:"tried"`
	Findings      []ReviewFinding `json:"findings"`
	Changes       string          `json:"changes"`
	Found         string          `json:"found"`
	Fixed         string          `json:"fixed"`
	Left          string          `json:"left"`
	CheckYourself string          `json:"check_yourself"`
	AskFileNotes  []AskFileNote   `json:"ask_file_notes"`
	Verdicts      []ReviewVerdict `json:"review_verdicts"`
	// Screenshots name files in /out; NoScreenshots says why there are none.
	Screenshots   []ScreenshotAnswer `json:"screenshots"`
	NoScreenshots string             `json:"no_screenshots"`
}

// buildReview checks only the form of a review's answer; the hub checks
// the areas (R5).
func buildReview(output json.RawMessage) (report, []string) {
	rep, _, p := parseReview(output)
	return rep, p
}

// parseReview is buildReview that also gives the answer, for the files its
// screenshots name.
func parseReview(output json.RawMessage) (report, reviewAnswer, []string) {
	var a reviewAnswer
	if p := decodeAnswer(output, &a); p != nil {
		return report{}, a, p
	}
	var p []string
	if a.Tried == nil {
		p = append(p, "tried: say what you tried in each of the six areas")
	}
	if a.AskFileNotes == nil {
		p = append(p, "ask_file_notes: give a list, empty if no ask file changed")
	}
	for i, f := range a.Findings {
		if f.Severity != "blocking" && f.Severity != "minor" {
			p = append(p, fmt.Sprintf("finding %d: severity must be blocking or minor", i+1))
		}
	}
	p = append(p, screenshotProblems(a.Screenshots)...)
	if len(p) > 0 {
		return report{}, a, p
	}
	return report{Outcome: "success", Summary: summaryOr(a.Summary, "Reviewed."), Tried: a.Tried, ReviewFindings: a.Findings,
		Changes: a.Changes, Found: a.Found, Fixed: a.Fixed, Left: a.Left, CheckYourself: a.CheckYourself, AskFileNotes: a.AskFileNotes, ReviewVerdicts: a.Verdicts, NoScreenshots: a.NoScreenshots}, a, nil
}

// reviewBaseRef is the base branch's name in the review's box.
func reviewBaseRef(runID int64) string {
	return fmt.Sprintf("refs/remotes/in/r%d/base", runID)
}

// reviewPrompt is the task for a review run, built only from the claim.
func reviewPrompt(c *Claim) string {
	var b strings.Builder
	rv := c.Review
	p := c.Project
	fmt.Fprintf(&b, "# Project\n\nName: %s\nBase branch: %s\nTest approach: %s\n", p.Name, rv.BaseBranch, p.TestApproach)
	if rv.TestCommand != "" {
		fmt.Fprintf(&b, "The project's test command: %s\n", rv.TestCommand)
	} else {
		b.WriteString("The project has no test command yet.\n")
	}
	b.WriteString("\n# The epic\n\n")
	writeEpic(&b, rv.Epic)
	b.WriteString("# Requirements\n\n")
	for _, r := range rv.Requirements {
		writeRequirementPictures(&b, r, c)
	}
	b.WriteString(c.pictureAdvice())
	b.WriteString("# The tasks that built it\n\n")
	for _, t := range rv.Tasks {
		fmt.Fprintf(&b, "## #%d %s (%s)\n\nBrief:\n%s\n\nAcceptance criteria:\n%s\n\nTests:\n%s\n\n", t.TaskID, t.Title, t.State, t.Brief, t.Criteria, t.Tests)
	}
	if len(rv.EarlierFindings) > 0 {
		b.WriteString("# Earlier findings\n\n")
		for _, f := range rv.EarlierFindings {
			fmt.Fprintf(&b, "- Finding %d (%s): %s\n", f.Number, f.Severity, f.Text)
			if f.ProofCommand != "" || f.ProofResult != "" {
				fmt.Fprintf(&b, "  Proof: ran `%s`: %s\n", f.ProofCommand, f.ProofResult)
			}
		}
		b.WriteString("\n")
	}
	if len(rv.FixAnswers) > 0 {
		b.WriteString("# The fix's answers to those findings\n\n")
		for _, a := range rv.FixAnswers {
			fmt.Fprintf(&b, "- Finding %d: %s\n", a.Finding, a.Answer)
		}
		b.WriteString("\n")
	}
	if len(rv.AskFiles) > 0 {
		b.WriteString("# Ask files this epic changed\n\nThe human must approve each of these files. Explain each one in ask_file_notes.\n\n")
		for _, f := range rv.AskFiles {
			fmt.Fprintf(&b, "- %s\n", f)
		}
		b.WriteString("\n")
	}
	if rv.Round > 0 {
		fmt.Fprintf(&b, "# Round\n\nThis is review round %d.\n", rv.Round)
		if rv.Round >= 2 {
			b.WriteString("Give a verdict in review_verdicts for each earlier blocking finding above: finding number, solved (true or false) and a note. Judge the fix's answers too: an answer that a finding is wrong may be right. What is fixed and what is left, in fixed and left, must reflect your verdicts.\n")
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, `# Your task: review commit %s

Your working directory is the epic's work at commit %s. The base branch is %s in this repository: compare with it, for example git diff %s...HEAD.
You have the tools Bash, Read, Edit, Write, Glob and Grep. You may run the project's test command and your own experiments. Nothing you change is kept: no commit, file or branch leaves the box. Only your answer does, and the pictures it names (see Screenshots below).

Try to break the work in each of these six areas, and say what you tried in each (tried):
1. Cases the tests don't cover (untested_cases).
2. Results that say pass when they shouldn't (false_passes).
3. Weakened tests: tests changed, skipped or deleted so they pass (weakened_tests).
4. Broken rules from reqs/ (broken_rules).
5. Changes outside the epic (outside_changes).
6. Upgrading from the previous version (upgrade).

Each finding is blocking or minor. Give proof for each blocking finding: the command you ran and what happened. A blocking finding without both is kept as minor.
An empty list of findings is a good result. Do not invent problems.

Then write the summary for the human, in plain words, one text each:
- changes: what this epic changes for them.
- found: what you found.
- fixed: what was fixed in earlier rounds. In the first round nothing was fixed: say so.
- left: what is left. In the first round nothing is left from earlier rounds: say so, and name what you found now.
- check_yourself: what they should check themselves.
In ask_file_notes, give one plain explanation for each ask file listed above, written for the human who approves it. List no other file. With no ask file, give an empty list.
Every text must say something.

Put your whole answer in the structured output.
`, rv.Commit, rv.Commit, reviewBaseRef(c.RunID), reviewBaseRef(c.RunID))
	return b.String()
}

// reviewArgs is Claude's command line for a review: the build run's, with
// the review's schema and role. The first call is always a new session,
// never --resume; only a correction inside the same run resumes the
// review's own session. The model is always opus, whatever the worker's
// model is.
func (r *buildRun) reviewArgs(session string, resume bool) []string {
	a := r.buildArgs(session, resume)
	out := make([]string, 0, len(a)+2)
	for i := 0; i < len(a); i++ {
		switch a[i] {
		case "--json-schema":
			out = append(out, a[i], reviewSchema)
			i++
		case "--append-system-prompt":
			out = append(out, a[i], reviewRole(r.c.Project.Name))
			i++
		case "--model":
			i++
		default:
			out = append(out, a[i])
		}
	}
	return append(out, "--model", "opus")
}

// handleReview runs a review task in a box (R4). The box holds the commit
// under review and the base branch. Nothing is pushed and no rescue
// branch is made; only the report goes to the hub.
func (w *Worker) handleReview(ctx context.Context, c *Claim) {
	pb, why := w.workingBox(c)
	if pb == nil {
		w.giveBack(c.RunID, why+", so it can't review", w.clk.Now().Add(time.Hour))
		return
	}
	r := w.newBuildRun(c, pb, c.Review.Epic.Branch)
	r.reviewing = true
	defer r.cleanup()
	if reason := r.setup(ctx); reason != "" {
		if w.ended(ctx, c.RunID) {
			return
		}
		r.logf("%s", reason)
		w.giveBack(c.RunID, reason, w.clk.Now().Add(15*time.Minute))
		return
	}
	r.reviewWork(ctx)
}

// reviewWork runs Claude until its answer is accepted, or the run ends.
func (r *buildRun) reviewWork(ctx context.Context) {
	w := r.w
	p := &pending{RunID: r.c.RunID, ProjectID: r.c.Project.ID, ProjectName: r.c.Project.Name, Kind: r.c.Kind, Session: newUUID()}
	prompt := reviewPrompt(r.c) + r.screenshotPrompt()
	resume := false
	for {
		r.logf("starting Claude in the box")
		res := r.claude(ctx, r.reviewArgs(p.Session, resume), prompt)
		resume = true
		if w.stopped(ctx, p, res, nil) {
			return
		}
		problems, fail := r.reviewReply(ctx, p, res)
		switch {
		case fail != "":
			r.fail(ctx, p, fail)
			return
		case problems == nil:
			return
		}
		if p.Corrections >= maxCorrections {
			r.fail(ctx, p, fmt.Sprintf("The review was still not accepted after %d corrections: %s", maxCorrections, strings.Join(problems, "; ")))
			return
		}
		p.Corrections++
		r.logf("asking Claude for correction %d of %d: %s", p.Corrections, maxCorrections, strings.Join(problems, "; "))
		prompt = buildCorrectionPrompt(problems)
	}
}

// reviewReply checks the form of Claude's answer and sends the report. It
// returns problems for Claude to fix (nil when the hub accepted), or a
// failure summary.
func (r *buildRun) reviewReply(ctx context.Context, p *pending, res claudeResult) ([]string, string) {
	switch {
	case res.Stopped == "time limit":
		return nil, fmt.Sprintf("Claude ran past the run time limit of %s and was stopped.", r.w.cfg.RunLimit)
	case res.IsError || res.Subtype != "success":
		return nil, fmt.Sprintf("Claude ended with an error (%s): %s", res.Subtype, clip(res.Text+" "+res.Stderr, 300))
	case len(res.Output) == 0 || string(res.Output) == "null":
		return nil, "Claude ended without an answer."
	}
	rep, a, problems := parseReview(res.Output)
	if problems != nil {
		return problems, ""
	}
	pics := r.takePictures(ctx, a.Screenshots)
	switch {
	case pics.stop:
		return nil, ""
	case pics.problems != nil:
		return pics.problems, ""
	}
	for _, s := range a.Screenshots {
		rep.Screenshots = append(rep.Screenshots, ReportScreenshot{Caption: s.Caption, Size: s.Size, Image: pics.ids[s.Image], Before: pics.ids[s.Before], NewView: s.NewView})
	}
	b, _ := json.Marshal(rep)
	p.Report = b
	r.w.save(pendingFile, p)
	return r.w.send(ctx, p), ""
}

// reviewOutDir is the run's output folder in the box.
const reviewOutDir = "/out"

// screenshotPrompt asks for before and after pictures and tells what the
// box has. The run adds it to the review prompt, since only it knows the box.
func (r *buildRun) screenshotPrompt() string {
	base := reviewBaseRef(r.c.RunID)
	var b strings.Builder
	fmt.Fprintf(&b, `
# Screenshots

If the epic changes how something looks, take a screenshot of each changed view from the commit under review (your working directory), each with a caption. A view that is also used on a phone is shown in both sizes: phone size (390 wide) and computer size (1280 wide).
For each screenshot, take a before picture of the same view in the same size from the base branch (%[1]s), or mark it as a new view that has no before (new_view: true). Never give both. Before and after must have the same width. Check out the base branch in a separate folder, for example git worktree add /tmp/base %[1]s, and use the same sample data for both.
If nothing visible changed, give the reason in no_screenshots instead of screenshots. Never leave out both. If you find no browser, say so as the reason.

Answer shape: screenshots is a list of {caption, size ("phone" or "computer"), image, before, new_view}. image and before are plain file names in /out, no folders.

The browser: the box has Chromium and Firefox from Playwright in the folder $PLAYWRIGHT_BROWSERS_PATH (/ms-playwright). Find the program with ls $PLAYWRIGHT_BROWSERS_PATH, for example $PLAYWRIGHT_BROWSERS_PATH/chromium-*/chrome-linux*/chrome. A headless screenshot at a window size: chrome --headless --no-sandbox --window-size=1280,800 --screenshot=shot.png URL (Chromium needs --no-sandbox in the box; use 390,800 for phone size). Firefox: firefox --headless --window-size 1280,800 --screenshot shot.png URL.

Start the app and take its pictures in the same command, since each command may have its own network. Look in the project's README, docs and CLAUDE.md for a command that starts the app with sample data. If the base branch lacks that command, copy it over from the commit under review into the separate folder.

Where to save: first in a folder in your working directory. Open every picture there with the Read tool and check that it shows the right view, not an error or a sign-in page. Only then copy it directly into /out, with no subfolder, as a plain file readable by all (chmod 644). Give only the file name in the answer. Limits: PNG, JPEG or WebP, 10 MB each, 40 pictures. Nothing else in /out is used.
`, base)
	r.boxFacts(&b)
	return b.String()
}
