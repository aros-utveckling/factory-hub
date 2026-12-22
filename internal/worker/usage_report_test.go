package worker_test

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/worker"
)

var holdsRow = regexp.MustCompile(`<dt>Holds back</dt><dd>(.*?)</dd>`)
var usageRowRe = regexp.MustCompile(`<dt>Usage</dt><dd>(.*?)</dd>`)

func (e *env) holdsBack() string {
	if m := holdsRow.FindStringSubmatch(e.workerPage()); m != nil {
		return m[1]
	}
	return ""
}

func (e *env) hasTime(row string, at time.Time) bool {
	return strings.Contains(row, at.UTC().Format("2006-01-02 15:04 MST")) || strings.Contains(row, at.In(time.FixedZone("CET", 3600)).Format("2006-01-02 15:04 MST"))
}

func TestWorkerReportsUsageToThePage(t *testing.T) {
	e := newEnv(t)
	if m := usageRowRe.FindStringSubmatch(e.workerPage()); m == nil || !strings.Contains(m[1], "not yet known") {
		t.Fatalf("before: %v", m)
	}
	u := e.halfWeek(0.17, 0.42)
	e.script(run{Usage: u, Output: answer("One.")})
	e.start(e.config())
	e.send("First.")
	e.waitFor("the first reply", 5*time.Second, func() bool { return len(e.replies()) == 1 })
	e.waitFor("usage on the page", 5*time.Second, func() bool {
		m := usageRowRe.FindStringSubmatch(e.workerPage())
		return m != nil && strings.Contains(m[1], "42% weekly") && strings.Contains(m[1], "17% for 5 hours")
	})
}

func TestT50HeldBack5h(t *testing.T) {
	t.Run("T50: held back by the 5-hour cap", func(t *testing.T) {
		e := newEnv(t)
		now := e.clk.Now()
		u := e.halfWeek(0.75, 0.2)
		u.FiveReset = now.Add(2 * time.Hour).Unix()
		e.script(run{Usage: u, Output: answer("One.")})
		e.mustSetLimits("", "", "70")
		e.start(e.config())
		e.firstWrite()
		e.waitFor("the 5-hour cap on the page", 5*time.Second, func() bool { return strings.Contains(e.holdsBack(), "5-hour cap") })
		if row := e.holdsBack(); !e.hasTime(row, time.Unix(u.FiveReset, 0)) {
			t.Fatalf("row %q lacks the reset time", row)
		}
	})
}

func TestT51HeldByPaceThenNot(t *testing.T) {
	t.Run("T51: held back by the pace, then no longer", func(t *testing.T) {
		e := newEnv(t)
		u := e.halfWeek(0.1, 0.60)
		e.script(run{Usage: u, Output: answer("One.")})
		e.mustSetLimits("5", "", "")
		e.start(e.config())
		e.firstWrite()
		e.waitFor("the pace on the page", 5*time.Second, func() bool { return strings.Contains(e.holdsBack(), "weekly pace") })
		start := time.Unix(u.WeekReset, 0).Add(-7 * 24 * time.Hour)
		at := start.Add(time.Duration(0.55 / 0.9 * float64(7*24*time.Hour)))
		if row := e.holdsBack(); !e.hasTime(row, at) {
			t.Fatalf("row %q lacks the catch-up time %v", row, at)
		}
		e.mustSetLimits("25", "", "")
		e.advanceUntil("no reason on the page", 5*time.Second, 55*time.Second, func() bool { return e.holdsBack() == "" })
	})
}

// A paused worker that may not merge and has no recipes makes no claim,
// yet its limit requests tell the hub why it holds back.
func TestPausedWorkerReportsCauseThroughMe(t *testing.T) {
	e := newEnv(t)
	e.mustSetLimits("", "", "70")
	now := e.clk.Now()
	os.MkdirAll(filepath.Join(e.dir, "state"), 0o700)
	us := fmt.Sprintf(`{"usage":{"five_hour":0.8,"week":0.2,"five_reset":%q,"week_reset":%q,"status":"allowed","read_at":%q}}`,
		now.Add(3*time.Hour).Format(time.RFC3339), now.Add(80*time.Hour).Format(time.RFC3339), now.Format(time.RFC3339))
	if err := os.WriteFile(filepath.Join(e.dir, "state", "usage.json"), []byte(us), 0o600); err != nil {
		t.Fatal(err)
	}
	until := e.clk.Now().Add(3 * time.Hour)
	e.pauseShown(until, "Claude 5-hour usage is 80%, at or over the 5-hour cap of 70%")
	e.start(e.config())
	e.advanceUntil("the cause on the page", 5*time.Second, 55*time.Second, func() bool {
		return strings.Contains(e.holdsBack(), "5-hour cap of 70%")
	})
}

// An older hub knows none of the new fields.
func TestWorkerWorksWithAnOlderHub(t *testing.T) {
	e := newEnv(t)
	e.script(run{Usage: e.halfWeek(0.1, 0.2), Output: answer("One.")})
	var bad []string
	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.URL.RawQuery != "" || strings.Contains(string(b), `"usage"`) {
			// an older hub ignores them; drop them before the real hub
			r.URL.RawQuery = ""
			b = []byte(regexp.MustCompile(`,?"usage":\{[^}]*\}`).ReplaceAllString(string(b), ""))
		}
		req, _ := http.NewRequest(r.Method, e.url()+r.URL.RequestURI(), strings.NewReader(string(b)))
		req.Header = r.Header.Clone()
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			bad = append(bad, err.Error())
			w.WriteHeader(502)
			return
		}
		defer resp.Body.Close()
		for k, v := range resp.Header {
			w.Header()[k] = v
		}
		w.WriteHeader(resp.StatusCode)
		io.Copy(w, resp.Body)
	}))
	defer old.Close()
	e.start(e.config(worker.EnvHubURL, old.URL))
	e.send("First.")
	e.waitFor("the first reply", 5*time.Second, func() bool { return len(e.replies()) == 1 })
	if len(bad) > 0 {
		t.Fatal(bad)
	}
}

func TestNoUsageSentWhenNoneSaved(t *testing.T) {
	e := newEnv(t)
	var seen []string
	spy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		seen = append(seen, r.URL.RawQuery+string(b))
		req, _ := http.NewRequest(r.Method, e.url()+r.URL.RequestURI(), strings.NewReader(string(b)))
		req.Header = r.Header.Clone()
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			w.WriteHeader(502)
			return
		}
		defer resp.Body.Close()
		w.WriteHeader(resp.StatusCode)
		io.Copy(w, resp.Body)
	}))
	defer spy.Close()
	os.MkdirAll(filepath.Join(e.dir, "state"), 0o700)
	os.WriteFile(filepath.Join(e.dir, "state", "usage.json"), []byte(`{"usage":{"week":0.5,"five_hour":0.5}}`), 0o600)
	e.start(e.config(worker.EnvHubURL, spy.URL))
	e.waitFor("some calls", 5*time.Second, func() bool { return len(seen) >= 2 })
	for _, s := range seen {
		if strings.Contains(s, "usage") {
			t.Fatalf("usage sent: %s", s)
		}
	}
	if m := usageRowRe.FindStringSubmatch(e.workerPage()); m == nil || !strings.Contains(m[1], "not yet known") {
		t.Fatalf("page: %v", m)
	}
}
