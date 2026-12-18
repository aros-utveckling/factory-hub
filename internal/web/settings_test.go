package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// A61: a task that changed state at 18:30 UTC in December shows 19:30 in
// the default time zone, then 18:30 once the human sets UTC, both without
// fractions of a second.
func TestA61_TimesInTheTimeZone(t *testing.T) {
	s := newPlanSetup(t, 0)
	s.clk.Advance(time.Date(2026, 12, 18, 18, 30, 0, 0, time.UTC).Sub(s.clk.Now()))
	n := s.approve("Saving")
	s.startPlan(n)
	tasks, err := s.st.Tasks(s.pid)
	if err != nil || len(tasks) == 0 {
		t.Fatal(err)
	}
	task := tasks[len(tasks)-1]
	page := s.get("/tasks/" + itoa(task.ID)).Body.String()
	if !strings.Contains(page, "2026-12-18 19:30 CET") || strings.Contains(page, "18:30:00") {
		t.Fatalf("task page does not show 19:30 CET")
	}
	if w := s.post("/settings", url.Values{"lease_minutes": {"15"}, "attempt_limit": {"3"}, "idle_minutes": {"30"}, "time_zone": {"Mars/Olympus"}}); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("unknown time zone = %d", w.Code)
	}
	s.mustPost("/settings", url.Values{"lease_minutes": {"15"}, "attempt_limit": {"3"}, "idle_minutes": {"30"}, "time_zone": {"UTC"}})
	page = s.get("/tasks/" + itoa(task.ID)).Body.String()
	if !strings.Contains(page, "2026-12-18 18:30 UTC") || strings.Contains(page, ".000") {
		t.Fatalf("task page does not show 18:30 UTC without fractions")
	}
	if !strings.Contains(s.get("/settings").Body.String(), `value="UTC"`) {
		t.Fatal("settings page does not show the time zone")
	}
}
