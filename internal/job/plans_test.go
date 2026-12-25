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
