package plan

import (
	"fmt"
	"sync"
	"time"
	_ "time/tzdata" // Small servers have no time zone list of their own.

	"thebackup/internal/refuse"
)

// Zero values preserve the daily UTC schedule. Hours repeat within a
// selected day. Monthly runs clamp to the final day of shorter months.
type Calendar struct {
	Zone       string
	EveryHours int
	Weekdays   uint8
	MonthDay   int
}

// zones keeps every zone in use. The queue looks at all schedules again after
// each job, and reading a zone takes longer than everything else in that look.
var zones sync.Map

type zone struct {
	place *time.Location
	read  time.Time
}

func (c Calendar) Location() (*time.Location, error) {
	if c.Zone == "Local" || len(c.Zone) > 100 {
		return nil, refuse.Invalid
	}
	// Countries change their clocks. A service that runs for months reads an
	// updated list within the hour.
	if known, ok := zones.Load(c.Zone); ok && time.Since(known.(zone).read) < time.Hour {
		return known.(zone).place, nil
	}
	place, err := time.LoadLocation(c.Zone)
	if err == nil {
		zones.Store(c.Zone, zone{place, time.Now()})
	}
	return place, err
}

func (c Calendar) Valid() bool {
	if c.Weekdays > 127 || c.MonthDay < 0 || c.MonthDay > 31 || c.MonthDay != 0 && c.Weekdays != 0 {
		return false
	}
	switch c.EveryHours {
	case 0, 1, 2, 3, 4, 6, 8, 12:
	default:
		return false
	}
	_, err := c.Location()
	return err == nil
}

// Slot is the newest run time of the present day, or empty before the first.
func (c Calendar) Slot(now time.Time, clock string) string {
	start, err := time.Parse("15:04", clock)
	if err != nil {
		return ""
	}
	loc, err := c.Location()
	if err != nil {
		return ""
	}
	now = now.In(loc)
	if c.Weekdays != 0 && c.Weekdays&(1<<now.Weekday()) == 0 {
		return ""
	}
	if c.MonthDay != 0 {
		last := time.Date(now.Year(), now.Month()+1, 0, 12, 0, 0, 0, loc).Day()
		if now.Day() != min(last, c.MonthDay) {
			return ""
		}
	}
	at := 60*start.Hour() + start.Minute()
	elapsed := 60*now.Hour() + now.Minute() - at
	if elapsed < 0 {
		return ""
	}
	if c.EveryHours > 0 {
		period := 60 * c.EveryHours
		at += elapsed / period * period
	}
	// A repeated hour on a daylight-saving transition has one wall-clock slot.
	return fmt.Sprintf("%sT%02d:%02d", now.Format(time.DateOnly), at/60, at%60)
}

// Ahead tells that a run time lies in the future. The hour that comes twice in
// autumn does not count, so it has to be some hours away.
func (c Calendar) Ahead(slot string, now time.Time) bool {
	loc, err := c.Location()
	return err == nil && slot > now.Add(3*time.Hour).In(loc).Format("2006-01-02T15:04")
}

// Missed is the newest run time after seen on the days before the present one.
// It finds what a server that was off over midnight, or for days, left out.
func (c Calendar) Missed(seen, now time.Time, clock string) string {
	loc, err := c.Location()
	if err != nil || seen.IsZero() {
		return ""
	}
	seen, now = seen.In(loc), now.In(loc)
	for back := 1; back <= 366; back++ {
		evening := time.Date(now.Year(), now.Month(), now.Day()-back, 23, 59, 59, 0, loc)
		if evening.Before(seen) {
			return ""
		}
		if slot := c.Slot(evening, clock); slot != "" {
			if slot < seen.Format("2006-01-02T15:04") {
				return ""
			}
			return slot
		}
	}
	return ""
}
