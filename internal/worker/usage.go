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
// usage read. AI tasks other than write may run up to ahead (a share, as
// the caps) ahead of the weekly pace; the caps always apply. When the
// task may not start, it says until when and why (WK-18, WK-19).
func gate(kind string, u *Usage, cap5h, capWeek, ahead float64, now time.Time) (time.Time, string) {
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
	used := weekUsed(u, now)
	if used >= capWeek {
		return u.WeekReset, fmt.Sprintf("Claude weekly usage is %s, at or over the cap of %s", pct(used), pct(capWeek))
	}
	if kind != "write" && used > 0 {
		start := u.WeekReset.Add(-week)
		pace := capWeek * float64(now.Sub(start)) / float64(week)
		if used >= pace+ahead {
			// The pace plus the slack reaches the use at start +
			// (used-ahead)/cap of the week.
			at := start.Add(time.Duration((used - ahead) / capWeek * float64(week)))
			return at, fmt.Sprintf("Claude weekly usage is %s, more than %s ahead of the weekly pace of %s", pct(used), points(ahead), pct(pace))
		}
	}
	return time.Time{}, ""
}

// weekUsed is the weekly use now: zero once the week has reset.
func weekUsed(u *Usage, now time.Time) float64 {
	if !now.Before(u.WeekReset) {
		return 0
	}
	return u.Week
}

// standing says why the worker no longer holds back, for the log.
func standing(u *Usage, capWeek, ahead float64, now time.Time) string {
	if u == nil {
		return "Claude's usage is not known yet"
	}
	if !now.Before(u.WeekReset) {
		return "Claude's weekly usage has reset"
	}
	pace := capWeek * float64(now.Sub(u.WeekReset.Add(-week))) / float64(week)
	return fmt.Sprintf("Claude weekly usage is %s, within %s of the weekly pace of %s", pct(u.Week), points(ahead), pct(pace))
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

// points writes a difference of shares as percentage points.
func points(f float64) string { return fmt.Sprintf("%.0f points", f*100) }
