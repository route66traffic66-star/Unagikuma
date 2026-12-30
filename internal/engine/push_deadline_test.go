package engine

import (
	"testing"
	"time"

	"github.com/githubflyideas/unagikuma/internal/probe"
)

func pushStage(t *testing.T, period, grace time.Duration) *stage {
	return newStage(t, "2026-12-01 01:00:00", []string{"job"}, []string{"ops"}, func(c *Config) {
		m := &c.Monitors[0]
		m.Push, m.PushPeriod, m.PushGrace, m.Interval = true, period, grace, period
		m.Probe = probe.Spec{Name: "job", Type: "PUSH"}
	}).begin()
}

func (s *stage) push() {
	s.t.Helper()
	m, rt := s.e.monitors["job"], s.e.states["job"]
	if m == nil || rt == nil {
		s.t.Fatal("no monitor for the push")
	}
	s.e.pushed(m, rt, probe.Result{Vote: probe.VoteOK, Reason: probe.ReasonOK}, "192.0.2.7", s.now)
}

// A job that runs once a day stops running, on a machine that restarts
// every night: it is late a day and the grace after its last push, not a
// day after the last restart.
func TestADailyPushThatStopsIsToldThoughTheServerRestartsNightly(t *testing.T) {
	s := pushStage(t, 24*time.Hour, 30*time.Minute)
	s.push()
	s.run(2 * time.Hour)
	s.restart(time.Minute) // 03:00, first night
	s.run(22 * time.Hour)  // 01:01
	s.push()
	s.run(2 * time.Hour)
	s.restart(time.Minute) // second night
	s.run(22 * time.Hour)
	s.want("ops", "")
	s.run(40 * time.Minute)
	s.want("ops", "PROBLEM:job")
	s.restart(time.Minute)
	s.push()
	s.run(time.Minute)
	s.want("ops", "PROBLEM:job RECOVERY:job")
}

// A monitor that never had a push is late a period after it was made, also
// when the server restarted meanwhile.
func TestAPushThatNeverCameIsToldThoughTheServerRestarts(t *testing.T) {
	s := pushStage(t, 40*time.Second, 5*time.Second)
	for range 3 {
		s.run(15 * time.Second)
		s.restart(time.Second)
	}
	s.run(5 * time.Second)
	s.want("ops", "PROBLEM:job")
}

// The time the server was stopped is not held against the job: its pushes
// came to nobody.
func TestAPushIsNotLateForTheTimeTheServerWasStopped(t *testing.T) {
	s := pushStage(t, 24*time.Hour, 30*time.Minute)
	s.push()
	s.run(17 * time.Hour)
	s.restart(63 * time.Hour) // over the weekend: Friday 18:00 to Monday 09:00
	s.run(16 * time.Hour)     // Tuesday 01:00
	s.want("ops", "")
	s.push()
	s.run(time.Hour)
	s.want("ops", "")

	// A job of every five minutes with a period of fifteen, and a stop of
	// eleven minutes.
	s = pushStage(t, 15*time.Minute, 0)
	s.push()
	s.run(3 * time.Minute)
	s.restart(11 * time.Minute)
	s.run(5 * time.Minute)
	s.want("ops", "")
	s.push()
	s.run(14 * time.Minute)
	s.want("ops", "")
	s.run(2 * time.Minute)
	s.want("ops", "PROBLEM:job")
}

// Paused or defined anew, a monitor gets a full period, also when that
// happened while the server was stopped.
func TestAResumedPushMonitorGetsAFullPeriod(t *testing.T) {
	for _, stopped := range []bool{false, true} {
		s := pushStage(t, time.Hour, 0)
		s.push()
		s.run(10 * time.Minute)
		s.edit("job", func(m *MonitorSpec) { m.Paused = true })
		s.run(5 * time.Hour)
		if stopped {
			s.cfg.Monitors[0].Paused = false
			s.restart(time.Second)
		} else {
			s.edit("job", func(m *MonitorSpec) { m.Paused = false })
		}
		s.run(55 * time.Minute)
		s.want("ops", "")
		s.edit("job", func(m *MonitorSpec) { m.DefHash = "new" })
		s.run(55 * time.Minute)
		s.want("ops", "")
		s.run(6 * time.Minute)
		s.want("ops", "PROBLEM:job")
	}
}

// Nor does the time the machine slept count.
func TestAPushIsNotLateForTheTimeTheMachineSlept(t *testing.T) {
	s := pushStage(t, 10*time.Minute, 0)
	s.push()
	s.run(5 * time.Minute)
	from := s.now
	s.now = s.now.Add(2 * time.Hour)
	s.e.onInterruption(Interruption{Kind: InterruptSuspend, Start: from, End: s.now, Duration: 2 * time.Hour}, s.now)
	s.run(4 * time.Minute)
	s.want("ops", "SYSTEM")
	s.run(7 * time.Minute)
	s.want("ops", "SYSTEM PROBLEM:job")
}

func TestNotHeard(t *testing.T) {
	day := func(h float64) time.Time {
		return time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(h * float64(time.Hour)))
	}
	for _, c := range []struct{ since, period, down, up, want float64 }{
		{1, 24, 3, 3.5, 1.5},   // restarted in between: the time does not count
		{1, 24, 24, 26, 25},    // stopped when the push was due: the next one
		{1, 24, 18, 81, 73},    // stopped for days
		{1, 24, 0, 2, 2},       // stopped before it began
		{1, 24, 5, 5, 1},       // not stopped
		{1, 24, 30, 31, 2},     // late already before the stop
		{1, 0.25, 1.1, 9, 9.0}, // short periods begin again
	} {
		got := notHeard(day(c.since), time.Duration(c.period*float64(time.Hour)), day(c.down), day(c.up))
		if d := got.Sub(day(c.want)); d < -7*time.Minute || d > 7*time.Minute {
			t.Errorf("%+v: %s", c, got.Format("02 15:04"))
		}
	}
	if got := notHeard(day(1), time.Hour, time.Time{}, day(9)); !got.Equal(day(1)) {
		t.Errorf("an unknown stop moved the wait to %s", got)
	}
}
