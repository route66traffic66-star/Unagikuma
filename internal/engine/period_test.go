package engine

import (
	"strings"
	"testing"
	"time"

	"github.com/githubflyideas/unagikuma/internal/notify"
	"github.com/githubflyideas/unagikuma/internal/schedule"
)

// office limits channels to working hours.
func office(channels ...string) func(*Config) {
	p, err := schedule.ParsePeriod("mon-fri 09:00-18:00")
	if err != nil {
		panic(err)
	}
	return func(c *Config) {
		for _, n := range channels {
			ch := c.Channels[n]
			ch.Period = &p
			c.Channels[n] = ch
		}
	}
}

// 2026-12-01 is a Tuesday.

// What fails at night is told in the morning when no channel may be used
// before, and is not booked as told until then.
func TestAProblemWaitsForTheFirstChannelInItsPeriod(t *testing.T) {
	s := newStage(t, "2026-12-01 03:00:00", []string{"web"}, []string{"ops"}, office("ops"), "notify.repeat=1h").begin()
	s.down["web"] = true
	s.run(5*time.Hour + 50*time.Minute)
	s.want("ops", "")
	if len(s.sink.deliveries) != 0 {
		t.Fatalf("booked as delivered: %+v", s.sink.deliveries)
	}
	if inc := s.e.byMonitor["web"]; inc.State.NotifyCount != 0 || inc.State.told() {
		t.Fatalf("counted: %+v", inc.State)
	}
	n := 0
	for _, ev := range s.sink.events {
		if ev.Data["msg"] == "not_notified_period" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d entries in the history, want one", n)
	}
	s.restart(time.Second)
	s.run(15 * time.Minute)
	s.want("ops", "PROBLEM:web")
	if m := s.got["ops"][0]; m.Count != 1 {
		t.Errorf("it is notification %d, want the first", m.Count)
	}
	if _, body := notify.Render(&s.got["ops"][0]); !strings.Contains(body, "Started: 2026-12-01 03:00:00") {
		t.Errorf("the start:\n%s", body)
	}
	s.run(time.Hour)
	s.want("ops", "PROBLEM:web REPEAT:web")
}

// What is over by the morning is not told.
func TestAProblemOfTheNightThatIsOverIsNotTold(t *testing.T) {
	s := newStage(t, "2026-12-01 03:00:00", []string{"web"}, []string{"ops"}, office("ops")).begin()
	s.down["web"] = true
	s.run(time.Hour)
	s.down["web"] = false
	s.run(6 * time.Hour)
	s.want("ops", "")
}

// Who heard of a problem in the evening hears in the morning that it was
// over at night, once.
func TestARecoveryWaitsForItsChannelsPeriod(t *testing.T) {
	s := newStage(t, "2026-12-01 17:50:00", []string{"web"}, []string{"ops"}, office("ops")).begin()
	s.down["web"] = true
	s.run(20 * time.Minute)
	s.want("ops", "PROBLEM:web")
	s.down["web"] = false
	s.run(8 * time.Hour)
	s.want("ops", "PROBLEM:web")
	s.restart(6*time.Hour + 30*time.Minute)
	s.run(30 * time.Minute)
	s.want("ops", "PROBLEM:web RECOVERY:web")
	_, body := notify.Render(&s.got["ops"][1])
	for _, want := range []string{"Started: 2026-12-01 17:50:00 (for 20m)", "Was down for 20m"} {
		if !strings.Contains(body, want) {
			t.Errorf("want %q in\n%s", want, body)
		}
	}
}

// It failed again before they heard that it was over.
func TestAWaitingRecoveryIsTakenBackWhenItFailsAgain(t *testing.T) {
	s := newStage(t, "2026-12-01 17:50:00", []string{"web"}, []string{"ops"}, office("ops")).begin()
	s.down["web"] = true
	s.run(20 * time.Minute)
	s.down["web"] = false
	s.run(5 * time.Minute)
	s.down["web"] = true
	s.run(15 * time.Hour)
	if got := s.kinds("ops"); strings.Contains(got, "RECOVERY") || strings.Count(got, ":web") != 2 {
		t.Fatalf("%q, want the problem of the evening and one in the morning", got)
	}
}

// The next channel of the chain takes what the first may not.
func TestAnotherChannelTakesWhatOneMayNotCarry(t *testing.T) {
	s := newStage(t, "2026-12-01 03:00:00", []string{"web"}, []string{"ops", "sms"}, office("ops")).begin()
	s.down["web"] = true
	s.run(time.Minute)
	s.want("ops", "")
	s.want("sms", "PROBLEM:web")
}

