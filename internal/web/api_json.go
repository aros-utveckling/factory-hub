package web

import (
	"fmt"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/store"
)

// The claim reply as JSON (TQ-34, RQ-23). docs/doc-worker-api.md
// describes it for worker authors; keep the two in step.

type claimReply struct {
	Kind        string             `json:"kind"`
	TaskID      int64              `json:"task_id"`
	RunID       int64              `json:"run_id"`
	LeaseEnd    string             `json:"lease_end"`
	Project     projectJSON        `json:"project"`
	EarlierRuns []runJSON          `json:"earlier_runs"`
	Limits      store.WorkerLimits `json:"limits"`
	Write       *writeTaskJSON     `json:"write,omitempty"`
	Plan        *planTaskJSON      `json:"plan,omitempty"`
	Split       *breakdownJSON     `json:"split,omitempty"`
	Check       *breakdownJSON     `json:"check,omitempty"`
	Build       *buildJSON         `json:"build,omitempty"`
	Merge       *mergeJSON         `json:"merge,omitempty"`
	Test        *testRunJSON       `json:"test,omitempty"`
	Triage      *triageJSON        `json:"triage,omitempty"`
	Fix         *fixJSON           `json:"fix,omitempty"`
	Release     *releaseJSON       `json:"release,omitempty"`
	Review      *reviewJSON        `json:"review,omitempty"`
}

// releaseJSON is a release claim's content (RL-8): nothing else from the
// hub reaches a recipe step.
type releaseJSON struct {
	Version   string `json:"version"`
	Commit    string `json:"commit"`
	GoingBack bool   `json:"going_back"`
}

// testRunJSON is a test claim's content (RQ-13): the command, and the
// numbers of all automatic tests in approved versions. Results go to
// FACTORY_RESULTS as JUnit XML (WK-52).
type testRunJSON struct {
	Command string  `json:"command"`
	Tests   []int64 `json:"tests"`
}

// failedTestJSON is a failed test with its requirement and newest result
// from a test run (RQ-32, TQ-34).
type failedTestJSON struct {
	Number         int64  `json:"number"`
	Title          string `json:"title"`
	Requirement    int64  `json:"requirement"`
	ReqTitle       string `json:"requirement_title"`
	Result         string `json:"result"`
	Log            string `json:"log"`
	Commit         string `json:"commit"`
	At             string `json:"at"`
	LastPassCommit string `json:"last_pass_commit"`
	LastPassAt     string `json:"last_pass_at"`
}

type fixSummaryJSON struct {
	TaskID int64   `json:"task_id"`
	State  string  `json:"state"`
	Title  string  `json:"title"`
	Brief  string  `json:"brief"`
	Tests  []int64 `json:"tests"`
}

type mergedJSON struct {
	TaskID  int64  `json:"task_id"`
	Kind    string `json:"kind"`
	Commit  string `json:"commit"`
	Summary string `json:"summary"`
	At      string `json:"at"`
}

// triageJSON is a triage claim's content (RQ-32).
type triageJSON struct {
	Tests     []failedTestJSON `json:"tests"`
	Merged    []mergedJSON     `json:"merged_since"`
	Queue     []fixSummaryJSON `json:"bugfix_queue"`
	Cancelled []fixSummaryJSON `json:"cancelled_fixes"`
	// Capabilities is the list a fix's capabilities come from.
	Capabilities []string `json:"capabilities"`
}

// fixJSON is a fix claim's content (TQ-34, TQ-60).
type fixJSON struct {
	Title        string            `json:"title"`
	Brief        string            `json:"brief"`
	Criteria     string            `json:"criteria"`
	Tests        []failedTestJSON  `json:"tests"`
	Requirements []requirementJSON `json:"requirements"`
	Capabilities []string          `json:"capabilities"`
	Comments     []commentJSON     `json:"comments"`
	TestCommand  string            `json:"test_command"`
	Instruction  string            `json:"instruction"`
}

func failedTestsToJSON(fs []store.FailedTest) []failedTestJSON {
	out := []failedTestJSON{}
	for _, f := range fs {
		out = append(out, failedTestJSON{Number: f.Number, Title: f.Title, Requirement: f.RequirementNumber, ReqTitle: f.RequirementTitle,
			Result: f.Result, Log: f.Log, Commit: f.Commit, At: apiTime(f.At), LastPassCommit: f.LastPassCommit, LastPassAt: apiTime(f.LastPassAt)})
	}
	return out
}

