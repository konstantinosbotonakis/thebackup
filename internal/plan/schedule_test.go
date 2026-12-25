package plan

import (
	"testing"
	"time"

	"thebackup/internal/testkit"
)

func TestBackupCalendar(t *testing.T) {
	for _, c := range []Calendar{{Zone: "Unknown/Zone"}, {EveryHours: 11}, {MonthDay: 32}, {MonthDay: 1, Weekdays: 1}, {Weekdays: 128}} {
		if c.Valid() {
			t.Fatal("invalid schedule", c)
		}
	}
	for _, tc := range []struct {
		rule             Calendar
		now, clock, want string
	}{
		{Calendar{}, "2026-01-03T02:59:00Z", "03:00", ""},
		{Calendar{MonthDay: 31}, "2028-02-29T04:00:00Z", "02:00", "2028-02-29T02:00"},
		{Calendar{MonthDay: 31}, "2028-02-28T04:00:00Z", "02:00", ""},
		{Calendar{Weekdays: 2}, "2026-01-05T05:30:00Z", "04:00", "2026-01-05T04:00"},
		{Calendar{Weekdays: 2}, "2026-01-06T05:30:00Z", "04:00", ""},
		{Calendar{EveryHours: 4}, "2026-01-06T18:44:00Z", "01:30", "2026-01-06T17:30"},
		{Calendar{Zone: "Europe/Athens"}, "2026-10-25T00:45:00Z", "03:30", "2026-10-25T03:30"},
		{Calendar{Zone: "Europe/Athens"}, "2026-10-25T01:45:00Z", "03:30", "2026-10-25T03:30"},
		{Calendar{Zone: "Europe/Athens"}, "2026-03-29T01:01:00Z", "03:30", "2026-03-29T03:30"},
	} {
		now, err := time.Parse(time.RFC3339, tc.now)
		testkit.Must(t, err)
		if !tc.rule.Valid() || tc.rule.Slot(now, tc.clock) != tc.want {
			t.Fatalf("invalid slot for %+v", tc)
		}
	}
}
