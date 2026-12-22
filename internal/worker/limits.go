package worker

import (
	"context"
	"encoding/json"
	"net/http"
	"time"
)

// Limits are the usage limits the hub sets for this worker, as shares from
// 0 to 1 (the form gate uses). They are never read from local settings.
type Limits struct {
	PaceAhead float64 // how far AI tasks may run ahead of the weekly pace
	CapWeek   float64 // share of the weekly limit
	Cap5h     float64 // share of the 5-hour limit
}

// DefaultLimits are used until the hub gives limits, and for any value an
// older hub leaves out: 25 points, 90% and 90%.
var DefaultLimits = Limits{PaceAhead: 0.25, CapWeek: 0.9, Cap5h: 0.9}

// limitsTimeout is how long a call for the limits may take.
const limitsTimeout = 10 * time.Second

// limitsReply is the hub's "limits" object, in whole points and percent.
// A missing field is nil.
type limitsReply struct {
	PaceAhead *float64 `json:"pace_ahead"`
	CapWeek   *float64 `json:"cap_week"`
	Cap5h     *float64 `json:"cap_5h"`
}

// limits turns a reply into limits; nil and missing fields give defaults.
func (r *limitsReply) limits() Limits {
	l := DefaultLimits
	if r == nil {
		return l
	}
	if r.PaceAhead != nil {
		l.PaceAhead = *r.PaceAhead / 100
	}
	if r.CapWeek != nil {
		l.CapWeek = *r.CapWeek / 100
	}
	if r.Cap5h != nil {
		l.Cap5h = *r.Cap5h / 100
	}
	return l
}

// me asks the hub for this worker's limits (GET /api/worker/me).
func (h *hub) me(ctx context.Context) (Limits, error) {
	ctx, cancel := context.WithTimeout(ctx, limitsTimeout)
	defer cancel()
	status, body, err := h.get(ctx, "/me")
	if err != nil {
		return Limits{}, err
	}
	var r struct {
		Limits *limitsReply `json:"limits"`
	}
	if status == http.StatusOK {
		if err := json.Unmarshal(body, &r); err != nil {
			return Limits{}, err
		}
	}
	return r.Limits.limits(), nil
}

// fetchLimits asks the hub for the limits and keeps them.
func (w *Worker) fetchLimits(ctx context.Context) error {
	l, err := w.hub.me(ctx)
	if err != nil {
		return err
	}
	w.limits = l
	return nil
}

// takeLimits keeps the limits of a claim reply; a claim without them
// keeps what the last call gave.
func (w *Worker) takeLimits(c *Claim) {
	if c != nil && c.Limits != nil {
		w.limits = c.Limits.limits()
	}
}
