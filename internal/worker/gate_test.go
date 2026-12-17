package worker

import (
	"testing"
	"time"
)

// TestC14_WeeklyPace checks the pace rule for an AI task other than
// write. The hub has no such task yet, so it tests the rule directly.
func TestC14_WeeklyPace(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	halfWeek := &Usage{FiveHour: 0.1, Week: 0.5, FiveReset: now.Add(time.Hour), WeekReset: now.Add(84 * time.Hour)}
	if until, _ := gate("write", halfWeek, 0.9, 0.9, now); !until.IsZero() {
		t.Fatal("write was stopped by the weekly pace")
	}
	until, why := gate("plan", halfWeek, 0.9, 0.9, now)
	if until.IsZero() {
		t.Fatal("plan started ahead of the weekly pace")
	}
	// The pace reaches 50% when 5/9 of the week has passed.
	if want := halfWeek.WeekReset.Add(-week).Add(week * 5 / 9); until.Sub(want).Abs() > time.Second {
		t.Fatalf("plan may start at %s, want %s (%s)", until, want, why)
	}

	over := *halfWeek
	over.Week = 0.91
	for _, kind := range []string{"write", "plan"} {
		if until, _ := gate(kind, &over, 0.9, 0.9, now); !until.Equal(over.WeekReset) {
			t.Fatalf("%s at 91%% weekly: may start at %s, want the reset %s", kind, until, over.WeekReset)
		}
	}

	five := *halfWeek
	five.FiveHour = 0.95
	if until, _ := gate("write", &five, 0.9, 0.9, now); !until.Equal(five.FiveReset) {
		t.Fatal("write started over the 5-hour cap")
	}
	if until, _ := gate("write", &five, 0.9, 0.9, five.FiveReset); !until.IsZero() {
		t.Fatal("a 5-hour window that has reset still counts")
	}
}
