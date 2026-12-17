package web

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/aros-utveckling/factory-hub/internal/store"
)

// The worker API. Workers call it with "Authorization: Bearer <token>";
// browser cookies are ignored here, and a token gives no access to the UI
// (TQ-8). The server never calls a worker (TQ-25).

const ctxKeyWorker ctxKey = iota + 100

func workerFromContext(ctx context.Context) store.Worker {
	w, _ := ctx.Value(ctxKeyWorker).(store.Worker)
	return w
}

// apiError is the body of every refused worker request.
type apiError struct {
	Error    string   `json:"error"`
	Reason   string   `json:"reason"`
	Problems []string `json:"problems,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// requireWorker refuses a request without a valid, current token (TQ-7).
func (s *Server) requireWorker(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok {
			writeJSON(w, http.StatusUnauthorized, apiError{Error: "bad_token", Reason: "missing bearer token"})
			return
		}
		wk, err := s.store.WorkerByToken(strings.TrimSpace(token))
		if err == store.ErrNotFound {
			writeJSON(w, http.StatusUnauthorized, apiError{Error: "bad_token", Reason: "unknown, replaced or revoked token"})
			return
		}
		if err != nil {
			serverError(w, err)
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), ctxKeyWorker, wk)))
	}
}

type meResponse struct {
	ID           int64    `json:"id"`
	Name         string   `json:"name"`
	Capabilities []string `json:"capabilities"`
	ProjectIDs   []int64  `json:"project_ids"`
}

// handleAPIMe tells a worker who it is. It changes nothing.
func (s *Server) handleAPIMe(w http.ResponseWriter, r *http.Request) {
	wk := workerFromContext(r.Context())
	writeJSON(w, http.StatusOK, meResponse{ID: wk.ID, Name: wk.Name, Capabilities: nonNil(wk.Capabilities), ProjectIDs: nonNil(wk.ProjectIDs)})
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
