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
	ids := Expired(p, points, map[string]plan.Annotation{points[6].ID: {Pinned: true}})
	if len(ids) != 1 || ids[0] != points[3].ID {
		t.Fatal("wrong daily, ISO week or monthly boundary", ids)
	}
	if len(Expired((plan.Retention{}), points, nil)) != 0 {
		t.Fatal("zero policy deleted data")
	}
}

func TestDiskReserveAndOutputLimit(t *testing.T) {
	if system.Fits(1<<29, 3<<30, 0) || system.Fits(3<<30, 100<<30, 1) || system.Fits(2<<30, 3<<30, 2<<30) || !system.Fits(3<<30, 8<<30, 1<<30) {
		t.Fatal("unsafe staging reserve")
	}
	var b system.Bounded
	if _, err := ReadFrom(&b, strings.NewReader(strings.Repeat("x", 33<<20))); err != refuse.TooLarge {
		t.Fatal("unbounded output")
	}
}
