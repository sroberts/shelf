package brief

import (
	"context"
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

// Run builds a brief every day at hour:minute until ctx ends. report gets
// each run's outcome; Build itself never builds a day twice.
func (b *Builder) Run(ctx context.Context, hour, minute int, report func(*Result, error)) {
	if DueAtStart(b.now(), hour, minute, b.loc()) {
		report(b.Build(ctx))
	}
	for {
		wait := time.Until(NextRun(b.now(), hour, minute, b.loc()))
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		report(b.Build(ctx))
	}
}