func fixSummariesToJSON(fs []store.FixSummary) []fixSummaryJSON {
	out := []fixSummaryJSON{}
	for _, f := range fs {
		out = append(out, fixSummaryJSON{TaskID: f.TaskID, State: f.State, Title: f.Title, Brief: f.Brief, Tests: nonNil(f.Tests)})
	}
	return out
}

// mergeJSON is a merge claim's content (TQ-34, TQ-60): the epic with its
// branch, and the commit the human accepted, which is the one to merge.
// BuildTasks are the epic's build task IDs, for their rescue branches.
type mergeJSON struct {
	Epic        epicJSON `json:"epic"`
	Commit      string   `json:"commit"`
	BuildTasks  []int64  `json:"build_tasks"`
	Instruction string   `json:"instruction"`
	AskApproved string   `json:"ask_approved_commit"` // RL-31
}

// buildJSON is a build claim's content (TQ-34, TQ-48, TQ-60).
type buildJSON struct {
	Epic         epicJSON          `json:"epic"`
	Approach     string            `json:"approach"`
	Requirements []requirementJSON `json:"requirements"`
	Title        string            `json:"title"`
	Brief        string            `json:"brief"`
	Criteria     string            `json:"criteria"`
	Tests        string            `json:"tests"`
	Capabilities []string          `json:"capabilities"`
	Comments     []commentJSON     `json:"comments"`
	Dependencies []dependencyJSON  `json:"dependencies"`
	TestCommand  string            `json:"test_command"`
	Instruction  string            `json:"instruction"`
	// Feedback and FeedbackImages: the epic's send backs; left out when none.
	Feedback       []string            `json:"feedback,omitempty"`
	FeedbackImages []feedbackImageJSON `json:"feedback_images,omitempty"`
	// ReviewFindings: the blocking findings a fix task holds (R6).
	ReviewFindings []reviewFindingJSON `json:"review_findings,omitempty"`
}

// commentJSON is a comment on a build task. Answer is set once a report
// answered it; such a comment needs no new answer.
type commentJSON struct {
	ID     int64  `json:"id"`
	Text   string `json:"text"`
	At     string `json:"at"`
	Answer string `json:"answer,omitempty"`
}

type dependencyJSON struct {
	TaskID      int64    `json:"task_id"`
	Title       string   `json:"title"`
	State       string   `json:"state"`
	Summaries   []string `json:"summaries"`
	SkipReasons []string `json:"skip_reasons"`
}

func commentsToJSON(cs []store.Comment) []commentJSON {
	out := []commentJSON{}
	for _, c := range cs {
		cj := commentJSON{ID: c.ID, Text: c.Body, At: apiTime(c.At)}
		if c.Answer != nil {
			cj.Answer = c.Answer.Text
		}
		out = append(out, cj)
	}
	return out
}

// planTaskJSON is a plan claim's content (RQ-8). Each requirement holds
// only the approved version given to this run.
type planTaskJSON struct {
	ToPlan   []planRequirementJSON `json:"requirements_to_plan"`
	Others   []planRequirementJSON `json:"other_requirements"`
	Epics    []epicJSON            `json:"epics"`
	Rejected []rejectedJSON        `json:"rejected_epics"`
	Note     string                `json:"note,omitempty"` // RL-32
}

type planRequirementJSON struct {
	requirementJSON
	NotCovered     []string `json:"not_covered_before"`
	CurrentResults []string `json:"current_results"` // like "T2 fail: the note"
}

type epicJSON struct {
	Number             int64                 `json:"number"`
	State              string                `json:"state"`
	Title              string                `json:"title"`
	Goal               string                `json:"goal"`
	Criteria           string                `json:"criteria"`
	TestNote           string                `json:"test_note"`
	Priority           int                   `json:"priority"`
	Branch             string                `json:"branch"`
	Requirements       []epicRequirementJSON `json:"requirements"`
	DependsOn          []int64               `json:"depends_on"`
	RequirementChanged bool                  `json:"requirement_changed"`
}

