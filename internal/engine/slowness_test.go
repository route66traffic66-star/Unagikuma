package engine

import (
	"strings"
	"testing"
	"time"

	"github.com/githubflyideas/unagikuma/internal/notify"
	"github.com/githubflyideas/unagikuma/internal/probe"
)

// slowly runs an engine with one monitor by hand: rounds answers after
// latency, n times, and told are the titles and texts sent meanwhile.
func slowly(t *testing.T, change func(m *MonitorSpec, p *PolicySpec)) (rounds func(n int, r probe.Result), told func() []string) {
	t.Helper()
	m := svcOn("web", "10.0.0.6:80")
	m.Attempts, m.RecoverAttempts, m.SlowAfter = 3, 2, time.Second
	pol := PolicySpec{}
	if change != nil {
		change(&m, &pol)
	}
	e, now := byHand(t, []MonitorSpec{m}, newMemSink())
	p := e.cfg.Policies["default"]
	p.Notify.NotifyDegraded = pol.Notify.NotifyDegraded
	e.cfg.Policies["default"] = p
	rounds = func(n int, r probe.Result) {
		r.Evidence = &probe.Evidence{}
		if r.Reason == "" {
			r.Reason = probe.ReasonOK
		}
		for range n {
			*now = now.Add(20 * time.Second)
			e.advanceIncidents(*now)
			e.onResult(roundResult{name: "web", defHash: "d", start: *now, end: *now, due: *now, res: r})
		}
	}
	return rounds, func() (out []string) {
		e.releaseGroups(*now)
		for _, in := range e.pendingIntents() {
			title, body := notify.Render(&in.Message)
			out = append(out, title+"\n"+body)
		}
		toldAll(e)
		return out
	}
}

func after(d time.Duration) probe.Result { return probe.Result{Vote: probe.VoteOK, Latency: d} }

func asked(m *MonitorSpec, _ *PolicySpec) { m.NotifyDegraded = "yes" }

// A service that answers, but too slowly, is told when somebody asked for
// it: once, with the time it took and the limit, and once when it is over.
// Shortening the timeout was the only way, and that made it a failure.
func TestASlowServiceIsToldWhenAskedFor(t *testing.T) {
	for name, change := range map[string]func(*MonitorSpec, *PolicySpec){
		"the monitor asks": asked,
		"its policy asks":  func(_ *MonitorSpec, p *PolicySpec) { p.Notify.NotifyDegraded = true },
	} {
		t.Run(name, func(t *testing.T) {
			rounds, told := slowly(t, change)
			rounds(1, after(10*time.Millisecond))
			rounds(2, after(2400*time.Millisecond))
			if got := told(); len(got) != 0 {
				t.Fatalf("told before it was confirmed: %q", got)
			}
			rounds(20, after(2400*time.Millisecond))
			got := told()
			if len(got) != 1 {
				t.Fatalf("%d messages: %q", len(got), got)
			}
			for _, want := range []string{"🟡", "Problem: ", "DEGRADED", "Answers too slowly", "answered in 2.4s, limit 1s"} {
				if !strings.Contains(got[0], want) {
					t.Errorf("%q is missing in\n%s", want, got[0])
				}
			}
			if strings.Contains(got[0], "failure") || strings.Contains(got[0], "reason.") {
				t.Errorf("not a failure, and no raw key:\n%s", got[0])
			}
			rounds(1, after(10*time.Millisecond))
			if got := told(); len(got) != 0 {
				t.Fatalf("one quick answer is not the end: %q", got)
			}
			rounds(1, after(10*time.Millisecond))
			got = told()
			if len(got) != 1 || !strings.Contains(got[0], "Recovered") || !strings.Contains(got[0], "Was slow or degraded for") {
				t.Fatalf("the end: %q", got)
			}
		})
	}
}

// Nothing changes for who did not ask, and a monitor can opt out of what
// its policy says.
func TestASlowServiceIsOnlyShownOtherwise(t *testing.T) {
	for name, change := range map[string]func(*MonitorSpec, *PolicySpec){
		"nobody asked":          nil,
		"the monitor says no":   func(m *MonitorSpec, p *PolicySpec) { p.Notify.NotifyDegraded, m.NotifyDegraded = true, "no" },
		"there is no threshold": func(m *MonitorSpec, _ *PolicySpec) { m.NotifyDegraded, m.SlowAfter = "yes", 0 },
	} {
		t.Run(name, func(t *testing.T) {
			rounds, told := slowly(t, change)
			rounds(10, after(2*time.Second))
			rounds(3, after(time.Millisecond))
			if got := told(); len(got) != 0 {
				t.Fatalf("told: %q", got)
			}
		})
	}
}

