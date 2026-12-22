package worker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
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
func (h *hub) me(ctx context.Context, u *usageReport, reason string, until time.Time) (Limits, error) {
	ctx, cancel := context.WithTimeout(ctx, limitsTimeout)
	defer cancel()
	status, body, err := h.get(ctx, "/me"+meQuery(u, reason, until))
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

// meQuery is the optional usage and hold reason of a limit request.
func meQuery(u *usageReport, reason string, until time.Time) string {
	q := url.Values{}
	if u != nil {
		q.Set("usage_week", strconv.Itoa(u.Week))
		q.Set("usage_5h", strconv.Itoa(u.FiveHour))
		q.Set("usage_read_at", u.ReadAt.UTC().Format(time.RFC3339))
	}
	if reason != "" && !until.IsZero() {
		q.Set("reason", reason)
		q.Set("until", until.UTC().Format(time.RFC3339))
	}
	if len(q) == 0 {
		return ""
	}
	return "?" + q.Encode()
}

// fetchLimits asks the hub for the limits and keeps them. It reports the
// last read usage, and in a shown pause that still runs, why and until
// when. Otherwise the claim that follows says whether the worker holds
// back. It loads the pause without the logging of paused().
func (w *Worker) fetchLimits(ctx context.Context) error {
	var reason string
	var until time.Time
	var pz pause
	if ok, err := w.load(pauseFile, &pz); ok && err == nil && pz.Shown && w.clk.Now().Before(pz.Until) {
		reason, until = pz.Reason, pz.Until
	}
	l, err := w.hub.me(ctx, w.usageReport(), reason, until)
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
