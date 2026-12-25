package plan

import (
	"fmt"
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

func (c Calendar) Location() (*time.Location, error) {
	if c.Zone == "Local" || len(c.Zone) > 100 {
		return nil, refuse.Invalid
	}
	return time.LoadLocation(c.Zone)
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
