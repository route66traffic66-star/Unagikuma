package engine

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/githubflyideas/unagikuma/internal/hostclock"
	"github.com/githubflyideas/unagikuma/internal/netscope"
	"github.com/githubflyideas/unagikuma/internal/notify"
	"github.com/githubflyideas/unagikuma/internal/probe"
	"github.com/githubflyideas/unagikuma/internal/tunables"
)

// stage plays an installation by hand: a clock that only moves when told
// to, checks whose results the test gives, and channels that write down
// what reaches them. Nothing runs at the same time, so a night takes no
// time and always goes the same way.
type stage struct {
	t      *testing.T
	e      *Engine
	now    time.Time
	sink   *stageSink
	cfg    Config
	mu     sync.Mutex
	got    map[string][]notify.Message           // per channel
	refuse map[string]func(*notify.Message) bool // per channel: true refuses the message
	down   map[string]bool                       // monitors whose check fails
	cut    bool                                  // nothing can be sent at present
}

type stageSink struct {
	*memSink
	states     map[string]StateRecord
	deliveries []DeliveryRecord
	decisions  []Decision
	windows    map[string]time.Time
}

func (s *stageSink) SaveState(r StateRecord)   { s.states[r.Name] = r }
func (s *stageSink) DeleteState(n string)      { delete(s.states, n) }
func (s *stageSink) Delivery(r DeliveryRecord) { s.deliveries = append(s.deliveries, r) }
func (s *stageSink) Decision(d Decision)       { s.decisions = append(s.decisions, d) }

func (s *stageSink) Windows(open map[string]time.Time) { s.windows = open }

// newStage starts at a time (UTC) with monitors that all pass, checked
// every ten seconds, and the channels named, in one policy that uses them
// in order. change may adapt the configuration.
func newStage(t *testing.T, at string, monitors, channels []string, change func(*Config), extra ...string) *stage {
	t.Helper()
	now, err := time.Parse("2006-01-02 15:04:05", at)
	if err != nil {
		t.Fatal(err)
	}
	s := &stage{t: t, now: now, sink: &stageSink{memSink: newMemSink(), states: map[string]StateRecord{}},
		got: map[string][]notify.Message{}, refuse: map[string]func(*notify.Message) bool{}, down: map[string]bool{}}
	set := map[string]string{"localnet.enabled": "off", "engine.first-round-delay": "0s", "suspend.recheck-spread": "0s", "notify.group-wait": "0s",
		"notify.daily-reminder": "off", "notify.daily-report": "off"}
	for _, kv := range extra {
		k, v, _ := strings.Cut(kv, "=")
		set[k] = v
	}
	ts, err := tunables.New(set)
	if err != nil {
		t.Fatal(err)
	}
	s.cfg = Config{Location: time.UTC, Tunables: ts, Channels: map[string]ChannelSpec{},
		Policies: map[string]PolicySpec{"default": {Name: "default", Chain: channels, Mode: DeliverFallback, Notify: DefaultNotifyPolicy(ts)}}}
	for _, c := range channels {
		s.cfg.Channels[c] = spec(c, "webhook")
	}
	for i, m := range monitors {
		s.cfg.Monitors = append(s.cfg.Monitors, MonitorSpec{Name: m, Title: m, DefHash: "d",
			Probe:    probe.Spec{Name: m, Type: "TCP", Target: "10.0.0." + string(rune('1'+i)) + ":80", Timeout: time.Second},
			Interval: 10 * time.Second, Attempts: 1, RecoverAttempts: 1})
	}
	if change != nil {
		change(&s.cfg)
	}
	s.start()
	return s
}

func (s *stage) start() {
	s.e = New(Deps{Sink: s.sink, Clock: func() time.Time { return s.now },
		HostClock: func() (hostclock.Reading, bool) { return hostclock.Reading{}, false },
		Gateways:  func() ([]netscope.Gateway, error) { return nil, nil },
		Send: func(_ context.Context, ch notify.Channel, m *notify.Message) notify.Attempt {
			s.mu.Lock()
			defer s.mu.Unlock()
			if no := s.refuse[ch.Name]; no != nil && no(m) {
				return notify.Attempt{Channel: ch.Name, Error: "503"}
			}
			s.got[ch.Name] = append(s.got[ch.Name], *m)
			return notify.Attempt{Channel: ch.Name, OK: true}
		}})
}