// A service around its limit, and a single lost packet, tell nobody; one
// that goes on and off is one message and one word at its end.
func TestASlowServiceAroundItsLimitIsQuiet(t *testing.T) {
	rounds, told := slowly(t, asked)
	for range 20 {
		rounds(2, after(2*time.Second))
		rounds(1, after(10*time.Millisecond))
		rounds(1, probe.Result{Vote: probe.VoteOK, Degraded: true, Detail: "2/3 replies, avg 3 ms"})
		rounds(1, after(10*time.Millisecond))
	}
	if got := told(); len(got) != 0 {
		t.Fatalf("told: %q", got)
	}
	n := 0
	for range 6 {
		rounds(3, after(2*time.Second))
		rounds(2, after(10*time.Millisecond))
		n += len(told())
	}
	if n > 2 {
		t.Fatalf("%d messages about a service that goes on and off", n)
	}
}

// What was slow and goes down is a failure: that is told, and not that it
// is no longer slow.
func TestASlowServiceThatGoesDownIsAFailure(t *testing.T) {
	rounds, told := slowly(t, asked)
	rounds(3, after(2*time.Second))
	if got := told(); len(got) != 1 {
		t.Fatalf("slow: %q", got)
	}
	refused := probe.Result{Vote: probe.VoteFail, Reason: probe.ReasonConnRefused}
	rounds(1, refused) // a failure that is not confirmed changes nothing
	rounds(6, after(2*time.Second))
	if got := told(); len(got) != 0 {
		t.Fatalf("slow, told a second time: %q", got)
	}
	rounds(3, refused)
	got := told()
	if len(got) != 1 || !strings.Contains(got[0], "CRITICAL") {
		t.Fatalf("down: %q", got)
	}
	rounds(3, after(10*time.Millisecond))
	got = told()
	if len(got) != 1 || !strings.Contains(got[0], "Was down for") {
		t.Fatalf("back: %q", got)
	}
}

// The other things a check can find wrong with a service that works.
func TestAWarningSaysWhatItIs(t *testing.T) {
	rounds, told := slowly(t, asked)
	rounds(3, probe.Result{Vote: probe.VoteOK, Degraded: true, Detail: "96%, limit >90%"})
	got := told()
	if len(got) != 1 || !strings.Contains(got[0], "Works, but with a warning — 96%, limit >90%") {
		t.Fatalf("%q", got)
	}
}

// Services of one machine that are slow together are one message, which
// says that they are slow and not that they are down.
func TestSlowServicesOfOneMachineAreOneMessage(t *testing.T) {
	mons, names := twenty("10.0.0.5")
	for i := range mons {
		mons[i].Attempts, mons[i].SlowAfter, mons[i].NotifyDegraded = 1, time.Second, "yes"
	}
	e, now := byHand(t, mons, newMemSink())
	at := func(d time.Duration) string {
		*now = now.Add(20 * time.Second)
		for _, n := range names {
			r := after(d)
			r.Reason, r.Evidence = probe.ReasonOK, &probe.Evidence{}
			e.onResult(roundResult{name: n, defHash: "d", start: *now, end: *now, due: *now, res: r})
		}
		e.releaseGroups(now.Add(time.Minute))
		in := e.pendingIntents()
		if len(in) != 1 {
			t.Fatalf("%d messages", len(in))
		}
		title, body := notify.Render(&in[0].Message)
		toldAll(e)
		return title + "\n" + body
	}
	if got := at(2 * time.Second); !strings.Contains(got, "10.0.0.5 — 20 services slow or degraded") || strings.Contains(got, "down") {
		t.Errorf("slow:\n%s", got)
	}
	if got := at(time.Millisecond); !strings.Contains(got, "all 20 services are back") || strings.Contains(got, "down") {
		t.Errorf("over:\n%s", got)
	}
}

// A flood of them has a summary with the same words.
func TestASummaryOfSlowServices(t *testing.T) {
	q := func(kind string, slow bool, names ...string) (out []*Intent) {
		for _, n := range names {
			out = append(out, &Intent{Kind: kind, Message: notify.Message{Kind: kind, Monitor: n, Lang: "en", Slow: slow}})
		}
		return out
	}
	e, _ := byHand(t, nil, newMemSink())
	title, status, _ := e.summary(append(q("PROBLEM", true, "a", "b", "c"), q("RECOVERY", true, "c")...))
	if title != "Services slow or degraded: 2" || status != StatusDegraded {
		t.Errorf("%q %q", title, status)
	}
	title, _, _ = e.summary(append(q("PROBLEM", true, "a", "b", "c"), q("PROBLEM", false, "c", "d")...))
	if title != "Services failing: 2 — please act now" {
		t.Errorf("%q", title)
	}
}
