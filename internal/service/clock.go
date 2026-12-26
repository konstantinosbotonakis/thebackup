package service

import (
	"sync"
	"time"
)

// clockWatch notices when the clock of the server jumped, for example because it
// was wrong at boot. Nothing is deleted for its age in the hour after that, so
// that the time service can correct the clock first.
type clockWatch struct {
	mu        sync.Mutex
	wall      time.Time
	up, until time.Duration
}

const clockDoubt = time.Hour

var processStart = time.Now()

// opened compares the clock with the last look before the service stopped. A
// server that was off for days looks the same as one with a wrong clock.
func (c *clockWatch) opened(seen, now time.Time) {
	if away := now.Sub(seen); !seen.IsZero() && (away > 24*time.Hour || away < -time.Hour) {
		c.until = clockDoubt
	}
}

// steady compares the clock with the time that the service has been running.
func (c *clockWatch) steady(now time.Time, up time.Duration) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	now = now.Round(0)
	if jump := now.Sub(c.wall) - (up - c.up); !c.wall.IsZero() && jump.Abs() > time.Hour {
		c.until = up + clockDoubt
	}
	c.wall, c.up = now, up
	return up >= c.until
}

func (s *Service) clockSteady() bool { return s.clock.steady(time.Now(), time.Since(processStart)) }
