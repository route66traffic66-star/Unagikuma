package engine

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/githubflyideas/unagikuma/internal/notify"
)

// twoChannels sends everything to slow, one message a minute, and to fast.
func twoChannels(t *testing.T, monitors []string, extra ...string) *stage {
	return newStage(t, "2026-12-01 10:00:00", monitors, []string{"slow", "fast"}, func(c *Config) {
		p := c.Policies["default"]
		p.Mode = DeliverAll
		c.Policies["default"] = p
		slow := c.Channels["slow"]
		slow.Rate = 1.0 / 60
		c.Channels["slow"] = slow
	}, extra...).begin()
}

// Whoever heard of a problem hears that it is over, also while another
// channel waits for its turn; that one, which has heard nothing, is not
// told of a problem that is over.
func TestAChannelThatHeardOfItHearsOfItsEnd(t *testing.T) {
	s := twoChannels(t, []string{"web", "db"})
	s.run(20 * time.Second)
	s.down["web"] = true
	s.run(10 * time.Second)
	s.down["db"] = true
	s.run(10 * time.Second)
	s.want("slow", "PROBLEM:web")
	s.want("fast", "PROBLEM:web PROBLEM:db")
	s.down["db"] = false
	s.run(11 * time.Second)
	s.want("fast", "PROBLEM:web PROBLEM:db RECOVERY:db")
	s.run(3 * time.Minute)
	s.want("slow", "PROBLEM:web RECOVERY:db")
	if inc := s.e.system[SystemAllFailed]; inc != nil {
		t.Errorf("a channel is said to be broken: %+v", inc)
	}
}

// Both channels have it, one still waits for a second problem: it is over
// for both.
func TestANoticeNobodyGotIsTakenBack(t *testing.T) {
	s := twoChannels(t, []string{"web", "db"})
	fast := s.cfg.Channels["fast"]
	fast.Rate = 1.0 / 60
	s.cfg.Channels["fast"] = fast
	s.e.Apply(s.cfg)
	s.run(20 * time.Second)
	s.down["web"] = true
	s.run(10 * time.Second)
	s.down["db"] = true
	s.run(10 * time.Second)
	s.down["db"] = false
	s.run(3 * time.Minute)
	s.want("slow", "PROBLEM:web")
	s.want("fast", "PROBLEM:web")
}

// A summary is for the channels that have not had the notices: the one
// that got each of them is not told again.
func TestASummaryIsForTheChannelsStillWaiting(t *testing.T) {
	var names []string
	for i := range 8 {
		names = append(names, fmt.Sprintf("m%d", i+1))
	}
	s := twoChannels(t, names)
	s.run(20 * time.Second)
	for _, n := range names {
		s.down[n] = true
	}
	s.run(5 * time.Minute)
	s.wantAll("fast", "PROBLEM:m1 PROBLEM:m2 PROBLEM:m3 PROBLEM:m4 PROBLEM:m5 PROBLEM:m6 PROBLEM:m7 PROBLEM:m8")
	got := s.got["slow"]
	singly := len(got) - 1
	if singly < 1 || singly > 4 || got[singly].Kind != "DIGEST" || strings.Count(got[singly].Body, "Problem: m") != 8-singly {
		t.Fatalf("slow has received %s: %s", s.kinds("slow"), got[singly].Body)
	}
	for _, d := range s.sink.deliveries {
		if !d.OK {
			t.Errorf("a delivery failed: %+v", d)
		}
	}
	// All is well again: the busy channel gets one summary of that as well.
	for _, n := range names {
		s.down[n] = false
	}
	s.run(5 * time.Minute)
	s.wantAll("fast", "PROBLEM:m1 PROBLEM:m2 PROBLEM:m3 PROBLEM:m4 PROBLEM:m5 PROBLEM:m6 PROBLEM:m7 PROBLEM:m8 "+
		"RECOVERY:m1 RECOVERY:m2 RECOVERY:m3 RECOVERY:m4 RECOVERY:m5 RECOVERY:m6 RECOVERY:m7 RECOVERY:m8")
	if got := s.got["slow"]; got[len(got)-1].Kind != "DIGEST" || got[len(got)-1].Status != StatusOK {
		t.Fatalf("slow has received %s", s.kinds("slow"))
	}
}

