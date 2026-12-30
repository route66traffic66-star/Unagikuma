package engine

import (
	"testing"
	"time"
)

// A problem that comes back is told with the time of this failure: the
// minutes it was fine are not time it was down.
func TestAProblemThatComesBackCountsFromThen(t *testing.T) {
	for _, attempts := range []int{1, 3} {
		s := newStage(t, "2026-12-01 10:00:00", []string{"web"}, []string{"ops"}, func(c *Config) {
			c.Monitors[0].Attempts, c.Monitors[0].Retry = attempts, 5*time.Second
		}).begin()
		s.run(15 * time.Second)
		s.down["web"] = true
		s.run(40 * time.Second)
		s.down["web"] = false
		s.run(5 * time.Minute)
		s.down["web"] = true
		s.run(20 * time.Second)
		s.want("ops", "PROBLEM:web RECOVERY:web REOPEN:web")
		first := s.e.byMonitor["web"].State
		if again := s.got["ops"][2]; again.Duration > 11*time.Second {
			t.Errorf("attempts=%d: told as down for %s", attempts, again.Duration)
		}
		s.down["web"] = false
		s.run(20 * time.Second)
		s.want("ops", "PROBLEM:web RECOVERY:web REOPEN:web RECOVERY:web")
		if back := s.got["ops"][3]; back.Duration < 15*time.Second || back.Duration > 31*time.Second {
			t.Errorf("attempts=%d: was down for %s", attempts, back.Duration)
		}
		if first.AgainAt.Before(first.OpenedAt.Add(4*time.Minute)) || !first.FailedAt.Before(first.AgainAt) {
			t.Errorf("attempts=%d: failed at %v, again at %v", attempts, first.FailedAt, first.AgainAt)
		}
	}
}
