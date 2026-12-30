package engine

import (
	"testing"
	"time"
)

// A monitor edited while its check runs is checked under the new
// definition once that check has ended.
func TestAMonitorEditedDuringItsCheckIsCheckedAgain(t *testing.T) {
	s := newStage(t, "2026-12-01 10:00:00", []string{"web"}, []string{"ops"}, nil).begin()
	s.run(30 * time.Second)
	job := s.started("web")
	s.edit("web", func(m *MonitorSpec) { m.DefHash = "new" })
	s.now = s.now.Add(3 * time.Second)
	s.e.onResult(s.result(job))
	if _, ok := s.e.sched.Due("web"); !ok {
		t.Fatal("the edited monitor has no next check")
	}
	s.down["web"] = true
	s.run(20 * time.Second)
	s.want("ops", "PROBLEM:web")
}

// One paused meanwhile stays unchecked.
func TestAMonitorPausedAndEditedDuringItsCheckStaysPaused(t *testing.T) {
	s := newStage(t, "2026-12-01 10:00:00", []string{"web"}, []string{"ops"}, nil).begin()
	s.run(30 * time.Second)
	job := s.started("web")
	s.edit("web", func(m *MonitorSpec) { m.DefHash, m.Paused = "new", true })
	s.e.onResult(s.result(job))
	if due, ok := s.e.sched.Due("web"); ok {
		t.Fatalf("a paused monitor is due at %v", due)
	}
}

// A monitor renamed while its check runs keeps being checked, and the
// check that was running counts for it.
func TestAMonitorRenamedDuringItsCheckIsCheckedOn(t *testing.T) {
	s := newStage(t, "2026-12-01 10:00:00", []string{"web"}, []string{"ops"}, nil).begin()
	s.run(30 * time.Second)
	job := s.started("web")
	s.e.RenameMonitor("web", "shop")
	s.edit("web", func(m *MonitorSpec) { m.Name = "shop" })
	s.now = s.now.Add(3 * time.Second)
	last := s.now
	s.e.onResult(s.result(job))
	if rt := s.e.states["shop"]; rt.Running || !rt.LastCheck.Equal(last) {
		t.Fatalf("the check that was running: %+v", rt)
	}
	s.down["shop"] = true
	s.run(20 * time.Second)
	s.want("ops", "PROBLEM:shop")
}

// The late result of a monitor that is gone does not count for another
// one that was given its name.
func TestALateResultOfARemovedMonitorIsDropped(t *testing.T) {
	s := newStage(t, "2026-12-01 10:00:00", []string{"web"}, []string{"ops"}, nil).begin()
	s.down["web"] = true
	job := s.started("web")
	mons := s.cfg.Monitors
	s.cfg.Monitors = nil
	s.e.Apply(s.cfg)
	s.cfg.Monitors = mons
	s.e.Apply(s.cfg)
	s.e.onResult(s.result(job))
	if rt := s.e.states["web"]; !rt.LastCheck.IsZero() {
		t.Fatalf("the new monitor has the old one's result: %+v", rt)
	}
}