type epicRequirementJSON struct {
	Number  int64 `json:"number"`
	Version int   `json:"version"`
	Changed bool  `json:"changed"`
}

type rejectedJSON struct {
	Number   int64  `json:"number"`
	Title    string `json:"title"`
	Goal     string `json:"goal"`
	Feedback string `json:"feedback"`
}

// breakdownJSON is a split or check claim's content (TQ-34).
type breakdownJSON struct {
	Epic          epicJSON          `json:"epic"`
	Cycle         int               `json:"cycle"`
	StartFrom     string            `json:"start_from"`
	Round         int               `json:"round"`
	RoundsAllowed int               `json:"rounds_allowed"`
	Requirements  []requirementJSON `json:"requirements"`
	Capabilities  []string          `json:"capabilities"`
	Feedback      []string          `json:"feedback"`
	// FeedbackImages: the send backs' images; Feedback is the 1-based place
	// in Feedback. Left out when empty.
	FeedbackImages []feedbackImageJSON `json:"feedback_images,omitempty"`
	EarlierTasks   []epicTaskJSON      `json:"earlier_tasks"`
	Breakdowns     []breakdownVersJSON `json:"breakdowns"`
	ToAnswer       []findingJSON       `json:"findings_to_answer,omitempty"`
	ToJudge        []findingJSON       `json:"findings_to_judge,omitempty"`
	Version        int                 `json:"version,omitempty"`
	Checklist      string              `json:"checklist,omitempty"`
	Instruction    string              `json:"instruction,omitempty"`
}

type epicTaskJSON struct {
	TaskID    int64    `json:"task_id"`
	Kind      string   `json:"kind"`
	Cycle     int      `json:"cycle"`
	Round     int      `json:"round"`
	State     string   `json:"state"`
	Summaries []string `json:"summaries"`
}

type breakdownVersJSON struct {
	Version  int           `json:"version"`
	Cycle    int           `json:"cycle"`
	Round    int           `json:"round"`
	Approach string        `json:"approach"`
	Tasks    []draftJSON   `json:"tasks"`
	Answers  []answerJSON  `json:"answers"`
	Findings []findingJSON `json:"findings"`
	Verdicts []verdictJSON `json:"verdicts"`
}

type draftJSON struct {
	Key          string   `json:"key"`
	Title        string   `json:"title"`
	Brief        string   `json:"brief"`
	Criteria     string   `json:"criteria"`
	Tests        string   `json:"tests"`
	Priority     int      `json:"priority"`
	DependsOn    []string `json:"depends_on"`
	Capabilities []string `json:"capabilities"`
}

type answerJSON struct {
	Finding int64  `json:"finding"`
	Answer  string `json:"answer"`
}

type findingJSON struct {
	Number   int64  `json:"number"`
	Version  int    `json:"version"`
	Severity string `json:"severity"`
	About    string `json:"about"`
	Text     string `json:"text"`
}

type verdictJSON struct {
	Finding int64  `json:"finding"`
	Solved  bool   `json:"solved"`
	Note    string `json:"note"`
}

// freshSession is the check instruction TQ-34 asks for.
const freshSession = "Review in a fresh session, not one that wrote this breakdown. Judge only what is written here and in the repository."

type projectJSON struct {
	ID           int64  `json:"id"`
	Name         string `json:"name"`
	RepoURL      string `json:"repo_url"`
	BaseBranch   string `json:"base_branch"`
	TestApproach string `json:"test_approach"`
}

type runJSON struct {
	RunID     int64  `json:"run_id"`
	WorkerID  int64  `json:"worker_id"`
	StartedAt string `json:"started_at"`
	EndedAt   string `json:"ended_at"`
	Outcome   string `json:"outcome"`
	Summary   string `json:"summary"`
	Commit    string `json:"commit"`
}

type writeTaskJSON struct {
	SessionID    int64             `json:"session_id"`
	Messages     []messageJSON     `json:"messages"`
	Requirements []requirementJSON `json:"requirements"`
}

type messageJSON struct {
	ID     int64  `json:"id"`
	Author string `json:"author"`
	Text   string `json:"text"`
	At     string `json:"at"`
	// Images are left out when the message has none.
	Images []imageJSON `json:"images,omitempty"`
	// Choice is left out when the message offers none.
	Choice *choiceJSON `json:"choice,omitempty"`
}

