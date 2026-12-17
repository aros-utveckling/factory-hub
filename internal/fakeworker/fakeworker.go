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