// A contact group whose members are all outside their hours is outside
// them as well: no channel has failed.
func TestAGroupOutsideItsHoursHasNotFailed(t *testing.T) {
	s := newStage(t, "2026-12-01 03:00:00", []string{"web"}, []string{"team"}, func(c *Config) {
		c.Channels["ann"], c.Channels["bob"], c.Channels["sys"] = spec("ann", "webhook"), spec("bob", "webhook"), spec("sys", "webhook")
		office("ann", "bob")(c)
		g := spec("team", "group")
		g.Members = []string{"ann", "bob"}
		c.Channels["team"] = g
		c.Policies["system"] = PolicySpec{Name: "system", Chain: []string{"sys"}, Notify: DefaultNotifyPolicy(c.Tunables)}
	}).begin()
	s.down["web"] = true
	s.run(time.Hour)
	s.want("sys", "")
	s.run(5 * time.Hour)
	s.want("ann", "PROBLEM:web")
	s.want("bob", "PROBLEM:web")
	s.want("sys", "")
}

// An escalation step that reaches nobody now does not hold up the next
// one, and one with nobody after it waits.
func TestEscalationPassesOverChannelsOutsideTheirHours(t *testing.T) {
	steps := func(c *Config) {
		c.Channels["lead"], c.Channels["boss"] = spec("lead", "webhook"), spec("boss", "webhook")
		p := c.Policies["default"]
		p.Escalate = []EscalationStep{{After: 10 * time.Minute, Channels: []string{"lead"}}, {After: time.Hour, Channels: []string{"boss"}}}
		c.Policies["default"] = p
		office("lead")(c)
	}
	s := newStage(t, "2026-12-01 03:00:00", []string{"web"}, []string{"ops"}, steps, "notify.repeat=24h").begin()
	s.down["web"] = true
	s.run(30 * time.Minute)
	s.want("lead", "")
	s.want("boss", "")
	s.run(40 * time.Minute)
	s.want("boss", "ESCALATE:web")

	s = newStage(t, "2026-12-01 08:45:00", []string{"web"}, []string{"ops"}, steps, "notify.repeat=24h").begin()
	s.down["web"] = true
	s.run(14 * time.Minute)
	s.want("lead", "")
	s.run(2 * time.Minute)
	s.want("lead", "ESCALATE:web")
	s.run(time.Hour)
	s.want("boss", "ESCALATE:web")
}

// A notice about the server itself waits as well.
func TestASystemNoticeWaitsForItsPeriod(t *testing.T) {
	s := newStage(t, "2026-12-01 03:00:00", []string{"web"}, []string{"ops"}, office("ops")).begin()
	s.e.StartupNotice(false, s.now.Add(-time.Hour))
	s.run(5 * time.Hour)
	s.want("ops", "")
	s.run(65 * time.Minute)
	s.want("ops", "SYSTEM")
}

// Taking the period away sends what waits for it.
func TestAChangedPeriodIsLookedAtAgain(t *testing.T) {
	s := newStage(t, "2026-12-01 03:00:00", []string{"web"}, []string{"ops"}, office("ops")).begin()
	s.down["web"] = true
	s.run(time.Hour)
	s.want("ops", "")
	s.cfg.Channels = map[string]ChannelSpec{"ops": spec("ops", "webhook")}
	s.e.Apply(s.cfg)
	s.run(time.Minute)
	s.want("ops", "PROBLEM:web")
}

// Many failures of one night are one summary in the morning.
func TestAStormOfTheNightIsOneSummaryInTheMorning(t *testing.T) {
	names := []string{"a", "b", "c", "d", "e", "f", "g", "h"}
	s := newStage(t, "2026-12-01 03:00:00", names, []string{"ops"}, office("ops"), "notify.coalesce-queue=5").begin()
	for _, n := range names {
		s.down[n] = true
	}
	s.run(time.Hour)
	s.want("ops", "")
	s.down["a"] = false
	s.run(5*time.Hour + 5*time.Minute)
	s.want("ops", "DIGEST")
	if b := s.got["ops"][0].Body; strings.Contains(b, "a:") || !strings.Contains(b, "h") {
		t.Errorf("a is back since four:\n%s", b)
	}
}
