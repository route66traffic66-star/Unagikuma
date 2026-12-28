package engine

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/githubflyideas/unagikuma/internal/notify"
	"github.com/githubflyideas/unagikuma/internal/probe"
	"github.com/githubflyideas/unagikuma/internal/tunables"
)

// A storm of notices becomes summaries that say what kind of problem it
// is: services for their owners, names failing to resolve for the network
// team (to its own channel when the policy names one). Targets that do not
// answer are never blamed on an address block: they stay with the services.
func TestDigestTellsNetworkFromServices(t *testing.T) {
	for _, withNetwork := range []bool{false, true} {
		var sent []*Intent
		sink := &recordSink{memSink: newMemSink(), saved: &sent}
		e := New(Deps{Sink: sink})
		ts, _ := tunables.New(map[string]string{"notify.coalesce-queue": "3"})
		pol := PolicySpec{Name: "default", Chain: []string{"ops"}, Mode: DeliverFallback, Notify: DefaultNotifyPolicy(ts)}
		if withNetwork {
			pol.Network = []string{"netadmin"}
		}
		log := func(n string) ChannelSpec { return ChannelSpec{Channel: notify.Channel{Name: n, Kind: "log"}} }
		e.cfg = Config{Tunables: ts, Location: time.UTC, Policies: map[string]PolicySpec{"default": pol},
			Channels: map[string]ChannelSpec{"ops": log("ops"), "netadmin": log("netadmin")}}
		mon := func(name, reason, domain string) {
			e.states[name] = &monRuntime{LastReason: reason, Domain: domain}
			e.enqueue(&Intent{IncidentID: int64(len(e.states)), Kind: "PROBLEM", Policy: "default", CreatedAt: t0, DueAt: t0,
				Message: notify.Message{Kind: "PROBLEM", Monitor: name, Title: name}})
		}
		for _, n := range []string{"db1", "db2", "db3", "db4"} {
			mon(n, probe.ReasonTimeout, "4:10.0.3.0/24") // one block, no answer: still services
		}
		for _, n := range []string{"a", "b", "c"} {
			mon(n, probe.ReasonDNSResolve, "n:"+n+".example") // names do not resolve
		}
		mon("shop", probe.ReasonHTTPStatus, "4:203.0.113.0/24") // a service answering wrong
		mon("api", probe.ReasonTimeout, "4:198.51.100.0/24")    // alone in its segment: a service
		sent = nil
		e.coalesce(t0.Add(time.Minute))

		var digests []*Intent
		for _, in := range sent {
			if in.Kind == "DIGEST" && in.State == IntentPending {
				digests = append(digests, in)
			}
		}
		want := 1
		if withNetwork {
			want = 2
		}
		if len(digests) != want {
			t.Fatalf("network=%v: %d digests", withNetwork, len(digests))
		}
		svc := digests[0]
		if !strings.Contains(svc.Message.Title, "Services failing: 6") || !strings.Contains(svc.Message.Body, "shop") || !strings.Contains(svc.Message.Body, "db4") {
			t.Errorf("network=%v: service digest %q / %q", withNetwork, svc.Message.Title, svc.Message.Body)
		}
		net := svc
		if withNetwork {
			net = digests[1]
			if len(net.Chain) != 1 || net.Chain[0] != "netadmin" || strings.Contains(svc.Message.Body, "example") || strings.Contains(net.Message.Body, "db1") {
				t.Errorf("the network summary goes to netadmin only: %v / %q", net.Chain, svc.Message.Body)
			}
		}
		if strings.Contains(net.Message.Body, "10.0.3.0/24") || !strings.Contains(net.Message.Body, "DNS") {
			t.Errorf("network=%v: network causes %q", withNetwork, net.Message.Body)
		}
		if strings.Index(svc.Message.Body, "shop") > strings.Index(svc.Message.Body, "DNS") && !withNetwork {
			t.Errorf("services must come first: %q", svc.Message.Body)
		}
	}
}

// digestsOf are the summaries that wait to be sent.
func digestsOf(e *Engine) (out []*Intent) {
	for _, in := range e.pendingIntents() {
		if in.Kind == "DIGEST" {
			out = append(out, in)
		}
	}
	return out
}

// toldAll delivers what waits, as a channel that works would.
func toldAll(e *Engine) {
	e.releaseGroups(e.now())
	for _, in := range e.pendingIntents() {
		if in.held.IsZero() {
			e.credit(in)
			delete(e.intents, in.ID)
		}
	}
}

