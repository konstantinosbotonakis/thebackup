package monitor

import (
	"fmt"
	"testing"
	"time"

	"thebackup/internal/system"
)

func TestMonitorDaily(t *testing.T) {
	at := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	d := Delivery{Revision: system.Token(), Changed: at.Add(-time.Hour), Frequency: "daily", Email: "operator@example.invalid", HourUTC: 9}
	j := Journal{}
	j, n := j.Reserve(d, at)
	if n.Count() != 0 {
		t.Fatal("empty daily message")
	}
	j.Open = map[string]Incident{"job": {Reason: "missing", Since: at.Add(time.Minute)}}
	j, n = j.Reserve(d, at.Add(2*time.Minute))
	if n.Count() != 0 {
		t.Fatal("an empty digest did not consume its slot")
	}
	j, n = j.Reserve(d, at.Add(24*time.Hour))
	if n.Missing != 1 {
		t.Fatal("daily digest missed")
	}
	j, n = j.Reserve(d, at.Add(25*time.Hour))
	if n.Count() != 0 {
		t.Fatal("duplicate digest")
	}
	j, _ = j.Reconcile(View{Checked: at.Add(26 * time.Hour), Active: map[string]Incident{}})
	_, n = j.Reserve(d, at.Add(48*time.Hour))
	if n.Cleared != 1 || n.Count() != 0 {
		t.Fatal("missing recovery summary")
	}
}

func TestMonitorDayBoundaryAndHistoryLimit(t *testing.T) {
	now := time.Date(2026, 12, 24, 17, 0, 0, 0, time.UTC)
	cfg := Delivery{Revision: system.Token(), Changed: now.Add(-time.Hour), Frequency: "daily", Email: "ops@example.invalid", HourUTC: 17}
	j := Journal{Open: map[string]Incident{}}
	for n := range 137 {
		j.Open[fmt.Sprint(n)] = Incident{Reason: "missing", Since: now.Add(-time.Minute)}
	}
	j, first := j.Reserve(cfg, now.Add(-time.Second))
	if first.Count() != 0 {
		t.Fatal("early digest")
	}
	j, _ = j.Reconcile(View{Checked: now, Active: map[string]Incident{}})
	if len(j.Recent) != monitorHistoryLimit {
		t.Fatal("history limit lost")
	}
	j, n := j.Reserve(cfg, now.Add(time.Hour))
	if n.Cleared != 137 || n.Count() != 0 {
		t.Fatal("summary truncated to recent history", n)
	}
	_, n = j.Reserve(cfg, now.Add(8*time.Hour))
	if n.Cleared != 0 || n.Count() != 0 {
		t.Fatal("digest replayed after UTC midnight")
	}
	for _, invalid := range []Delivery{{Frequency: "daily"}, {Frequency: "immediate", Email: "malformed"}, {HourUTC: 24}, {HourUTC: -1}, {Frequency: "unsupported", Email: "ops@example.invalid"}} {
		if invalid.Valid() {
			t.Fatal("invalid notification configuration accepted")
		}
	}
}