type choiceJSON struct {
	Question string  `json:"question"`
	Images   []int64 `json:"images"`
	Answered bool    `json:"answered"`
	Picked   []int64 `json:"picked"`
	// AnswerMessageID is left out until the choice is answered.
	AnswerMessageID int64 `json:"answer_message_id,omitempty"`
}

// feedbackImageJSON is an image of a send back. Feedback is its 1-based
// place in the claim's feedback list.
type feedbackImageJSON struct {
	Feedback int    `json:"feedback"`
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Type     string `json:"type"`
	Size     int64  `json:"size"`
	SHA256   string `json:"sha256"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
}

// sendBacksToJSON gives the feedback texts and their images.
func sendBacksToJSON(sbs []store.SendBack) ([]string, []feedbackImageJSON) {
	var texts []string
	var imgs []feedbackImageJSON
	for i, sb := range sbs {
		texts = append(texts, sb.Text)
		for _, im := range sb.Images {
			imgs = append(imgs, feedbackImageJSON{Feedback: i + 1, ID: im.ID, Name: im.Name, Type: im.ContentType, Size: im.Size,
				SHA256: im.SHA256, Width: im.Width, Height: im.Height})
		}
	}
	return texts, imgs
}

type imageJSON struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Type   string `json:"type"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	// Caption is left out when the image has none.
	Caption string `json:"caption,omitempty"`
}

// imagesOnlyText is the text of a message that holds only images, so an older
// worker does not see an empty message.
const imagesOnlyText = "(This message holds only images.)"

type requirementJSON struct {
	Number   int64         `json:"number"`
	Progress string        `json:"progress"`
	Retired  bool          `json:"retired"`
	Versions []versionJSON `json:"versions"`
}

type versionJSON struct {
	Version  int        `json:"version"`
	State    string     `json:"state"`
	Title    string     `json:"title"`
	Text     string     `json:"text"`
	Priority int        `json:"priority"`
	Tests    []testJSON `json:"tests"`
	// Pictures are the version's reference pictures in order, left out when it has none.
	Pictures []imageJSON `json:"pictures,omitempty"`
}

type testJSON struct {
	Number   int64  `json:"number"`
	Title    string `json:"title"`
	How      string `json:"how"`
	Expected string `json:"expected"`
	Kind     string `json:"kind"`
}

// apiTime turns a stored time into RFC 3339 for the API.
func apiTime(v string) string {
	if v == "" {
		return ""
	}
	return store.ParseTime(v).Format(time.RFC3339)
}

