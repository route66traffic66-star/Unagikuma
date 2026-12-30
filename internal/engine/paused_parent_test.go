package engine

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// behind is web behind the gateway gw.
func behind(t *testing.T) *stage {
	return newStage(t, "2026-12-01 10:00:00", []string{"gw", "web"}, []string{"ops"}, func(c *Config) {
		for i := range c.Monitors {
			if c.Monitors[i].Name == "web" {
				c.Monitors[i].Parents = []string{"gw"}
			}
		}
	}).begin()
}

// A broken parent is paused (the router is being replaced). What fails
// behind it later is told: nobody looks at the parent any more, so its last
// state explains nothing.
func TestAPausedParentExplainsNoNewFailure(t *testing.T) {
	for _, down := range []bool{true, false} {
		s := behind(t)
		s.run(30 * time.Second)
		s.down["gw"] = down
		s.run(30 * time.Second)
		s.edit("gw", func(m *MonitorSpec) { m.Paused = true })
		s.run(30 * time.Second)
		s.got["ops"] = nil
		s.down["web"] = true
		s.run(20 * time.Second)
		s.want("ops", "PROBLEM:web")
		s.restart(time.Second)
		s.down["web"] = false
		s.run(20 * time.Second)
		s.want("ops", "PROBLEM:web RECOVERY:web")
	}
}

// Pausing the parent does not release the alarms of all that is behind it:
// they are explained. Once a child has answered again, it speaks for itself,
// also when the server restarted in between.
func TestAChildBehindAParentThatIsPausedStaysUnreachable(t *testing.T) {
	for _, restart := range []bool{false, true} {
		s := behind(t)
		s.run(30 * time.Second)
		s.down["gw"], s.down["web"] = true, true
		s.run(40 * time.Second)
		s.want("ops", "PROBLEM:gw")
		s.edit("gw", func(m *MonitorSpec) { m.Paused = true })
		if restart {
			s.restart(time.Minute)
		}
		s.run(2 * time.Minute)
		s.want("ops", "PROBLEM:gw")
		if st := s.e.statusOf(s.e.monitors["web"], s.e.states["web"]); st != StatusUnreachable {
			t.Fatalf("restart %v: web is %s", restart, st)
		}
		s.down["web"] = false
		s.run(30 * time.Second)
		if rt := s.e.states["web"]; rt.State.Avail != StatusOK || rt.Unreachable {
			t.Fatalf("restart %v: web is %s, unreachable %v", restart, rt.State.Avail, rt.Unreachable)
		}
		s.down["web"] = true
		s.run(30 * time.Second)
		s.want("ops", "PROBLEM:gw PROBLEM:web")
	}
}

// The parent is resumed and works: a child that is still down is told.
func TestAResumedParentThatWorksReleasesItsChildren(t *testing.T) {
	s := behind(t)
	s.run(30 * time.Second)
	s.down["gw"], s.down["web"] = true, true
	s.run(40 * time.Second)
	s.edit("gw", func(m *MonitorSpec) { m.Paused = true })
	s.run(time.Minute)
	s.down["gw"] = false
	s.edit("gw", func(m *MonitorSpec) { m.Paused = false })
	s.run(time.Minute)
	got := strings.Fields(s.kinds("ops"))
	slices.Sort(got) // the last two go out together
	if want := "PROBLEM:gw PROBLEM:web RECOVERY:gw"; strings.Join(got, " ") != want {
		t.Fatalf("ops has received %q, want %q", got, want)
	}
}

// The dependency is taken away while the server is stopped: the child is
// not left as unreachable behind nothing.
func TestAChildWithoutItsParentAfterARestartIsTold(t *testing.T) {
	s := behind(t)
	s.run(30 * time.Second)
	s.down["gw"], s.down["web"] = true, true
	s.run(40 * time.Second)
	for i := range s.cfg.Monitors {
		s.cfg.Monitors[i].Parents = nil
	}
	s.restart(time.Second)
	s.run(30 * time.Second)
	s.want("ops", "PROBLEM:gw PROBLEM:web")
	if st := s.e.statusOf(s.e.monitors["web"], s.e.states["web"]); st != StatusCritical {
		t.Fatalf("web is %s", st)
	}
}