// closed makes a channel refuse everything, or take it again.
func (s *stage) closed(ch string, yes bool) {
	s.refuse[ch] = func(*notify.Message) bool { return yes }
}

// A recovery no channel takes is sent once one works again: without it
// people think the service is still down.
func TestARecoveryIsSentOnceTheChannelWorksAgain(t *testing.T) {
	for _, restart := range []bool{false, true} {
		s := newStage(t, "2026-12-01 10:00:00", []string{"web"}, []string{"ops"}, nil).begin()
		s.run(20 * time.Second)
		s.down["web"] = true
		s.run(10 * time.Second)
		s.want("ops", "PROBLEM:web")
		s.closed("ops", true)
		s.down["web"] = false
		s.run(20 * time.Minute)
		s.want("ops", "PROBLEM:web")
		if restart {
			s.restart(time.Minute)
		}
		s.closed("ops", false)
		s.run(17 * time.Minute)
		s.run(24 * time.Hour)
		var m notify.Message
		n := 0
		for _, got := range s.got["ops"] {
			if got.Kind == "RECOVERY" {
				m, n = got, n+1
			}
		}
		if n != 1 {
			t.Fatalf("ops has received %s", s.kinds("ops"))
		}
		if m.Delayed < 20*time.Minute || m.Duration > time.Minute {
			t.Errorf("it is told as %s late, down for %s", m.Delayed, m.Duration)
		}
	}
}

// Down again meanwhile, the recovery is not sent any more.
func TestARecoveryNoChannelTookIsTakenBackWhenItFailsAgain(t *testing.T) {
	s := newStage(t, "2026-12-01 10:00:00", []string{"web"}, []string{"ops"}, nil).begin()
	s.run(20 * time.Second)
	s.down["web"] = true
	s.run(10 * time.Second)
	s.closed("ops", true)
	s.down["web"] = false
	s.run(time.Minute)
	s.down["web"] = true
	s.run(10 * time.Second)
	s.closed("ops", false)
	s.run(10 * time.Minute)
	s.down["web"] = false
	s.run(10 * time.Minute)
	s.want("ops", "PROBLEM:web REOPEN:web RECOVERY:web")
}

// It is given up after a day, and the system channels are told of it once.
func TestARecoveryIsGivenUpAfterADay(t *testing.T) {
	s := newStage(t, "2026-12-01 10:00:00", []string{"web"}, []string{"ops", "admin"}, func(c *Config) {
		p := c.Policies["default"]
		p.Chain, p.OnFail = []string{"ops"}, [][]string{{"admin"}}
		c.Policies["default"] = p
	}).begin()
	s.run(20 * time.Second)
	s.down["web"] = true
	s.run(10 * time.Second)
	s.closed("ops", true)
	s.down["web"] = false
	s.run(26 * time.Hour)
	s.closed("ops", false)
	s.run(2 * time.Hour)
	s.want("ops", "PROBLEM:web")
	s.want("admin", "RECOVERY:web")
	n := 0
	for _, d := range s.sink.deliveries {
		if d.Kind == "RECOVERY" {
			n++
		}
	}
	if n < 20 || n > 60 {
		t.Errorf("tried %d times in a day", n)
	}
}

// A summary no channel takes is not lost either.
func TestASummaryIsSentOnceTheChannelWorksAgain(t *testing.T) {
	var names []string
	for i := range 8 {
		names = append(names, fmt.Sprintf("m%d", i+1))
	}
	s := newStage(t, "2026-12-01 10:00:00", names, []string{"ops"}, func(c *Config) {
		ops := c.Channels["ops"]
		ops.Rate = 1.0 / 60
		c.Channels["ops"] = ops
	}, "notify.coalesce-queue=5").begin()
	s.run(20 * time.Second)
	s.closed("ops", true)
	for _, n := range names {
		s.down[n] = true
	}
	s.run(10 * time.Minute)
	s.closed("ops", false)
	s.run(15 * time.Minute)
	told := map[string]int{}
	for _, m := range s.got["ops"] {
		for _, n := range names {
			if m.Monitor == n || strings.Contains(m.Body, "Problem: "+n+" ") {
				told[n]++
			}
		}
	}
	for _, n := range names {
		if told[n] != 1 {
			t.Errorf("%s is told %d times: %s", n, told[n], s.kinds("ops"))
		}
	}
}
