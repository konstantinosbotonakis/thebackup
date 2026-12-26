package service

import (
	"testing"
	"time"
)

// A clock that is wrong at boot must not make backups look old enough to go.
func TestClockJump(t *testing.T) {
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	var c clockWatch
	c.opened(time.Time{}, now)
	if !c.steady(now, time.Minute) || !c.steady(now.Add(5*time.Minute), 6*time.Minute) {
		t.Fatal("an ordinary clock is doubted")
	}
	year := now.AddDate(1, 0, 0)
	if c.steady(year, 11*time.Minute) || c.steady(year.Add(50*time.Minute), 61*time.Minute) {
		t.Fatal("a clock that jumped a year ahead is trusted at once")
	}
	if c.steady(now.Add(61*time.Minute), 62*time.Minute) {
		t.Fatal("the correction starts the hour again")
	}
	if !c.steady(now.Add(122*time.Minute), 123*time.Minute) {
		t.Fatal("the doubt does not end")
	}
	for seen, trusted := range map[time.Time]bool{now.Add(-time.Hour): true, now.AddDate(0, 0, -3): false, now.AddDate(0, 0, 3): false} {
		var c clockWatch
		c.opened(seen, now)
		if c.steady(now, time.Second) != trusted || !c.steady(now.Add(time.Hour), time.Hour+time.Second) {
			t.Fatal("start after", seen)
		}
	}
}
