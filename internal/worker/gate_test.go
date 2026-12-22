package worker

import (
	"testing"
	"time"
)

// TestC14_WeeklyPace checks the pace rule for an AI task other than
// write, with the default slack of 25 points ahead of the pace.
func TestC14_WeeklyPace(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	const ahead = 0.25
	// Half the week has passed: the pace is 45%, and plan may run to 70%.
	halfWeek := &Usage{FiveHour: 0.1, Week: 0.5, FiveReset: now.Add(time.Hour), WeekReset: now.Add(84 * time.Hour)}
	for _, kind := range []string{"write", "plan"} {
		if until, why, _ := gate(kind, halfWeek, Limits{PaceAhead: ahead, CapWeek: 0.9, Cap5h: 0.9}, now); !until.IsZero() {
			t.Fatalf("%s at 50%% was held back: %s", kind, why)
		}
	}

	past := *halfWeek
	past.Week = 0.75
	if until, _, _ := gate("write", &past, Limits{PaceAhead: ahead, CapWeek: 0.9, Cap5h: 0.9}, now); !until.IsZero() {
		t.Fatal("write was stopped by the weekly pace")
	}
	until, why, _ := gate("plan", &past, Limits{PaceAhead: ahead, CapWeek: 0.9, Cap5h: 0.9}, now)
	if until.IsZero() {
		t.Fatal("plan started more than 25 points ahead of the weekly pace")
	}
	// The pace plus 25 points reaches 75% when 5/9 of the week has passed.
	if want := past.WeekReset.Add(-week).Add(week * 5 / 9); until.Sub(want).Abs() > time.Second {
		t.Fatalf("plan may start at %s, want %s (%s)", until, want, why)
	}
	if want := "Claude weekly usage is 75%, more than 25 points ahead of the weekly pace of 45%"; why != want {
		t.Fatalf("reason %q, want %q", why, want)
	}

	// With no slack, the old rule holds: 50% at half the week is too much.
	if until, _, _ := gate("plan", halfWeek, Limits{PaceAhead: 0, CapWeek: 0.9, Cap5h: 0.9}, now); until.IsZero() {
		t.Fatal("with no slack, plan started ahead of the weekly pace")
	}

	// Early in the week the slack lets plan work go first.
	early := &Usage{FiveHour: 0.1, Week: 0.2, FiveReset: now.Add(time.Hour), WeekReset: now.Add(week - time.Hour)}
	if until, why, _ := gate("plan", early, Limits{PaceAhead: ahead, CapWeek: 0.9, Cap5h: 0.9}, now); !until.IsZero() {
		t.Fatalf("plan at 20%% in the first hour was held back: %s", why)
	}

	// The caps still apply, however large the slack.
	over := *halfWeek
	over.Week = 0.91
	for _, kind := range []string{"write", "plan"} {
		if until, _, _ := gate(kind, &over, Limits{PaceAhead: 1, CapWeek: 0.9, Cap5h: 0.9}, now); !until.Equal(over.WeekReset) {
			t.Fatalf("%s at 91%% weekly: may start at %s, want the reset %s", kind, until, over.WeekReset)
		}
	}

	five := *halfWeek
	five.FiveHour = 0.95
	for _, kind := range []string{"write", "plan"} {
		if until, _, _ := gate(kind, &five, Limits{PaceAhead: 1, CapWeek: 0.9, Cap5h: 0.9}, now); !until.Equal(five.FiveReset) {
			t.Fatalf("%s started over the 5-hour cap", kind)
		}
	}
	if until, _, _ := gate("write", &five, Limits{PaceAhead: ahead, CapWeek: 0.9, Cap5h: 0.9}, five.FiveReset); !until.IsZero() {
		t.Fatal("a 5-hour window that has reset still counts")
	}
}
