// Package fakeworker plays a worker in tests. It talks to the server only
// through the public worker API over HTTP, as a separate worker program
// would, and never calls Claude. Its types are its own, written from the
// worker API doc, not shared with the server.
package fakeworker

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// Worker is one fake worker with its token.
type Worker struct {
	URL   string // server base URL
	Token string
	HTTP  *http.Client
}

// New returns a worker for the server at url.
func New(url, token string) *Worker {
	return &Worker{URL: url, Token: token, HTTP: &http.Client{Timeout: 60 * time.Second}}
}

// Response is a raw API answer.
type Response struct {
	Status int
	Body   []byte
}

// Error is the body of a refused request.
type Error struct {
	Error    string   `json:"error"`
	Reason   string   `json:"reason"`
	Problems []string `json:"problems"`
}

// Err decodes a refusal body.
func (r Response) Err() Error {
	var e Error
	json.Unmarshal(r.Body, &e)
	return e
}

// Decode reads the body into v.
func (r Response) Decode(v any) error { return json.Unmarshal(r.Body, v) }

func (r Response) String() string { return fmt.Sprintf("%d %s", r.Status, bytes.TrimSpace(r.Body)) }

// Do sends one request. body is sent as JSON when not nil.
func (w *Worker) Do(method, path string, body any) (Response, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return Response{}, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, w.URL+path, rd)
	if err != nil {
		return Response{}, err
	}
	if w.Token != "" {
		req.Header.Set("Authorization", "Bearer "+w.Token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := w.HTTP.Do(req)
	if err != nil {
		return Response{}, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	return Response{Status: resp.StatusCode, Body: b}, err
}

// Me asks the server who this worker is.
func (w *Worker) Me() (Response, error) { return w.Do(http.MethodGet, "/api/worker/me", nil) }

// Image is one image on a message in a write claim.
type Image struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Type    string `json:"type"`
	Size    int64  `json:"size"`
	SHA256  string `json:"sha256"`
	Width   int    `json:"width"`
	Height  int    `json:"height"`
	Caption string `json:"caption,omitempty"`
}

// FetchImage asks for one image of a run. Body holds the bytes on 200.
func (w *Worker) FetchImage(runID, imageID int64) (Response, error) {
	return w.Do(http.MethodGet, fmt.Sprintf("/api/worker/runs/%d/images/%d", runID, imageID), nil)
}

// Claim is the reply to a successful claim.
type Claim struct {
	Kind     string `json:"kind"`
	TaskID   int64  `json:"task_id"`
	RunID    int64  `json:"run_id"`
	LeaseEnd string `json:"lease_end"`
	Project  struct {
		ID           int64  `json:"id"`
		Name         string `json:"name"`
		RepoURL      string `json:"repo_url"`
		BaseBranch   string `json:"base_branch"`
		TestApproach string `json:"test_approach"`
	} `json:"project"`
	EarlierRuns []struct {
		RunID   int64  `json:"run_id"`
		Outcome string `json:"outcome"`
		Summary string `json:"summary"`
		Commit  string `json:"commit"`
	} `json:"earlier_runs"`
	Write *struct {
		SessionID int64 `json:"session_id"`
		Messages  []struct {
			ID     int64        `json:"id"`
			Author string       `json:"author"`
			Text   string       `json:"text"`
			Images []Image      `json:"images"`
			Choice *ClaimChoice `json:"choice"`
		} `json:"messages"`
		Requirements []struct {
			Number   int64  `json:"number"`
			Progress string `json:"progress"`
			Retired  bool   `json:"retired"`
			Versions []struct {
				Version  int     `json:"version"`
				State    string  `json:"state"`
				Title    string  `json:"title"`
				Text     string  `json:"text"`
				Priority int     `json:"priority"`
				Tests    []Test  `json:"tests"`
				Pictures []Image `json:"pictures"`
			} `json:"versions"`
		} `json:"requirements"`
	} `json:"write"`
	// Plan, Split and Check hold those kinds' content as sent.
	Plan  json.RawMessage `json:"plan"`
	Split json.RawMessage `json:"split"`
	Check json.RawMessage `json:"check"`
	Build json.RawMessage `json:"build"`
	Merge json.RawMessage `json:"merge"`
	// Test, Triage and Fix hold those kinds' content as sent.
	Test    *TestPart       `json:"test"`
	Triage  json.RawMessage `json:"triage"`
	Fix     json.RawMessage `json:"fix"`
	Release json.RawMessage `json:"release"`
	// Review holds a review claim's content as sent (R3).
	Review json.RawMessage `json:"review"`
}

// TestPart is a test claim's content.
type TestPart struct {
	Command string  `json:"command"`
	Tests   []int64 `json:"tests"`
}

// Test is a test in a claim or a draft. Number 0 means new.
type Test struct {
	Number   int64  `json:"number,omitempty"`
	Title    string `json:"title"`
	How      string `json:"how"`
	Expected string `json:"expected"`
	Kind     string `json:"kind"`
}

// Draft creates (Number 0) or edits a requirement as a draft.
type Draft struct {
	Number   int64  `json:"number,omitempty"`
	Title    string `json:"title"`
	Text     string `json:"text"`
	Priority int    `json:"priority"`
	Tests    []Test `json:"tests"`
	// Pictures nil keeps the pictures; a list, also an empty one, is the whole new list.
	Pictures *[]DraftPicture `json:"pictures,omitempty"`
}

// DraftPicture is a reference picture on a draft: a hub image ID and a caption.
type DraftPicture struct {
	Image   int64  `json:"image"`
	Caption string `json:"caption,omitempty"`
}

// Report is a success or failure report.
type Report struct {
	Outcome string        `json:"outcome"`
	Summary string        `json:"summary"`
	Commit  string        `json:"commit,omitempty"`
	Reply   string        `json:"reply,omitempty"`
	Drafts  []Draft       `json:"drafts,omitempty"`
	Images  []ReportImage `json:"images,omitempty"`
	// Choice offers some of Images with a question.
	Choice *ReportChoice `json:"choice,omitempty"`
	// plan
	Epics      []Epic       `json:"epics,omitempty"`
	NotCovered []NotCovered `json:"not_covered,omitempty"`
	// split
	Approach string      `json:"approach,omitempty"`
	Tasks    []DraftTask `json:"tasks,omitempty"`
	Answers  []Answer    `json:"answers,omitempty"`
	// check
	Findings []Finding `json:"findings,omitempty"`
	Verdicts []Verdict `json:"verdicts,omitempty"`
	// build
	SkipReason     string          `json:"skip_reason,omitempty"`
	CommentAnswers []CommentAnswer `json:"comment_answers,omitempty"`
	TaskChange     *TaskChange     `json:"task_change,omitempty"`
	NewTasks       []NewTask       `json:"new_tasks,omitempty"`
	TestCommand    *string         `json:"test_command,omitempty"`
	TrySteps       string          `json:"try_steps,omitempty"`
	// merge
	Conflicts  []Conflict `json:"conflicts,omitempty"`
	WithClaude *bool      `json:"with_claude,omitempty"`
	// test
	Results []Result `json:"results,omitempty"`
	// triage
	Fixes    []Fix      `json:"fixes,omitempty"`
	AddTo    []AddTo    `json:"add_to,omitempty"`
	NotFixed []NotFixed `json:"not_fixed,omitempty"`
	// fix
	ChangedTests  []NotFixed `json:"changed_tests,omitempty"`
	NeedsPlanning string     `json:"needs_planning,omitempty"`
	// build: ask files with their diffs (RL-29)
	AskFiles []AskFile `json:"ask_files,omitempty"`
	// merge back to review (RL-31)
	Review *Review `json:"review,omitempty"`
	// release (RL-25)
	Steps          []Step `json:"steps,omitempty"`
	Rescue         string `json:"rescue,omitempty"`
	Previous       string `json:"previous,omitempty"`
	PreviousCommit string `json:"previous_commit,omitempty"`
	// review (R5)
	Tried          *Tried          `json:"tried,omitempty"`
	ReviewFindings []ReviewFinding `json:"review_findings,omitempty"`
	Changes        string          `json:"changes,omitempty"`
	Found          string          `json:"found,omitempty"`
	Fixed          string          `json:"fixed,omitempty"`
	Left           string          `json:"left,omitempty"`
	CheckYourself  string          `json:"check_yourself,omitempty"`
	AskFileNotes   []AskFileNote   `json:"ask_file_notes,omitempty"`
	// review (R6): a round 2 review judges each earlier blocking finding.
	ReviewVerdicts []ReviewVerdict `json:"review_verdicts,omitempty"`
	// review (E16): screenshots, or the reason there are none.
	Screenshots   []Screenshot `json:"screenshots,omitempty"`
	NoScreenshots string       `json:"no_screenshots,omitempty"`
	// build (R6): a fix task answers that a finding is wrong, and why.
	FindingAnswers []FindingAnswer `json:"finding_answers,omitempty"`
}

// AskFile is an ask file a build's commit changes (RL-29).
type AskFile struct {
	Path string `json:"path"`
	Diff string `json:"diff"`
}

// Review sends a merged epic back to review (RL-31).
type Review struct {
	Reason   string    `json:"reason"`
	AskFiles []AskFile `json:"ask_files"`
}

// Step is one release step's result (RL-25).
type Step struct {
	Name    string `json:"name"`
	Outcome string `json:"outcome"`
	Log     string `json:"log,omitempty"`
	Rescue  string `json:"rescue,omitempty"`
}

// Result is one test's result in a test report.
type Result struct {
	Test   int64  `json:"test"`
	Result string `json:"result"`
	Log    string `json:"log,omitempty"`
}

// Fix is a new fix task in a triage report.
type Fix struct {
	Title        string   `json:"title,omitempty"`
	Brief        string   `json:"brief"`
	Criteria     string   `json:"criteria"`
	Priority     int      `json:"priority"`
	Tests        []int64  `json:"tests"`
	Capabilities []string `json:"capabilities,omitempty"`
}

// AddTo adds tests to an unfinished fix task.
type AddTo struct {
	Task  int64   `json:"task"`
	Tests []int64 `json:"tests"`
}

// NotFixed is a test and a reason: why it gets no fix, or why a fix
// changed it.
type NotFixed struct {
	Test   int64  `json:"test"`
	Reason string `json:"reason"`
}

// Conflict is a conflict a merge solved.
type Conflict struct {
	Path       string `json:"path"`
	Resolution string `json:"resolution"`
}

// CommentAnswer answers a comment in a build report.
type CommentAnswer struct {
	Comment int64  `json:"comment"`
	Answer  string `json:"answer"`
}

// TaskChange changes the reporting task's brief and criteria.
type TaskChange struct {
	Brief    string `json:"brief"`
	Criteria string `json:"criteria"`
	Reason   string `json:"reason"`
}

// NewTask is a build task a build report adds.
type NewTask struct {
	DraftTask
	DependsOnTasks []int64 `json:"depends_on_tasks,omitempty"`
}

// Epic is a proposed epic in a plan report.
type Epic struct {
	Key            string   `json:"key,omitempty"`
	Title          string   `json:"title,omitempty"`
	Goal           string   `json:"goal"`
	Criteria       string   `json:"criteria"`
	TestNote       string   `json:"test_note"`
	Priority       int      `json:"priority"`
	Requirements   []int64  `json:"requirements"`
	DependsOn      []string `json:"depends_on,omitempty"`
	DependsOnEpics []int64  `json:"depends_on_epics,omitempty"`
	// Images are diagrams with captions (data is base64).
	Images []ReportImage `json:"images,omitempty"`
}

// NotCovered is a plan's reason for not covering a requirement.
type NotCovered struct {
	Requirement int64  `json:"requirement"`
	Reason      string `json:"reason"`
}

// DraftTask is a drafted build task in a split report.
type DraftTask struct {
	Key          string   `json:"key"`
	Title        string   `json:"title"`
	Brief        string   `json:"brief"`
	Criteria     string   `json:"criteria"`
	Tests        string   `json:"tests,omitempty"`
	Priority     int      `json:"priority"`
	DependsOn    []string `json:"depends_on,omitempty"`
	Capabilities []string `json:"capabilities,omitempty"`
}

// Answer answers a finding in a split report.
type Answer struct {
	Finding int64  `json:"finding"`
	Answer  string `json:"answer"`
}

// Finding is a check's finding.
type Finding struct {
	Severity string `json:"severity"`
	About    string `json:"about"`
	Text     string `json:"text"`
}

// Verdict judges a blocking finding from the round before.
type Verdict struct {
	Finding int64  `json:"finding"`
	Solved  *bool  `json:"solved,omitempty"`
	Note    string `json:"note,omitempty"`
}

// Claim asks for work, waiting up to wait seconds. It returns nil for "no
// task".
func (w *Worker) Claim(wait int) (*Claim, Response, error) {
	r, err := w.Do(http.MethodPost, "/api/worker/claim", map[string]int{"wait_seconds": wait})
	if err != nil || r.Status != http.StatusOK {
		return nil, r, err
	}
	var c Claim
	return &c, r, r.Decode(&c)
}

// ClaimRecipes asks for work of the given kinds, naming the projects it
// has release recipes for (RL-7).
func (w *Worker) ClaimRecipes(kinds []string, recipes []int64) (*Claim, Response, error) {
	r, err := w.Do(http.MethodPost, "/api/worker/claim", map[string]any{"wait_seconds": 0, "kinds": kinds, "recipes": recipes, "version": "0.6.0"})
	if err != nil || r.Status != http.StatusOK {
		return nil, r, err
	}
	var c Claim
	return &c, r, r.Decode(&c)
}

// ClaimKinds asks for work of the given kinds (TQ-62), saying why others
// are left out and until when (RFC 3339), both optional.
func (w *Worker) ClaimKinds(wait int, kinds []string, reason, until string) (*Claim, Response, error) {
	body := map[string]any{"wait_seconds": wait, "kinds": kinds}
	if reason != "" {
		body["reason"] = reason
	}
	if until != "" {
		body["until"] = until
	}
	r, err := w.Do(http.MethodPost, "/api/worker/claim", body)
	if err != nil || r.Status != http.StatusOK {
		return nil, r, err
	}
	var c Claim
	return &c, r, r.Decode(&c)
}

// Renew extends the lease on a run.
func (w *Worker) Renew(runID int64) (Response, error) {
	return w.Do(http.MethodPost, fmt.Sprintf("/api/worker/runs/%d/renew", runID), nil)
}

// Report sends a report on a run.
func (w *Worker) Report(runID int64, rep Report) (Response, error) {
	return w.Do(http.MethodPost, fmt.Sprintf("/api/worker/runs/%d/report", runID), rep)
}

// GiveBack is a give back of a held task: why, and optionally when the
// worker can work again (RFC 3339).
type GiveBack struct {
	Reason      string `json:"reason"`
	AvailableAt string `json:"available_at,omitempty"`
}

// GiveBack hands a held task back without it counting as a failure.
func (w *Worker) GiveBack(runID int64, g GiveBack) (Response, error) {
	return w.Do(http.MethodPost, fmt.Sprintf("/api/worker/runs/%d/give-back", runID), g)
}

// Tried is what a review report says it tried in each of the six areas.
type Tried struct {
	UntestedCases  string `json:"untested_cases"`
	FalsePasses    string `json:"false_passes"`
	WeakenedTests  string `json:"weakened_tests"`
	BrokenRules    string `json:"broken_rules"`
	OutsideChanges string `json:"outside_changes"`
	Upgrade        string `json:"upgrade"`
}

// FullTried says something in every area.
func FullTried() *Tried {
	return &Tried{UntestedCases: "tried odd inputs", FalsePasses: "tried a failing run", WeakenedTests: "read the test diffs",
		BrokenRules: "read reqs/", OutsideChanges: "read the diff against base", Upgrade: "upgraded an old database"}
}

// AskFileNote explains one changed ask file in a review report.
type AskFileNote struct {
	Path        string `json:"path"`
	Explanation string `json:"explanation"`
}

// FullParts sets the five texts of the reviewer's summary, a reason for no
// screenshots (unless screenshots are set) and explains
// each of the given ask file paths.
func (r Report) FullParts(askPaths ...string) Report {
	r.Changes, r.Found, r.Fixed, r.Left, r.CheckYourself = "it adds the snake", "nothing wrong", "nothing yet", "nothing", "play one game"
	r.AskFileNotes = nil
	if len(r.Screenshots) == 0 && r.NoScreenshots == "" {
		r.NoScreenshots = "nothing visible changed"
	}
	for _, p := range askPaths {
		r.AskFileNotes = append(r.AskFileNotes, AskFileNote{Path: p, Explanation: "explains " + p})
	}
	return r
}

// ReviewFinding is a finding of a review report.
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

// ReviewVerdict is a round 2 review's judgement of an earlier blocking finding.
type ReviewVerdict struct {
	Finding int    `json:"finding"`
	Solved  bool   `json:"solved"`
	Note    string `json:"note"`
}

// FindingAnswer says a finding is wrong, and why.
type FindingAnswer struct {
	Finding int    `json:"finding"`
	Answer  string `json:"answer"`
}

// ReportImage is an image in a write report. Data is base64.
type ReportImage struct {
	Name    string `json:"name,omitempty"`
	Caption string `json:"caption"`
	Data    string `json:"data"`
}

// NewReportImage makes a report image from bytes.
func NewReportImage(name, caption string, data []byte) ReportImage {
	return ReportImage{Name: name, Caption: caption, Data: base64.StdEncoding.EncodeToString(data)}
}

// ReportChoice is a question offering some of a report's images. Images are
// 1-based places in the report's images.
type ReportChoice struct {
	Question string `json:"question"`
	Images   []int  `json:"images"`
}

// ClaimChoice is the choice on a message in a write claim.
type ClaimChoice struct {
	Question        string  `json:"question"`
	Images          []int64 `json:"images"`
	Answered        bool    `json:"answered"`
	Picked          []int64 `json:"picked"`
	AnswerMessageID int64   `json:"answer_message_id"`
}

// Screenshot is one screenshot of a review report. Image and Before are
// image IDs from UploadImage; Before is 0 for a new view.
type Screenshot struct {
	Caption string `json:"caption"`
	Size    string `json:"size"`
	Image   int64  `json:"image"`
	Before  int64  `json:"before,omitempty"`
	NewView bool   `json:"new_view,omitempty"`
}

// UploadImage sends one picture of a review run. The answer holds
// {id, width, height} on success.
func (w *Worker) UploadImage(runID int64, name string, data []byte) (Response, error) {
	req, err := http.NewRequest(http.MethodPost, w.URL+fmt.Sprintf("/api/worker/runs/%d/images?name=%s", runID, url.QueryEscape(name)), bytes.NewReader(data))
	if err != nil {
		return Response{}, err
	}
	if w.Token != "" {
		req.Header.Set("Authorization", "Bearer "+w.Token)
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := w.HTTP.Do(req)
	if err != nil {
		return Response{}, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	return Response{Status: resp.StatusCode, Body: b}, err
}