func claimJSON(c *store.Claim) claimReply {
	out := claimReply{
		Kind:     c.Task.Kind,
		TaskID:   c.Task.ID,
		RunID:    c.Run.ID,
		LeaseEnd: apiTime(c.Run.LeaseEnd),
		Project: projectJSON{ID: c.Project.ID, Name: c.Project.Name, RepoURL: c.Project.RepoURL,
			BaseBranch: c.Project.BaseBranch, TestApproach: c.Project.TestApproach},
		EarlierRuns: []runJSON{},
	}
	for _, r := range c.EarlierRuns {
		out.EarlierRuns = append(out.EarlierRuns, runJSON{RunID: r.ID, WorkerID: r.WorkerID, StartedAt: apiTime(r.StartedAt),
			EndedAt: apiTime(r.EndedAt), Outcome: r.Outcome, Summary: r.Summary, Commit: r.Commit})
	}
	if c.Write != nil {
		wj := &writeTaskJSON{SessionID: c.Write.SessionID, Messages: []messageJSON{}, Requirements: []requirementJSON{}}
		for _, m := range c.Write.Messages {
			mj := messageJSON{ID: m.ID, Author: m.Author, Text: m.Text, At: apiTime(m.At)}
			for _, im := range m.Images {
				mj.Images = append(mj.Images, imageJSON{ID: im.ID, Name: im.Name, Type: im.ContentType, Size: im.Size,
					SHA256: im.SHA256, Width: im.Width, Height: im.Height, Caption: im.Caption})
			}
			if c := m.Choice; c != nil {
				mj.Choice = &choiceJSON{Question: c.Question, Images: c.Offered, Answered: c.Answered, Picked: c.Picked, AnswerMessageID: c.AnswerMessageID}
			}
			if mj.Text == "" && len(mj.Images) > 0 {
				mj.Text = imagesOnlyText
			}
			wj.Messages = append(wj.Messages, mj)
		}
		for _, r := range c.Write.Requirements {
			wj.Requirements = append(wj.Requirements, requirementToJSON(r))
		}
		out.Write = wj
	}
	if c.Plan != nil {
		pj := &planTaskJSON{ToPlan: []planRequirementJSON{}, Others: []planRequirementJSON{}, Epics: []epicJSON{}, Rejected: []rejectedJSON{}}
		for _, r := range c.Plan.ToPlan {
			pj.ToPlan = append(pj.ToPlan, planRequirementToJSON(r))
		}
		for _, r := range c.Plan.Others {
			pj.Others = append(pj.Others, planRequirementToJSON(r))
		}
		for _, e := range c.Plan.Epics {
			pj.Epics = append(pj.Epics, epicToJSON(e))
		}
		for _, r := range c.Plan.Rejected {
			pj.Rejected = append(pj.Rejected, rejectedJSON{Number: r.Number, Title: r.Title, Goal: r.Goal, Feedback: r.Feedback})
		}
		pj.Note = c.Plan.Note
		out.Plan = pj
	}
	if b := c.Build; b != nil {
		bj := &buildJSON{Epic: epicToJSON(b.Epic), Approach: b.Approach, Requirements: []requirementJSON{},
			Title: c.Task.Title, Brief: c.Task.Brief, Criteria: c.Task.Criteria, Tests: c.Task.Tests,
			Capabilities: nonNil(b.Capabilities), Comments: commentsToJSON(b.Comments), Dependencies: []dependencyJSON{},
			TestCommand: b.TestCommand, Instruction: b.Instruction}
		bj.Feedback, bj.FeedbackImages = sendBacksToJSON(b.SendBacks)
		for _, r := range b.Requirements {
			bj.Requirements = append(bj.Requirements, requirementToJSON(r))
		}
		for _, d := range b.Dependencies {
			bj.Dependencies = append(bj.Dependencies, dependencyJSON{TaskID: d.TaskID, Title: d.Title, State: d.State,
				Summaries: nonNil(d.Summaries), SkipReasons: nonNil(d.SkipReasons)})
		}
		for _, f := range b.ReviewFindings {
			bj.ReviewFindings = append(bj.ReviewFindings, reviewFindingJSON{Number: f.Number, Severity: f.Severity, Text: f.Text, ProofCommand: f.ProofCommand, ProofResult: f.ProofResult})
		}
		out.Build = bj
	}
	if t := c.Test; t != nil {
		out.Test = &testRunJSON{Command: t.Command, Tests: nonNil(t.Tests)}
	}
	if t := c.Triage; t != nil {
		tj := &triageJSON{Tests: failedTestsToJSON(t.Tests), Merged: []mergedJSON{}, Queue: fixSummariesToJSON(t.Queue), Cancelled: fixSummariesToJSON(t.Cancelled), Capabilities: nonNil(t.Capabilities)}
		for _, m := range t.Merged {
			tj.Merged = append(tj.Merged, mergedJSON{TaskID: m.TaskID, Kind: m.Kind, Commit: m.Commit, Summary: m.Summary, At: apiTime(m.At)})
		}
		out.Triage = tj
	}
	if f := c.Fix; f != nil {
		fj := &fixJSON{Title: c.Task.Title, Brief: c.Task.Brief, Criteria: c.Task.Criteria, Tests: failedTestsToJSON(f.Tests),
			Requirements: []requirementJSON{}, Capabilities: nonNil(f.Capabilities), Comments: commentsToJSON(f.Comments),
			TestCommand: f.TestCommand, Instruction: f.Instruction}
		for _, r := range f.Requirements {
			fj.Requirements = append(fj.Requirements, requirementToJSONWith(r, false))
		}
		out.Fix = fj
	}
	if m := c.Merge; m != nil {
		out.Merge = &mergeJSON{Epic: epicToJSON(m.Epic), Commit: m.Commit, BuildTasks: nonNil(m.BuildTasks), Instruction: m.Instruction, AskApproved: m.AskApproved}
	}
	if r := c.Release; r != nil {
		out.Release = &releaseJSON{Version: r.Version, Commit: r.Commit, GoingBack: r.GoingBack}
	}
	if r := c.Review; r != nil {
		out.Review = reviewToJSON(r)
	}
	if b := c.Breakdown; b != nil {
		bj := &breakdownJSON{Epic: epicToJSON(b.Epic), Cycle: c.Task.Cycle, StartFrom: b.StartFrom, Round: b.Round, RoundsAllowed: b.Epic.RoundsAllowed,
			Requirements: []requirementJSON{}, Capabilities: nonNil(b.Capabilities), Feedback: nonNil(b.Feedback),
			EarlierTasks: []epicTaskJSON{}, Breakdowns: []breakdownVersJSON{}}
		_, bj.FeedbackImages = sendBacksToJSON(b.SendBacks)
		for _, r := range b.Requirements {
			bj.Requirements = append(bj.Requirements, requirementToJSON(r))
		}
		for _, t := range b.EarlierTasks {
			bj.EarlierTasks = append(bj.EarlierTasks, epicTaskJSON{TaskID: t.TaskID, Kind: t.Kind, Cycle: t.Cycle, Round: t.Round, State: t.State, Summaries: nonNil(t.Summaries)})
		}
		for _, v := range b.Breakdowns {
			vj := breakdownVersJSON{Version: v.Version, Cycle: v.Cycle, Round: v.Round, Approach: v.Approach, Tasks: []draftJSON{}, Answers: []answerJSON{},
				Findings: findingsToJSON(v.Findings), Verdicts: []verdictJSON{}}
			for _, d := range v.Drafts {
				vj.Tasks = append(vj.Tasks, draftJSON{Key: d.Key, Title: d.Title, Brief: d.Brief, Criteria: d.Criteria, Tests: d.Tests,
					Priority: d.Priority, DependsOn: nonNil(d.DependsOn), Capabilities: nonNil(d.Capabilities)})
			}
			for _, a := range v.Answers {
				vj.Answers = append(vj.Answers, answerJSON{Finding: a.Finding, Answer: a.Answer})
			}
			for _, x := range v.Verdicts {
				vj.Verdicts = append(vj.Verdicts, verdictJSON{Finding: x.Finding, Solved: x.Solved, Note: x.Note})
			}
			bj.Breakdowns = append(bj.Breakdowns, vj)
		}
		if c.Task.Kind == store.KindSplit {
			bj.ToAnswer = findingsToJSON(b.ToAnswer)
			out.Split = bj
		} else {
			bj.ToJudge = findingsToJSON(b.ToJudge)
			bj.Version = b.Version
			bj.Checklist = b.Checklist
			bj.Instruction = freshSession
			out.Check = bj
		}
	}
	return out
}