// begin installs the configuration; a test that restores something first
// calls it itself.
func (s *stage) begin() *stage {
	s.e.Apply(s.cfg)
	return s
}

// restart ends the process and starts another one from what was saved.
func (s *stage) restart(after time.Duration) {
	s.t.Helper()
	old, stopped := s.e, s.now
	s.now = s.now.Add(after)
	s.start()
	s.e.StoppedAt(stopped)
	var states []StateRecord
	for _, r := range s.sink.states {
		states = append(states, r)
	}
	var incs []*Incident
	for _, inc := range s.sink.incidents {
		c := inc
		incs = append(incs, &c)
	}
	var ins []*Intent
	for _, in := range old.intents {
		ins = append(ins, in)
	}
	s.e.Restore(states, incs, ins)
	s.e.RestoreWindows(s.sink.windows)
	s.e.Apply(s.cfg)
}

// check runs a monitor's due round now with the result set for it.
func (s *stage) check(name string) {
	s.e.onResult(s.result(s.started(name)))
}

// started takes a monitor's round from the schedule and starts it; its
// result comes when the test says so.
func (s *stage) started(name string) roundJob {
	s.e.sched.Remove(name)
	return s.e.startRound(name, s.e.monitors[name], s.e.states[name], s.now)
}

func (s *stage) result(j roundJob) roundResult {
	res := probe.Result{Vote: probe.VoteOK, Reason: probe.ReasonOK, Evidence: &probe.Evidence{}}
	if s.down[j.name] {
		res = probe.Result{Vote: probe.VoteFail, Reason: probe.ReasonConnRefused, Evidence: &probe.Evidence{}}
	}
	return roundResult{name: j.name, rt: j.rt, defHash: j.defHash, start: s.now, end: s.now, due: j.due, res: res}
}

// run lets time pass, a second at a time: the checks that are due, the
// periodic work and the deliveries.
func (s *stage) run(d time.Duration) {
	for end := s.now.Add(d); ; s.now = s.now.Add(time.Second) {
		for _, name := range s.e.sched.PopDue(s.now) {
			if m, rt := s.e.monitors[name], s.e.states[name]; m != nil && rt != nil && !m.Paused && !rt.Running {
				s.check(name)
			}
		}
		s.e.onTick()
		s.deliver()
		if !s.now.Before(end) {
			return
		}
	}
}

func (s *stage) deliver() {
	if s.cut {
		return
	}
	for range 20 {
		var wg sync.WaitGroup
		s.e.dispatchIntents(context.Background(), &wg)
		wg.Wait()
		if len(s.e.attempts) == 0 {
			return
		}
		for len(s.e.attempts) > 0 {
			s.e.onAttempt(<-s.e.attempts)
		}
	}
}

// kinds is what a channel has received, such as "PROBLEM:web".
func (s *stage) kinds(ch string) string {
	var out []string
	for _, m := range s.got[ch] {
		out = append(out, strings.TrimSuffix(m.Kind+":"+m.Monitor, ":"))
	}
	return strings.Join(out, " ")
}

func (s *stage) want(ch, kinds string) {
	s.t.Helper()
	if got := s.kinds(ch); got != kinds {
		for _, m := range s.got[ch] {
			if m.Monitor == "" {
				s.t.Logf("%s: %s", m.Kind, m.Body)
			}
		}
		s.t.Fatalf("at %s %s has received %q, want %q", s.now.Format("15:04:05"), ch, got, kinds)
	}
}

// wantAll is want for messages that go out together, in any order: sorted.
func (s *stage) wantAll(ch, kinds string) {
	s.t.Helper()
	got := strings.Fields(s.kinds(ch))
	slices.Sort(got)
	if strings.Join(got, " ") != kinds {
		s.t.Fatalf("at %s %s has received %q, want %q", s.now.Format("15:04:05"), ch, got, kinds)
	}
}

func (s *stage) edit(name string, f func(*MonitorSpec)) {
	s.cfg.Monitors = slices.Clone(s.cfg.Monitors)
	for i := range s.cfg.Monitors {
		if s.cfg.Monitors[i].Name == name {
			f(&s.cfg.Monitors[i])
		}
	}
	s.e.Apply(s.cfg)
}
