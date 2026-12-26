package storage

import (
	"strings"
	"testing"
	"time"

	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestRetentionWindows(t *testing.T) {
	var points []Point
	for _, date := range []string{"2026-01-03", "2026-01-03", "2026-01-02", "2026-01-01", "2025-12-31", "2025-12-28", "2025-12-27"} {
		ts, err := time.Parse(time.DateOnly, date)
		testkit.Must(t, err)
		points = append(points, Point{ID: system.Token(), Time: ts})
	}
	p := plan.Retention{Last: 2, Daily: 2, Weekly: 2, Monthly: 2}
	ids := Expired(p, time.UTC, points, map[string]plan.Annotation{points[6].ID: {Pinned: true}})
	if len(ids) != 1 || ids[0] != points[3].ID {
		t.Fatal("wrong daily, ISO week or monthly boundary", ids)
	}
	if len(Expired((plan.Retention{}), time.UTC, points, nil)) != 0 {
		t.Fatal("zero policy deleted data")
	}
}

// Every night at 02:30 in Athens. In UTC that is 00:30 in winter and 23:30 of
// the day before in summer, so one day there has two backups.
func TestRetentionCountsLocalDays(t *testing.T) {
	athens, err := time.LoadLocation("Europe/Athens")
	testkit.Must(t, err)
	var points []Point
	for day := 31; day > 24; day-- {
		points = append(points, Point{ID: system.Token(), Time: time.Date(2026, 3, day, 2, 30, 0, 0, athens).UTC()})
	}
	p := plan.Retention{Last: 2, Daily: 7}
	if ids := Expired(p, athens, points, nil); len(ids) != 0 {
		t.Fatal("a night was dropped", ids)
	}
	if ids := Expired(p, time.UTC, points, nil); len(ids) != 1 {
		t.Fatal("this week does not show the difference", ids)
	}
}

func TestDiskReserveAndOutputLimit(t *testing.T) {
	if system.Fits(1<<29, 3<<30, 0) || system.Fits(3<<30, 100<<30, 1) || system.Fits(2<<30, 3<<30, 2<<30) || !system.Fits(3<<30, 8<<30, 1<<30) {
		t.Fatal("unsafe staging reserve")
	}
	var b system.Bounded
	if _, err := b.ReadFrom(strings.NewReader(strings.Repeat("x", 33<<20))); err != refuse.TooLarge {
		t.Fatal("unbounded output")
	}
}