func requirementToJSON(r store.Requirement) requirementJSON {
	return requirementToJSONWith(r, true)
}

// requirementToJSONWith leaves the pictures out when pictures is false: a fix
// claim does not list them.
func requirementToJSONWith(r store.Requirement, pictures bool) requirementJSON {
	rj := requirementJSON{Number: r.Number, Progress: r.Progress, Retired: r.Retired, Versions: []versionJSON{}}
	for _, v := range r.Versions {
		vj := versionJSON{Version: v.Version, State: v.State, Title: v.Title, Text: v.Text, Priority: v.Priority, Tests: []testJSON{}}
		for _, t := range v.Tests {
			vj.Tests = append(vj.Tests, testJSON{Number: t.Number, Title: t.Title, How: t.How, Expected: t.Expected, Kind: t.Kind()})
		}
		if pictures {
			for _, im := range v.Pictures {
				vj.Pictures = append(vj.Pictures, imageJSON{ID: im.ID, Name: im.Name, Type: im.ContentType, Size: im.Size,
					SHA256: im.SHA256, Width: im.Width, Height: im.Height, Caption: im.Caption})
			}
		}
		rj.Versions = append(rj.Versions, vj)
	}
	return rj
}

func planRequirementToJSON(r store.Requirement) planRequirementJSON {
	pj := planRequirementJSON{requirementJSON: requirementToJSON(r), NotCovered: []string{}, CurrentResults: []string{}}
	for _, n := range r.NotCovered {
		pj.NotCovered = append(pj.NotCovered, n.Reason)
	}
	for _, c := range r.CurrentResults() {
		line := fmt.Sprintf("T%d %s", c.TestNumber, c.Result)
		if c.Note != "" {
			line += ": " + c.Note
		}
		pj.CurrentResults = append(pj.CurrentResults, line)
	}
	return pj
}

