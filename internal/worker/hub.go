package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/version"
)

// hub is the worker's client for the hub's worker API
// (docs/doc-worker-api.md). Only the worker talks to the hub (WK-14).
type hub struct {
	base  string
	token string
	http  *http.Client
	// long is for reports, which can hold images and take long on a slow line.
	long *http.Client
}

func newHub(base, token string) *hub {
	return &hub{base: base, token: token, http: &http.Client{Timeout: 2 * time.Minute}, long: &http.Client{Timeout: reportTimeout}}
}

// refusal is an answer the hub gave on purpose: a 4xx with its error body.
// Anything else (no connection, 5xx) is a plain error and worth retrying.
type refusal struct {
	Status   int
	Code     string   `json:"error"`
	Reason   string   `json:"reason"`
	Problems []string `json:"problems"`
	// Comments are the comments a build report must answer first (TQ-49).
	Comments []ClaimComment `json:"comments"`
}

func (r *refusal) Error() string {
	s := fmt.Sprintf("hub refused (%d %s): %s", r.Status, r.Code, r.Reason)
	if len(r.Problems) > 0 {
		s += ": " + strings.Join(r.Problems, "; ")
	}
	return s
}

func (h *hub) do(ctx context.Context, path string, body any) (int, []byte, error) {
	return h.doWith(h.http, ctx, path, body)
}

// reportTimeout is the whole time one report call may take.
const reportTimeout = 15 * time.Minute

func (h *hub) doWith(c *http.Client, ctx context.Context, path string, body any) (int, []byte, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return 0, nil, err
	}
	return h.sendWith(c, ctx, http.MethodPost, path, bytes.NewReader(b))
}

// get calls a GET path of the worker API.
func (h *hub) get(ctx context.Context, path string) (int, []byte, error) {
	return h.send(ctx, http.MethodGet, path, nil)
}

func (h *hub) send(ctx context.Context, method, path string, body io.Reader) (int, []byte, error) {
	return h.sendWith(h.http, ctx, method, path, body)
}

func (h *hub) sendWith(c *http.Client, ctx context.Context, method, path string, body io.Reader) (int, []byte, error) {
	return h.sendAs(c, ctx, method, path, "application/json", body)
}

// sendAs is sendWith with the body's content type.
func (h *hub) sendAs(c *http.Client, ctx context.Context, method, path, ctype string, body io.Reader) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, h.base+"/api/worker"+path, body)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+h.token)
	if body != nil {
		req.Header.Set("Content-Type", ctype)
	}
	resp, err := c.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, nil, err
	}
	switch {
	case resp.StatusCode >= 500:
		return resp.StatusCode, out, fmt.Errorf("hub answered %d", resp.StatusCode)
	case resp.StatusCode >= 400:
		r := &refusal{Status: resp.StatusCode}
		json.Unmarshal(out, r)
		return resp.StatusCode, out, r
	}
	return resp.StatusCode, out, nil
}

// Claim is the hub's reply to a claim, as the worker uses it.
type Claim struct {
	Kind     string    `json:"kind"`
	TaskID   int64     `json:"task_id"`
	RunID    int64     `json:"run_id"`
	LeaseEnd time.Time `json:"lease_end"`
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
	} `json:"earlier_runs"`
	// Limits are the hub's limits for this worker; nil from an older hub.
	Limits  *limitsReply    `json:"limits"`
	Write   *WriteClaim     `json:"write"`
	Plan    *PlanClaim      `json:"plan"`
	Split   *BreakdownClaim `json:"split"`
	Check   *BreakdownClaim `json:"check"`
	Build   *BuildClaim     `json:"build"`
	Merge   *MergeClaim     `json:"merge"`
	Test    *TestClaim      `json:"test"`
	Triage  *TriageClaim    `json:"triage"`
	Fix     *FixClaim       `json:"fix"`
	Review  *ReviewClaim    `json:"review"`
	Release *ReleaseClaim   `json:"release"`

	// imgs says, per image ID, what became of each image of a write run
	// (see images.go). The prompt is built from it.
	imgs map[imageKey]imageFile
	// fbImgs is the same for the feedback's images, by feedback number.
	fbImgs map[imageKey]imageFile
}

// readBranch is the branch a run reads: for split and check the one the
// hub names (the epic branch after a send back), else the base branch.
func (c *Claim) readBranch() string {
	for _, bc := range []*BreakdownClaim{c.Split, c.Check} {
		if bc != nil && bc.StartFrom != "" {
			return bc.StartFrom
		}
	}
	if c.Project.BaseBranch == "" {
		return "main"
	}
	return c.Project.BaseBranch
}