// A summary of services that are fine again says so. Its title asked to
// act now, and counted messages where people read services.
func TestDigestOfRecoveriesIsNoAlarm(t *testing.T) {
	var mons []MonitorSpec
	var names []string
	for i := range 14 { // each on a machine of its own
		names = append(names, fmt.Sprintf("web%02d", i))
		mons = append(mons, svcOn(names[i], fmt.Sprintf("10.0.%d.5:80", i)))
	}
	db, dbs := twenty("10.9.9.9") // 20 services on one machine
	mons = append(mons, db...)

	e, now := byHand(t, mons, newMemSink())
	for _, n := range names { // told one by one
		failNow(e, n)
		toldAll(e)
		*now = now.Add(time.Minute)
	}
	failNow(e, dbs...)
	toldAll(e)
	*now = now.Add(5 * time.Minute)

	backNow(e, names...)
	backNow(e, dbs...)
	e.releaseGroups(e.now())
	e.coalesce(e.now())
	d := onlyIntent(t, e)
	title, body := notify.Render(&d.Message)
	if d.Kind != "DIGEST" || strings.Contains(title, "failing") || strings.Contains(title, "act now") || !strings.Contains(title, "34") || !strings.HasPrefix(title, "🟢") {
		t.Fatalf("34 services are back, and the title is %q", title)
	}
	if d.Message.Status != StatusOK || d.Message.Priority != "low" {
		t.Fatalf("recovery-only digest should have status=%q priority=%q, got status=%q priority=%q", StatusOK, "low", d.Message.Status, d.Message.Priority)
	}
	for _, want := range append([]string{"all 20 services are back"}, names...) {
		if !strings.Contains(body, want) {
			t.Errorf("%q is not in the summary:\n%s", want, body)
		}
	}
	if len(d.Covers) != 0 {
		t.Errorf("a summary of recoveries counts as telling the failures %v", d.Covers)
	}
}

// Failures and recoveries in one queue: the title counts both, a service
// counts once with the last thing said of it, and what fails comes first.
func TestDigestOfBothCountsEach(t *testing.T) {
	var mons []MonitorSpec
	var names []string
	for i := range 16 {
		names = append(names, fmt.Sprintf("web%02d", i))
		mons = append(mons, svcOn(names[i], fmt.Sprintf("10.0.%d.5:80", i)))
	}
	db, dbs := twenty("10.9.9.9")
	mons = append(mons, db...)
	e, now := byHand(t, mons, newMemSink())
	for _, n := range names[:12] {
		failNow(e, n)
		toldAll(e)
		*now = now.Add(time.Minute)
	}
	backNow(e, names[:12]...)
	e.releaseGroups(e.now())
	*now = now.Add(time.Second)
	failNow(e, dbs...) // 20 services in one message
	e.releaseGroups(e.now().Add(time.Hour))
	*now = now.Add(time.Second)
	e.coalesce(e.now())
	d := onlyIntent(t, e)
	title, body := notify.Render(&d.Message)
	if !strings.Contains(title, "failing: 20") || !strings.Contains(title, "back to normal: 12") || !strings.Contains(title, "act now") || strings.HasPrefix(title, "🟢") {
		t.Fatalf("20 fail and 12 are back: %q", title)
	}
	if down, back := strings.Index(body, "20 services"), strings.Index(body, names[0]); down < 0 || back < down {
		t.Errorf("what fails comes first:\n%s", body)
	}
	if len(d.Covers) != 20 {
		t.Errorf("the summary stands for %d failures, want 20", len(d.Covers))
	}
}

// A recovery that was kept back on purpose, for the rest of its group, is
// told as it is when the last service is back. Its age is no queue.
func TestHeldRecoveryIsToldAsItIs(t *testing.T) {
	mons, names := twenty("10.0.0.5")
	e, now := byHand(t, mons, newMemSink())
	failNow(e, names...)
	toldAll(e)
	*now = now.Add(10 * time.Minute)
	backNow(e, names[0])
	*now = now.Add(time.Minute)
	toldAll(e) // a part is back: said once
	backNow(e, names[1:10]...)
	e.releaseGroups(e.now()) // kept for notify.group-interval
	*now = now.Add(4 * time.Minute)
	backNow(e, names[10:]...)
	e.releaseGroups(e.now())
	e.coalesce(e.now())
	in := onlyIntent(t, e)
	if title, _ := notify.Render(&in.Message); in.Kind != "RECOVERY" || !strings.HasPrefix(title, "🟢") || !strings.Contains(title, "services are back") {
		t.Fatalf("%s %q", in.Kind, title)
	}
	// Left in the queue for longer than notify.coalesce-wait, it is one.
	*now = now.Add(3 * time.Minute)
	e.coalesce(e.now())
	if d := digestsOf(e); len(d) != 1 || d[0].Message.Status != StatusOK {
		t.Fatalf("a recovery that waits in the queue: %+v", d)
	}
}

// recordSink keeps every saved intent.
type recordSink struct {
	*memSink
	saved *[]*Intent
}

func (s *recordSink) SaveIntent(in *Intent) error {
	c := *in
	*s.saved = append(*s.saved, &c)
	return nil
}
