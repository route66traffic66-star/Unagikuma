package engine

import (
	"strings"
	"testing"
	"time"

	"github.com/githubflyideas/unagikuma/internal/notify"
	"github.com/githubflyideas/unagikuma/internal/schedule"
)

// window opens a maintenance window over monitors at a time.
func window(at string, d time.Duration, monitors ...string) func(*Config) {
	start, _ := time.Parse("2006-01-02 15:04:05", at)
	return func(c *Config) {
		c.Maints = []MaintSpec{{Name: "work", Title: "work", Monitors: monitors, Schedule: schedule.Spec{At: start, Duration: d}}}
	}
}

// What failed in a window and is still down is told after the window, also
// when the server was not running at the moment it closed.
func TestAFailureHeldByAWindowIsToldAfterARestartPastItsEnd(t *testing.T) {
	s := newStage(t, "2026-12-01 10:00:00", []string{"web"}, []string{"ops"}, window("2026-12-01 10:01:00", 5*time.Minute, "web")).begin()
	s.run(2 * time.Minute)
	s.down["web"] = true
	s.run(time.Minute)
	s.want("ops", "")
	s.restart(5 * time.Minute) // 10:08: the window closed at 10:06
	s.run(30 * time.Second)
	s.want("ops", "PROBLEM:web")
	inc := s.e.byMonitor["web"]
	if began := s.now.Add(-6 * time.Minute); inc.State.Since().After(began) {
		t.Errorf("it began in the window, not with the restart: %v", inc.State.Since())
	}
}

// One that is still in the window after the restart stays held.
func TestAFailureHeldByAWindowStaysHeldAfterARestartInside(t *testing.T) {
	s := newStage(t, "2026-12-01 10:00:00", []string{"web"}, []string{"ops"}, window("2026-12-01 10:01:00", 5*time.Minute, "web")).begin()
	s.run(2 * time.Minute)
	s.down["web"] = true
	s.run(time.Minute)
	s.restart(time.Minute)
	s.run(time.Minute)
	s.want("ops", "")
	s.run(2 * time.Minute)
	s.want("ops", "PROBLEM:web")
}

// A check that passes after the restart opens nothing, even when the
// monitor needs more than one to count as recovered.
func TestAFailureHeldByAWindowThatIsOverAfterARestartIsNotTold(t *testing.T) {
	win := window("2026-12-01 10:01:00", 5*time.Minute, "web")
	s := newStage(t, "2026-12-01 10:00:00", []string{"web"}, []string{"ops"}, func(c *Config) {
		win(c)
		c.Monitors[0].RecoverAttempts = 3
	}).begin()
	s.run(2 * time.Minute)
	s.down["web"] = true
	s.run(time.Minute)
	s.down["web"] = false
	s.restart(5 * time.Minute)
	s.run(2 * time.Minute)
	s.want("ops", "")
}

// Who was told of a problem hears that it is over: after the window it
// ended in.
func TestARecoveryInsideAWindowIsToldWhenItCloses(t *testing.T) {
	for _, restart := range []bool{false, true} {
		s := newStage(t, "2026-12-01 10:00:00", []string{"web"}, []string{"ops"}, window("2026-12-01 10:02:00", 90*time.Minute, "web")).begin()
		s.run(time.Minute)
		s.down["web"] = true
		s.run(time.Minute + 10*time.Second)
		s.want("ops", "PROBLEM:web")
		s.run(5 * time.Minute)
		s.down["web"] = false
		s.run(10 * time.Minute)
		s.want("ops", "PROBLEM:web")
		if restart {
			s.restart(75 * time.Minute) // past its end
		}
		s.run(80 * time.Minute) // longer than the reopen window as well
		s.want("ops", "PROBLEM:web RECOVERY:web")
		m := s.got["ops"][1]
		if _, body := notify.Render(&m); !strings.Contains(body, "Was down for 6m") {
			t.Errorf("it was down for 6 minutes, not until the window closed:\n%s", body)
		}
	}
}

