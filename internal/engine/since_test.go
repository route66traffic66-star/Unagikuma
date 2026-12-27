package engine

import (
	"strings"
	"testing"
	"time"

	"github.com/githubflyideas/unagikuma/internal/notify"
	"github.com/githubflyideas/unagikuma/internal/probe"
)

// A failure is confirmed by several checks, and people are told when it
// began: with the first of them. "Started just now, for 0s" sent them to
// the wrong minute of their logs.
func TestAProblemBeganWithItsFirstFailedCheck(t *testing.T) {
	mons, names := twenty("10.0.0.5")
	mons = append(mons, svcOn("web", "10.0.0.6:80"))
	for i := range mons {
		mons[i].Attempts, mons[i].Interval, mons[i].Retry = 3, time.Minute, 20*time.Second
	}
	e, now := byHand(t, mons, newMemSink())
	at := func(vote probe.Vote, names ...string) {
		r := probe.Result{Vote: vote, Reason: probe.ReasonOK, Evidence: &probe.Evidence{}}
		if vote == probe.VoteFail {
			r.Reason = probe.ReasonConnRefused
		}
		for _, n := range names {
			e.onResult(roundResult{name: n, defHash: "d", start: *now, end: *now, due: *now, res: r})
		}
	}
	began := *now
	started := "Started: " + began.Format("2006-01-02 15:04:05") + " (for 40s)"
	for i := range 3 {
		if i > 0 {
			*now = now.Add(20 * time.Second)
		}
		at(probe.VoteFail, "web")
		at(probe.VoteFail, names...)
	}
	if inc := e.byMonitor["web"]; inc == nil || !inc.State.OpenedAt.Equal(*now) || !inc.State.Since().Equal(began) {
		t.Fatalf("web: %+v", inc)
	}
	e.releaseGroups(*now)
	for _, in := range e.pendingIntents() {
		if _, body := notify.Render(&in.Message); !strings.Contains(body, started) {
			t.Errorf("want %q in\n%s", started, body)
		}
	}
	toldAll(e)
	*now = now.Add(140 * time.Second)
	at(probe.VoteOK, "web")
	at(probe.VoteOK, names...)
	e.releaseGroups(*now)
	back := e.pendingIntents()
	if len(back) == 0 {
		t.Fatal("no recovery")
	}
	for _, in := range back {
		if _, body := notify.Render(&in.Message); in.Kind != "RECOVERY" || !strings.Contains(body, "Was down for 3m;") {
			t.Errorf("%s: want 3m in\n%s", in.Kind, body)
		}
	}
	// The next failure is one of its own.
	*now = now.Add(24 * time.Hour)
	e.advanceIncidents(*now)
	at(probe.VoteFail, "web")
	again := *now
	for range 2 {
		*now = now.Add(20 * time.Second)
		at(probe.VoteFail, "web")
	}
	if inc := e.byMonitor["web"]; inc == nil || !inc.State.Since().Equal(again) {
		t.Fatalf("the next failure of web: %+v", inc)
	}
}

// The same for a service that answers too slowly.
func TestSlownessBeganWithTheFirstSlowCheck(t *testing.T) {
	m := svcOn("web", "10.0.0.6:80")
	m.Attempts, m.SlowAfter = 3, time.Second
	e, now := byHand(t, []MonitorSpec{m}, newMemSink())
	pol := e.cfg.Policies["default"]
	pol.Notify.NotifyDegraded, pol.Notify.DegradedMax = true, 1
	e.cfg.Policies["default"] = pol
	round := func(latency time.Duration) {
		e.onResult(roundResult{name: "web", defHash: "d", start: *now, end: *now, due: *now,
			res: probe.Result{Vote: probe.VoteOK, Reason: probe.ReasonOK, Latency: latency, Evidence: &probe.Evidence{}}})
		*now = now.Add(20 * time.Second)
	}
	round(2 * time.Second)
	round(10 * time.Millisecond) // over again: does not count
	began := *now
	for range 3 {
		round(2 * time.Second)
	}
	if inc := e.lowByMon["web"]; inc == nil || !inc.State.Since().Equal(began) {
		t.Fatalf("slow since %v: %+v", began, inc)
	}
}
