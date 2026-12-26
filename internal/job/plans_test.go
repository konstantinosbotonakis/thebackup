package job

import (
	"testing"
	"time"

	"thebackup/internal/plan"
	"thebackup/internal/system"
)

func TestSlowJobDoesNotStarveOtherSchedules(t *testing.T) {
	hourly := plan.Calendar{EveryHours: 1}
	now := time.Date(2026, 1, 1, 5, 0, 0, 0, time.UTC)
	s := State{Calendar: hourly, Schedule: "00:00", Plans: []plan.BackupPlan{
		{ID: system.Token(), Times: []plan.Trigger{{At: "00:00", Calendar: hourly}}},
		{ID: system.Token(), Times: []plan.Trigger{{At: "00:00", Calendar: hourly}}},
	}}
	for _, want := range []string{"", s.Plans[0].ID, s.Plans[1].ID, ""} {
		id, ok := s.Due(now)
		if !ok || id != want {
			t.Fatal("long-running job displaced another due schedule")
		}
		now = now.Add(90 * time.Minute)
	}
}

// A server that was off for days runs each job once when it is back. Afterwards
// the usual times apply, and a new or edited schedule never looks back.
func TestLongOutage(t *testing.T) {
	stopped := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	back := time.Date(2026, 12, 3, 8, 0, 0, 0, time.UTC)
	daily, monthly := system.Token(), system.Token()
	s := State{Seen: stopped, Schedule: "23:30", LastScheduled: "2026-11-28T23:30", Plans: []plan.BackupPlan{
		{ID: daily, Times: []plan.Trigger{{At: "02:00", Last: "2026-11-29T02:00"}, {At: "23:00", Last: "2026-11-28T23:00"}}},
		{ID: monthly, Times: []plan.Trigger{{At: "03:00", Calendar: plan.Calendar{MonthDay: 1}, Last: "2026-11-01T03:00"}}},
		{ID: system.Token(), Times: []plan.Trigger{{At: "09:00", Calendar: plan.Calendar{MonthDay: 15}, Last: "2026-11-15T09:00"}}},
		{ID: system.Token(), Disabled: true, Times: []plan.Trigger{{At: "02:00"}}},
	}}
	ran := map[string]int{}
	for range 10 {
		if id, due := s.Due(back); due {
			ran[id]++
		}
	}
	if len(ran) != 3 || ran[""] != 1 || ran[daily] != 1 || ran[monthly] != 1 {
		t.Fatal("wrong jobs after the outage", ran)
	}
	if s.LastScheduled != "2026-12-02T23:30" || s.Plans[0].Times[0].Last != "2026-12-03T02:00" || s.Plans[0].Times[1].Last != "2026-12-02T23:00" {
		t.Fatal("wrong run times recorded", s.LastScheduled, s.Plans[0].Times)
	}
	s.Seen = back
	if _, due := s.Due(back.Add(time.Minute)); due {
		t.Fatal("ran again")
	}
	if id, due := s.Due(time.Date(2026, 12, 3, 23, 0, 0, 0, time.UTC)); !due || id != daily {
		t.Fatal("usual time left out")
	}
	fresh := State{Seen: back, Schedule: "23:30"}
	if _, due := fresh.Due(back.Add(time.Minute)); due {
		t.Fatal("a new schedule ran for a day before it existed")
	}
}

// The clock of the server ran ahead for a while, for example after a start with
// a wrong time. Once it is right again, the schedules go on.
func TestClockRanAhead(t *testing.T) {
	athens := plan.Calendar{Zone: "Europe/Athens"}
	look := func(s *State, now time.Time) (ran []string) {
		for {
			id, due := s.Due(now)
			if !due {
				s.Seen = now
				return ran
			}
			ran = append(ran, id)
		}
	}
	right := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	// One day ahead, the weekly run of tomorrow has already happened.
	for wrong, sundays := range map[time.Time]int{right.AddDate(1, 0, 0): 2, right.AddDate(0, 0, 1): 1} {
		weekly := system.Token()
		s := State{Seen: right.Add(-time.Minute), Schedule: "02:00", Calendar: athens, LastScheduled: "2026-12-26T02:00", Plans: []plan.BackupPlan{
			{ID: weekly, Times: []plan.Trigger{{At: "03:00", Calendar: plan.Calendar{Weekdays: 1}, Last: "2026-12-20T03:00"}}},
		}}
		look(&s, wrong)
		look(&s, right)
		days := map[string]int{}
		for now := right.Add(time.Minute); now.Before(right.AddDate(0, 0, 9)); now = now.Add(time.Minute) {
			for _, id := range look(&s, now) {
				days[id]++
			}
		}
		if days[""] != 9 || days[weekly] != sundays {
			t.Errorf("%s: %d daily and %d weekly runs in nine days", wrong.Format(time.DateOnly), days[""], days[weekly])
		}
	}
	// The hour that comes twice in autumn is no wrong clock.
	s := State{Schedule: "00:30", Calendar: plan.Calendar{Zone: "Europe/Athens", EveryHours: 1}}
	runs := 0
	for now := time.Date(2026, 10, 24, 21, 0, 0, 0, time.UTC); now.Before(time.Date(2026, 10, 25, 22, 0, 0, 0, time.UTC)); now = now.Add(time.Minute) {
		runs += len(look(&s, now))
	}
	if runs != 24 {
		t.Errorf("%d hourly runs on the longest day", runs)
	}
}
