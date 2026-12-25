package plan

import (
	"os"
	"strings"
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

// Every minute around both changes of the clock in Greece. Each run time
// happens once, also the one in the hour that is left out or repeated.
func TestClockChanges(t *testing.T) {
	athens := func(hours int) Calendar { return Calendar{Zone: "Europe/Athens", EveryHours: hours} }
	for _, tc := range []struct {
		name, from, clock string
		rule              Calendar
		runs              int
	}{
		{"spring, left out hour", "2026-03-28T22:00:00Z", "03:30", athens(0), 1},
		{"spring, before", "2026-03-28T22:00:00Z", "02:59", athens(0), 1},
		{"spring, hourly", "2026-03-28T22:00:00Z", "00:00", athens(1), 23},
		{"spring, twice a day", "2026-03-28T22:00:00Z", "03:00", athens(12), 2},
		{"autumn, repeated hour", "2026-10-24T21:00:00Z", "03:30", athens(0), 1},
		{"autumn, hourly", "2026-10-24T21:00:00Z", "00:00", athens(1), 24},
		{"autumn, weekly", "2026-10-24T21:00:00Z", "03:15", Calendar{Zone: "Europe/Athens", Weekdays: 1}, 1},
	} {
		start, err := time.Parse(time.RFC3339, tc.from)
		testkit.Must(t, err)
		loc, err := tc.rule.Location()
		testkit.Must(t, err)
		runs, last := 0, ""
		for now := start; now.In(loc).Day() == start.In(loc).Day(); now = now.Add(time.Minute) {
			if slot := tc.rule.Slot(now, tc.clock); slot > last {
				runs, last = runs+1, slot
			}
		}
		if runs != tc.runs {
			t.Errorf("%s: %d runs instead of %d", tc.name, runs, tc.runs)
		}
	}
}

func TestMonthEnds(t *testing.T) {
	for _, rule := range []Calendar{{MonthDay: 31, Zone: "Europe/Athens"}, {MonthDay: 30}, {MonthDay: 29}, {MonthDay: 1}} {
		runs := map[string]int{}
		for now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC); now.Year() < 2029; now = now.AddDate(0, 0, 1) {
			if slot := rule.Slot(now, "02:00"); slot != "" {
				runs[slot[:7]]++
			}
		}
		if len(runs) != 24 {
			t.Errorf("day %d ran in %d of 24 months", rule.MonthDay, len(runs))
		}
		for month, n := range runs {
			if n != 1 {
				t.Errorf("day %d ran %d times in %s", rule.MonthDay, n, month)
			}
		}
	}
}

func TestMissedSlots(t *testing.T) {
	athens := Calendar{Zone: "Europe/Athens"}
	for _, tc := range []struct {
		name            string
		rule            Calendar
		seen, now, want string
	}{
		{"a short stop over midnight", athens, "2026-12-24T21:20:00Z", "2026-12-24T22:05:00Z", "2026-12-24T23:30"},
		{"stopped after the run time", athens, "2026-12-24T21:31:00Z", "2026-12-24T22:05:00Z", ""},
		{"stopped in the same minute", athens, "2026-12-24T21:30:40Z", "2026-12-24T22:05:00Z", "2026-12-24T23:30"},
		{"no stop", athens, "2026-12-24T09:00:00Z", "2026-12-24T09:01:00Z", ""},
		{"never looked", athens, "", "2026-12-24T09:01:00Z", ""},
		{"clock set back", athens, "2027-12-24T09:01:00Z", "2026-12-24T09:01:00Z", ""},
		{"only the newest of ten days", athens, "2026-12-10T09:00:00Z", "2026-12-20T09:00:00Z", "2026-12-19T23:30"},
		{"weekly", Calendar{Weekdays: 1}, "2026-12-18T09:00:00Z", "2026-12-23T09:00:00Z", "2026-12-20T23:30"},
		{"weekly, not in the stop", Calendar{Weekdays: 1}, "2026-12-21T09:00:00Z", "2026-12-23T09:00:00Z", ""},
		{"month end", Calendar{MonthDay: 31}, "2027-02-10T09:00:00Z", "2027-03-03T09:00:00Z", "2027-02-28T23:30"},
		{"several times a day", Calendar{EveryHours: 6}, "2026-12-23T12:00:00Z", "2026-12-24T01:00:00Z", "2026-12-23T23:30"},
		{"autumn change", athens, "2026-10-24T20:00:00Z", "2026-10-25T21:59:00Z", "2026-10-24T23:30"},
		{"many years", Calendar{MonthDay: 1}, "2001-01-01T00:00:00Z", "2026-12-24T09:00:00Z", "2026-12-01T23:30"},
	} {
		at := func(s string) (v time.Time) {
			if s != "" {
				var err error
				v, err = time.Parse(time.RFC3339, s)
				testkit.Must(t, err)
			}
			return v
		}
		if got := tc.rule.Missed(at(tc.seen), at(tc.now), "23:30"); got != tc.want {
			t.Errorf("%s: %q instead of %q", tc.name, got, tc.want)
		}
	}
}

// Small servers have no list of time zones. The built-in one must be complete
// enough for them, and an unknown name must stay an error on every look.
func TestBuiltInZones(t *testing.T) {
	source, err := os.ReadFile("schedule.go")
	testkit.Must(t, err)
	if !strings.Contains(string(source), `_ "time/tzdata"`) {
		t.Fatal("the built-in list is gone")
	}
	for _, name := range []string{"Europe/Athens", "Asia/Nicosia", "America/New_York", "Asia/Kolkata", "UTC", ""} {
		for range 2 {
			loc, err := Calendar{Zone: name}.Location()
			testkit.Must(t, err)
			if name != "" && loc.String() != name {
				t.Fatal("wrong zone", loc)
			}
		}
	}
	for range 2 {
		if _, err := (Calendar{Zone: "Europe/Atlantis"}).Location(); err == nil {
			t.Fatal("unknown zone accepted")
		}
	}
	noon := time.Date(2026, 7, 1, 9, 30, 0, 0, time.UTC)
	if slot := (Calendar{Zone: "Europe/Athens"}).Slot(noon, "12:30"); slot != "2026-07-01T12:30" {
		t.Fatal(slot)
	}
}

func BenchmarkSlot(b *testing.B) {
	now, c := time.Now(), Calendar{Zone: "Europe/Athens"}
	for b.Loop() {
		c.Slot(now, "00:00")
	}
}