func epicToJSON(e store.Epic) epicJSON {
	ej := epicJSON{Number: e.Number, State: e.State, Title: e.Title, Goal: e.Goal, Criteria: e.Criteria, TestNote: e.TestNote, Priority: e.Priority,
		Branch: e.Branch, Requirements: []epicRequirementJSON{}, DependsOn: []int64{}, RequirementChanged: e.RequirementChanged()}
	for _, r := range e.Requirements {
		ej.Requirements = append(ej.Requirements, epicRequirementJSON{Number: r.Number, Version: r.Version, Changed: r.Changed})
	}
	for _, d := range e.DependsOn {
		ej.DependsOn = append(ej.DependsOn, d.Number)
	}
	return ej
}

func findingsToJSON(fs []store.Finding) []findingJSON {
	out := []findingJSON{}
	for _, f := range fs {
		sev, about := "minor", f.Draft
		if f.Blocking {
			sev = "blocking"
		}
		if about == "" {
			about = "breakdown"
		}
		out = append(out, findingJSON{Number: f.Number, Version: f.Version, Severity: sev, About: about, Text: f.Text})
	}
	return out
}

// reviewJSON is a review claim's content (R3): the epic, its requirements
// with their tests, each build task's text and the exact commit. It has no
// run summaries, skip reasons or comment answers. EarlierFindings and
// FixAnswers are empty until a review follows a fix.
type reviewJSON struct {
	Epic            epicJSON            `json:"epic"`
	Requirements    []requirementJSON   `json:"requirements"`
	Tasks           []reviewTaskJSON    `json:"tasks"`
	Commit          string              `json:"commit"`
	BaseBranch      string              `json:"base_branch"`
	TestCommand     string              `json:"test_command"`
	EarlierFindings []reviewFindingJSON `json:"earlier_findings"`
	FixAnswers      []fixAnswerJSON     `json:"fix_answers"`
	AskFiles        []string            `json:"ask_files"`
	Round           int                 `json:"round"`
}

type reviewTaskJSON struct {
	TaskID   int64  `json:"task_id"`
	Title    string `json:"title"`
	Brief    string `json:"brief"`
	Criteria string `json:"criteria"`
	Tests    string `json:"tests"`
	State    string `json:"state"`
}

type reviewFindingJSON struct {
	Number       int    `json:"number"`
	Severity     string `json:"severity"`
	Text         string `json:"text"`
	ProofCommand string `json:"proof_command"`
	ProofResult  string `json:"proof_result"`
}

type fixAnswerJSON struct {
	Finding int    `json:"finding"`
	Answer  string `json:"answer"`
}

func reviewToJSON(r *store.ReviewContext) *reviewJSON {
	rj := &reviewJSON{Epic: epicToJSON(r.Epic), Requirements: []requirementJSON{}, Tasks: []reviewTaskJSON{}, Commit: r.Commit,
		BaseBranch: r.BaseBranch, TestCommand: r.TestCommand, EarlierFindings: []reviewFindingJSON{}, FixAnswers: []fixAnswerJSON{}, AskFiles: append([]string{}, r.AskFiles...), Round: r.Round}
	for _, q := range r.Requirements {
		rj.Requirements = append(rj.Requirements, requirementToJSON(q))
	}
	for _, t := range r.Tasks {
		rj.Tasks = append(rj.Tasks, reviewTaskJSON{TaskID: t.ID, Title: t.Title, Brief: t.Brief, Criteria: t.Criteria, Tests: t.Tests, State: t.State})
	}
	for _, f := range r.EarlierFindings {
		rj.EarlierFindings = append(rj.EarlierFindings, reviewFindingJSON{Number: f.Number, Severity: f.Severity, Text: f.Text, ProofCommand: f.ProofCommand, ProofResult: f.ProofResult})
	}
	for _, a := range r.FixAnswers {
		rj.FixAnswers = append(rj.FixAnswers, fixAnswerJSON{Finding: a.Finding, Answer: a.Answer})
	}
	return rj
}
