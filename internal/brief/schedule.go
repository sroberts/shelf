package brief

import (
	"fmt"
	"time"
)

// CatchUp is how late a brief may still be built for today when shelf
// starts after its time: a restart at 06:10 still makes the 05:30 brief, one
// in the evening does not.
const CatchUp = 4 * time.Hour

// NextRun is the first hour:minute in loc strictly after now. Built from the
// calendar date, so a DST change moves it with the wall clock.
func NextRun(now time.Time, hour, minute int, loc *time.Location) time.Time {
	local := now.In(loc)
	at := time.Date(local.Year(), local.Month(), local.Day(), hour, minute, 0, 0, loc)
	if !at.After(now) {
		at = time.Date(local.Year(), local.Month(), local.Day()+1, hour, minute, 0, 0, loc)
	}
	return at
}

// DueAtStart reports whether today's brief time has passed, recently enough
// to build it now (see CatchUp).
func DueAtStart(now time.Time, hour, minute int, loc *time.Location) bool {
	local := now.In(loc)
	at := time.Date(local.Year(), local.Month(), local.Day(), hour, minute, 0, 0, loc)
	return !at.After(now) && now.Sub(at) <= CatchUp
}

// Schedule decides when the daily brief is due while its settings may change
// under it. The zero value is ready to use.
type Schedule struct {
	started bool
	clock   string // the settings next was worked out from; "" when off
	next    time.Time
}

// Due reports whether to build a brief now, given the settings as they stand.
// Call it regularly; it answers true once per brief time.
//
// The catch-up applies only to the first call. Moving the time to one already
// past today means tomorrow: someone tidying settings at noon has not asked
// for a brief at noon.
func (s *Schedule) Due(now time.Time, hour, minute int, loc *time.Location, on bool) bool {
	clock := ""
	if on {
		clock = fmt.Sprintf("%02d:%02d %s", hour, minute, loc)
	}
	first, changed := !s.started, clock != s.clock
	s.started, s.clock = true, clock
	if !on {
		return false
	}
	if first || changed {
		s.next = NextRun(now, hour, minute, loc)
		return first && DueAtStart(now, hour, minute, loc)
	}
	if now.Before(s.next) {
		return false
	}
	s.next = NextRun(now, hour, minute, loc)
	return true
}
