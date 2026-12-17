// Package fakeworker plays a worker in tests. It talks to the server only
// through the public worker API over HTTP, as a separate worker program
// would, and never calls Claude. Its types are its own, written from the
// worker API doc, not shared with the server.
package fakeworker

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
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
			ID     int64  `json:"id"`
			Author string `json:"author"`
			Text   string `json:"text"`
		} `json:"messages"`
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
	} `json:"write"`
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
}

// Report is a success or failure report.
type Report struct {
	Outcome string  `json:"outcome"`
	Summary string  `json:"summary"`
	Commit  string  `json:"commit,omitempty"`
	Reply   string  `json:"reply,omitempty"`
	Drafts  []Draft `json:"drafts,omitempty"`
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
