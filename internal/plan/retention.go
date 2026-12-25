package plan

import (
	"net/http"
	"time"

	"thebackup/internal/refuse"
)

// All windows use UTC. A zero policy never expires anything. Once enabled,
// retain at least two recent points even if the calendar buckets overlap.
type Retention struct {
	Last, Daily, Weekly, Monthly int
}

func (p Retention) Valid() bool {
	if p == (Retention{}) {
		return true
	}
	return p.Last >= 2 && p.Last <= 10000 && p.Daily >= 0 && p.Daily <= 3650 && p.Weekly >= 0 && p.Weekly <= 520 && p.Monthly >= 0 && p.Monthly <= 120
}

// Calendar counts bound the minimum lock duration. Last is a count of
// points and has no fixed duration for irregular and manual schedules.
func (p Retention) ValidLock(days int) bool {
	if days == 0 {
		return true
	}
	window := max(p.Daily, p.Weekly*7, p.Monthly*31)
	return p.Valid() && days >= 1 && days <= 36500 && days >= (window*6+4)/5
}

type Annotation struct {
	Pinned bool
	Note   string
	Until  time.Time `json:",omitzero"`
}

var MarkChanged = refuse.New(http.StatusConflict, "This recovery point’s protection changed. Refresh its details before saving.")

func (a Annotation) Valid() bool {
	return len(a.Note) <= 400 && (a.Until.IsZero() || a.Pinned)
}

func (a Annotation) At(now time.Time) Annotation {
	if !a.Until.IsZero() && !now.Before(a.Until) {
		a.Until = time.Time{}
		a.Pinned = false
	}
	return a
}

// Retain the longer protection when two IDs resolve to the same original.
func (a Annotation) MergeProtection(b Annotation) Annotation {
	if b.Pinned && (!a.Pinned || !a.Until.IsZero() && (b.Until.IsZero() || b.Until.After(a.Until))) {
		a.Pinned, a.Until = true, b.Until
	}
	return a
}
