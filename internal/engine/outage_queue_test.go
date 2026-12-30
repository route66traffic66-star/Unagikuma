package engine

import (
	"strings"
	"testing"
	"time"

	"github.com/githubflyideas/unagikuma/internal/notify"
)

// cutOff is a stage whose internet line is cut: nothing can be sent, and
// the outage hides web (on the internet). nas and printer are in the house.
func cutOff(t *testing.T, before func(s *stage)) *stage {
	s := newStage(t, "2026-12-01 10:00:00", []string{"web", "nas", "printer"}, []string{"ops"}, nil).begin()
	s.run(30 * time.Second)
	if before != nil {
		before(s)
	}
	s.cut = true
	s.e.outageSeen = map[string]bool{"web": true}
	s.e.openSystem(SystemLocalNetwork, s.now, "the internet line")
	return s
}

func (s *stage) lineBack() {
	s.cut = false
	s.e.onLocalNet(LocalNetEvent{Anomaly: Anomaly{Kind: AnomalyUplink, Since: s.now.Add(-time.Minute)}}, s.now)
}

// A machine in the office that breaks while the internet line is out is
// told when the line is back, and one that is fine again as well: the
// outage had nothing to do with either.
func TestWhatHappenedInTheHouseIsToldAfterAnOutage(t *testing.T) {
	s := cutOff(t, func(s *stage) {
		s.down["printer"] = true
		s.run(20 * time.Second)
		s.want("ops", "PROBLEM:printer")
	})
	s.run(20 * time.Second)
	s.down["nas"], s.down["printer"] = true, false
	s.run(40 * time.Second)
	s.lineBack()
	s.run(5 * time.Second)
	s.wantAll("ops", "PROBLEM:nas PROBLEM:printer RECOVERY:printer")
}

// What the outage hid is checked again first: fine, nothing is said of it;
// still failing, it is told then, once.
func TestWhatTheOutageHidIsToldOnlyIfItStillFails(t *testing.T) {
	for _, fails := range []bool{false, true} {
		s := cutOff(t, func(s *stage) { s.cut, s.down["web"] = true, true; s.run(20 * time.Second) })
		s.run(20 * time.Second)
		s.down["web"] = fails
		s.lineBack()
		if s.e.byMonitor["web"].State.NotifyCount != 0 {
			t.Fatal("the notice nobody got still counts")
		}
		s.run(2 * time.Minute)
		if fails {
			s.want("ops", "PROBLEM:web")
			if title, _ := notify.Render(&s.got["ops"][0]); !strings.Contains(title, "1 of") {
				t.Errorf("it is told as %q", title)
			}
		} else {
			s.want("ops", "")
		}
	}
}

// A channel in the house had it already: the others get it too.
func TestANoticeSomeoneGotIsSentOnAfterAnOutage(t *testing.T) {
	s := newStage(t, "2026-12-01 10:00:00", []string{"web"}, []string{"house", "ops"}, func(c *Config) {
		p := c.Policies["default"]
		p.Mode = DeliverAll
		c.Policies["default"] = p
	}).begin()
	s.run(30 * time.Second)
	s.cut, s.down["web"] = true, true
	s.run(20 * time.Second)
	for _, in := range s.e.intents {
		in.Delivery.Begin(0)
		in.Delivery.Finish(0, true, "", s.now, 3, time.Second)
	}
	s.e.outageSeen = map[string]bool{"web": true}
	s.e.openSystem(SystemLocalNetwork, s.now, "the internet line")
	s.lineBack()
	s.run(30 * time.Second)
	s.want("house", "")
	s.want("ops", "PROBLEM:web")
}

// An escalation that was queued is sent once it is due again.
func TestAnEscalationQueuedInAnOutageIsNotLost(t *testing.T) {
	s := newStage(t, "2026-12-01 10:00:00", []string{"web"}, []string{"ops", "boss"}, func(c *Config) {
		p := c.Policies["default"]
		p.Chain, p.Escalate = []string{"ops"}, []EscalationStep{{After: 5 * time.Minute, Channels: []string{"boss"}}}
		c.Policies["default"] = p
	}).begin()
	s.run(30 * time.Second)
	s.down["web"] = true
	s.run(4 * time.Minute)
	s.want("ops", "PROBLEM:web")
	s.cut = true
	s.e.outageSeen = map[string]bool{"web": true}
	s.e.openSystem(SystemLocalNetwork, s.now, "the internet line")
	s.run(4 * time.Minute)
	s.lineBack()
	s.run(time.Minute)
	s.want("boss", "ESCALATE:web")
}