// WriteClaim is the part of a write claim the prompt is built from.
type WriteClaim struct {
	SessionID    int64          `json:"session_id"`
	Messages     []ClaimMessage `json:"messages"`
	Requirements []struct {
		Number   int64  `json:"number"`
		Progress string `json:"progress"`
		Retired  bool   `json:"retired"`
		Versions []struct {
			Version  int    `json:"version"`
			State    string `json:"state"`
			Title    string `json:"title"`
			Text     string `json:"text"`
			Priority int    `json:"priority"`
			Tests    []Test `json:"tests"`
		} `json:"versions"`
	} `json:"requirements"`
}

// ClaimMessage is one message of a writing session in a write claim. A hub
// that sends no images, or no message ID, leaves those fields empty.
type ClaimMessage struct {
	ID     int64        `json:"id"`
	Author string       `json:"author"`
	Text   string       `json:"text"`
	At     string       `json:"at"`
	Images []ClaimImage `json:"images"`
	// Choice is set when the message offers images to pick from.
	Choice *ClaimChoice `json:"choice,omitempty"`
}

// ClaimChoice is a worker message's choice and what became of it.
type ClaimChoice struct {
	Question        string  `json:"question"`
	Images          []int64 `json:"images"`
	Answered        bool    `json:"answered"`
	Picked          []int64 `json:"picked"`
	AnswerMessageID int64   `json:"answer_message_id"`
}

// claimAsk is what the worker says with a claim (TQ-62): the kinds it
// can do now and, when it leaves some out, why and until when.
type claimAsk struct {
	Kinds  []string
	Reason string
	Until  time.Time
	// Capabilities, when not nil, are the worker's capabilities its boxes
	// have; the hub hands out no task that needs another (WK-37).
	Capabilities []string
	// Recipes are the projects this worker has a release recipe for (RL-7).
	Recipes []int64
	// Usage is the last read usage, when there is one.
	Usage *usageReport
}

// usageReport is the last read usage in whole percent, as the hub takes it.
type usageReport struct {
	Week     int       `json:"week"`
	FiveHour int       `json:"five_hour"`
	ReadAt   time.Time `json:"read_at"`
}

// usageReport builds the usage part from state/usage.json. It is nil when
// the file is missing or unreadable, or has no read time.
func (w *Worker) usageReport() *usageReport {
	var us usageState
	if ok, err := w.load(usageFile, &us); !ok || err != nil || us.Usage == nil || us.Usage.ReadAt.IsZero() {
		return nil
	}
	pc := func(f float64) int { return max(0, int(math.Round(f*100))) }
	return &usageReport{Week: pc(us.Usage.Week), FiveHour: pc(us.Usage.FiveHour), ReadAt: us.Usage.ReadAt.UTC().Truncate(time.Second)}
}

// claim waits up to wait seconds for work. It returns nil for "no task".
func (h *hub) claim(ctx context.Context, wait int, ask claimAsk) (*Claim, error) {
	body := map[string]any{"wait_seconds": wait, "kinds": ask.Kinds, "version": version.Version}
	if ask.Recipes != nil {
		body["recipes"] = ask.Recipes
	}
	if ask.Reason != "" {
		body["reason"] = ask.Reason
	}
	if !ask.Until.IsZero() {
		body["until"] = ask.Until.UTC().Format(time.RFC3339)
	}
	if ask.Usage != nil {
		body["usage"] = ask.Usage
	}
	if ask.Capabilities != nil {
		body["capabilities"] = ask.Capabilities
	}
	status, reply, err := h.do(ctx, "/claim", body)
	if err != nil || status == http.StatusNoContent {
		return nil, err
	}
	var c Claim
	if err := json.Unmarshal(reply, &c); err != nil {
		return nil, fmt.Errorf("read claim: %w", err)
	}
	return &c, nil
}

// renew extends the lease and returns its new end.
func (h *hub) renew(ctx context.Context, runID int64) (time.Time, error) {
	_, body, err := h.do(ctx, fmt.Sprintf("/runs/%d/renew", runID), struct{}{})
	if err != nil {
		return time.Time{}, err
	}
	var r struct {
		LeaseEnd time.Time `json:"lease_end"`
	}
	return r.LeaseEnd, json.Unmarshal(body, &r)
}

// report sends a saved report as it is.
func (h *hub) report(ctx context.Context, runID int64, rep json.RawMessage) error {
	_, _, err := h.doWith(h.long, ctx, fmt.Sprintf("/runs/%d/report", runID), rep)
	return err
}

// giveBack returns the task to the queue without a failed attempt
// (TQ-61). A zero time means no time is given.
func (h *hub) giveBack(ctx context.Context, runID int64, reason string, at time.Time) error {
	body := map[string]string{"reason": reason}
	if !at.IsZero() {
		body["available_at"] = at.UTC().Format(time.RFC3339)
	}
	_, _, err := h.do(ctx, fmt.Sprintf("/runs/%d/give-back", runID), body)
	return err
}