// It failed again before the window closed: they never heard of the
// recovery, so the same problem goes on.
func TestAProblemThatPausedInsideAWindowGoesOn(t *testing.T) {
	s := newStage(t, "2026-12-01 10:00:00", []string{"web"}, []string{"ops"}, window("2026-12-01 10:02:00", 90*time.Minute, "web")).begin()
	s.run(time.Minute)
	s.down["web"] = true
	s.run(5 * time.Minute)
	id := s.e.byMonitor["web"].ID
	s.down["web"] = false
	s.run(40 * time.Minute)
	s.down["web"] = true
	s.run(50 * time.Minute)
	s.want("ops", "PROBLEM:web REOPEN:web")
	if s.e.byMonitor["web"].ID != id {
		t.Error("a second incident for the same problem")
	}
	s.down["web"] = false
	s.run(time.Minute)
	s.want("ops", "PROBLEM:web REOPEN:web RECOVERY:web")
}

// A monitor paused inside a window says nothing when the window closes;
// resumed and still down, it does.
func TestAMonitorPausedInsideAWindowIsSilentUntilResumed(t *testing.T) {
	win := window("2026-12-01 10:01:00", 5*time.Minute, "web")
	s := newStage(t, "2026-12-01 10:00:00", []string{"web"}, []string{"ops"}, func(c *Config) {
		win(c)
		c.Monitors[0].Interval = 30 * time.Second
	}).begin()
	s.run(2 * time.Minute)
	s.down["web"] = true
	s.run(time.Minute)
	s.edit("web", func(m *MonitorSpec) { m.Paused = true })
	s.run(4 * time.Minute)
	s.want("ops", "")
	s.edit("web", func(m *MonitorSpec) { m.Paused = false })
	s.run(time.Minute)
	s.want("ops", "PROBLEM:web")
}

// notices are the bodies of the system messages a channel has received.
func (s *stage) notices(ch string) (out []string) {
	for _, m := range s.got[ch] {
		if m.Monitor == "" {
			out = append(out, m.Body)
		}
	}
	return out
}

// A window that says when it starts and ends says each once, however often
// the server restarts in between, or is off when it ends.
func TestAWindowIsAnnouncedOnceAcrossRestarts(t *testing.T) {
	for _, off := range []time.Duration{time.Second, 10 * time.Minute} {
		win := window("2026-12-01 10:01:00", 5*time.Minute, "web")
		s := newStage(t, "2026-12-01 10:00:00", []string{"web"}, []string{"ops"}, func(c *Config) {
			win(c)
			c.Maints[0].Notify = true
		}).begin()
		s.run(90 * time.Second)
		if got := s.notices("ops"); len(got) != 1 {
			t.Fatalf("the start: %q", got)
		}
		s.restart(time.Second)
		s.run(5 * time.Second)
		s.restart(off)
		s.run(10 * time.Minute)
		got := s.notices("ops")
		if len(got) != 2 || !strings.Contains(got[1], "ended") {
			t.Fatalf("off for %s: %q", off, got)
		}
	}
}

// The next window of a series is announced although the server was off
// when the last one ended.
func TestTheNextWindowOfASeriesIsAnnounced(t *testing.T) {
	s := newStage(t, "2026-12-01 02:59:00", []string{"web"}, []string{"ops"}, func(c *Config) {
		c.Maints = []MaintSpec{{Name: "work", Title: "work", Monitors: []string{"web"}, Notify: true,
			Schedule: schedule.Spec{Daily: true, Start: 3 * 60, Duration: time.Hour}}}
	}).begin()
	s.run(2 * time.Minute)
	s.restart(24 * time.Hour) // 03:01 the next day, inside the next window
	s.run(time.Minute)
	if got := s.notices("ops"); len(got) != 2 || !strings.Contains(got[1], "started") {
		t.Fatalf("%q", got)
	}
}
