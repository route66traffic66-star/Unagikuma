package engine

import (
	"testing"
	"time"

	"github.com/githubflyideas/unagikuma/internal/netscope"
	"github.com/githubflyideas/unagikuma/internal/probe"
)

// The gateway is watched because the traffic goes through it. A gateway
// that stops answering ping while the traffic goes on has not failed, and
// nobody set up a check for its manners: no alert. A gateway that takes the
// traffic with it, and a ping somebody set up, are alerted on as before.
func TestAGatewayThatIgnoresPingIsNoFailure(t *testing.T) {
	const gw, site = "198.51.100.1", "203.0.113.5:443"
	silent := probe.Result{Vote: probe.VoteFail, Reason: probe.ReasonTimeout, Detail: "no reply to 1 echo requests", Evidence: &probe.Evidence{Peer: gw}}
	refused := probe.Result{Vote: probe.VoteFail, Reason: probe.ReasonHostUnreachable, Alive: true, Detail: "ICMP destination unreachable (code 1) from " + gw, Evidence: &probe.Evidence{Peer: gw}}
	unreachable := refused
	unreachable.Alive = false // a router on the way says so
	for name, c := range map[string]struct {
		res   probe.Result
		since time.Duration // the last answer from behind the gateway
		dead  bool          // the self-check after the ping reached nothing
		own   bool          // a ping the user set up
		down  bool
	}{
		"traffic passes":                       {res: silent, since: 20 * time.Second},
		"it answers that it takes no ping":     {res: refused, since: time.Hour},
		"traffic stopped":                      {res: silent, since: 5 * time.Minute, down: true},
		"nothing answers any more":             {res: silent, since: 20 * time.Second, dead: true, down: true},
		"another router says it is gone":       {res: unreachable, since: 5 * time.Minute, down: true},
		"a ping of the user's, traffic passes": {res: silent, since: 20 * time.Second, own: true, down: true},
	} {
		gateway := MonitorSpec{Name: "lan-gateway", Title: "LAN gateway", DefHash: "d", Policy: "default", Interval: time.Minute, Attempts: 1, RecoverAttempts: 1,
			Scope: netscope.LAN, Address: gw, Ping: true, Gateway: !c.own, Probe: probe.Spec{Name: "lan-gateway", Type: "PING", Target: gw, Timeout: time.Second}}
		e, now := byHand(t, []MonitorSpec{gateway, svcOn("web", site)}, newMemSink())
		run := func(name string, r probe.Result, dead bool) {
			e.onResult(roundResult{name: name, defHash: "d", start: now.Add(-time.Second), end: *now, due: *now, res: r, gateLocal: dead})
		}
		run("web", probe.Result{Vote: probe.VoteOK, Reason: probe.ReasonOK, Evidence: &probe.Evidence{Peer: site}}, false)
		run("lan-gateway", probe.Result{Vote: probe.VoteOK, Reason: probe.ReasonOK, Evidence: &probe.Evidence{Peer: gw}}, false)
		*now = now.Add(c.since)
		run("lan-gateway", c.res, c.dead)
		r := e.states["lan-gateway"]
		if down := r.State.Avail == StatusCritical; down != c.down {
			t.Errorf("%s: down %v, want %v (%s, %s)", name, down, c.down, r.LastReason, r.LastDetail)
		}
		if got := len(e.intents) > 0; got != c.down {
			t.Errorf("%s: alerted %v, want %v", name, got, c.down)
		}
		if !c.down && r.LastDetail == c.res.Detail {
			t.Errorf("%s: the result does not say why it counts as working: %q", name, r.LastDetail)
		}
	}
}

// Failing for real first, it is over as soon as traffic passes again, even
// when the gateway never answers a ping any more.
func TestAGatewayIsBackWithItsTraffic(t *testing.T) {
	const gw, site = "198.51.100.1", "203.0.113.5:443"
	gateway := MonitorSpec{Name: "lan-gateway", Title: "LAN gateway", DefHash: "d", Policy: "default", Interval: time.Minute, Attempts: 1, RecoverAttempts: 1,
		Scope: netscope.LAN, Address: gw, Ping: true, Gateway: true, Probe: probe.Spec{Name: "lan-gateway", Type: "PING", Target: gw, Timeout: time.Second}}
	e, now := byHand(t, []MonitorSpec{gateway, svcOn("web", site)}, newMemSink())
	silent := probe.Result{Vote: probe.VoteFail, Reason: probe.ReasonTimeout, Evidence: &probe.Evidence{Peer: gw}}
	run := func(name string, r probe.Result) {
		e.onResult(roundResult{name: name, defHash: "d", start: now.Add(-time.Second), end: *now, due: *now, res: r})
	}
	run("lan-gateway", silent)
	if e.states["lan-gateway"].State.Avail != StatusCritical {
		t.Fatal("no traffic was ever seen, so its silence is all there is to go by")
	}
	*now = now.Add(time.Minute)
	run("web", probe.Result{Vote: probe.VoteOK, Reason: probe.ReasonOK, Evidence: &probe.Evidence{Peer: site}})
	run("lan-gateway", silent)
	if s := e.states["lan-gateway"].State.Avail; s != StatusOK {
		t.Fatalf("traffic passes, and the gateway is %s", s)
	}
}
