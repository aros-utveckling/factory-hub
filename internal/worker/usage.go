package worker

import (
	"fmt"
	"time"
)

const week = 7 * 24 * time.Hour

// unknownUsagePause is how long the worker waits when usage could not be
// read (WK-20), when extra usage is on, and when a limit gave no reset.
const unknownUsagePause = time.Hour

// unsafePause is how long the worker waits after the run check stopped
// Claude, so a human can fix the setup before the next task.
const unsafePause = time.Hour

// gate says whether an AI task of this kind may start now, given the last
// usage read. When it may not, it says until when and why (WK-18, WK-19).
func gate(kind string, u *Usage, cap5h, capWeek float64, now time.Time) (time.Time, string) {
	if u == nil {
		return time.Time{}, ""
	}
	if u.Status == "rejected" && now.Before(u.ResetsAt) {
		return u.ResetsAt, "Claude usage limit reached"
	}
	five := u.FiveHour
	if !now.Before(u.FiveReset) {
		five = 0
	}
	if five >= cap5h {
		return u.FiveReset, fmt.Sprintf("Claude 5-hour usage is %s, at or over the cap of %s", pct(five), pct(cap5h))
	}
	used := u.Week
	if !now.Before(u.WeekReset) {
		used = 0
	}
	if used >= capWeek {
		return u.WeekReset, fmt.Sprintf("Claude weekly usage is %s, at or over the cap of %s", pct(used), pct(capWeek))
	}
	if kind != "write" && used > 0 && now.Before(u.WeekReset) {
		start := u.WeekReset.Add(-week)
		pace := capWeek * float64(now.Sub(start)) / float64(week)
		if used >= pace {
			// The pace reaches the use at start + used/cap of the week.
			at := start.Add(time.Duration(used / capWeek * float64(week)))
			return at, fmt.Sprintf("Claude weekly usage is %s, ahead of the weekly pace of %s", pct(used), pct(pace))
		}
	}
	return time.Time{}, ""
}

// limitReset is when a limit that stopped Claude ends: the reset Claude
// gave, else that of the fuller window. Zero when unknown.
func limitReset(u *Usage, now time.Time) time.Time {
	if u == nil {
		return time.Time{}
	}
	if u.ResetsAt.After(now) {
		return u.ResetsAt
	}
	first, second := u.FiveReset, u.WeekReset
	if u.Week > u.FiveHour {
		first, second = second, first
	}
	for _, t := range []time.Time{first, second} {
		if t.After(now) {
			return t
		}
	}
	return time.Time{}
}

func pct(f float64) string { return fmt.Sprintf("%.0f%%", f*100) }
