package engine

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/githubflyideas/unagikuma/internal/notify"
	"github.com/githubflyideas/unagikuma/internal/probe"
	"github.com/githubflyideas/unagikuma/internal/tunables"
)

// digestHarness is an engine with a policy that has a network chain, an
// escalation channel and a second policy, and a queue short enough to
// coalesce.
type digestHarness struct {
	e    *Engine
	sent *[]*Intent
}

func newDigestHarness(t *testing.T) *digestHarness {
	t.Helper()
	var sent []*Intent
	sink := &recordSink{memSink: newMemSink(), saved: &sent}
	e := New(Deps{Sink: sink})
	ts, err := tunables.New(map[string]string{"notify.coalesce-queue": "3"})
	if err != nil {
		t.Fatal(err)
	}
	log := func(n string) ChannelSpec { return ChannelSpec{Channel: notify.Channel{Name: n, Kind: "log"}} }
	e.cfg = Config{Tunables: ts, Location: time.UTC, Instance: "hq", InstallID: "epoch-1", Lang: "en",
		Policies: map[string]PolicySpec{
			"default": {Name: "default", Chain: []string{"ops"}, Network: []string{"netadmin"}, Mode: DeliverFallback, Notify: DefaultNotifyPolicy(ts)},
			"other":   {Name: "other", Chain: []string{"ops"}, Mode: DeliverFallback, Notify: DefaultNotifyPolicy(ts)},
		},
		Channels: map[string]ChannelSpec{"ops": log("ops"), "netadmin": log("netadmin"), "esc": log("esc")}}
	return &digestHarness{e: e, sent: &sent}
}

// notice queues one untouched notice for the default policy.
func (h *digestHarness) notice(kind, monitor, reason, prio string, chain []string) *Intent {
	in := &Intent{Kind: kind, Policy: "default", Chain: chain, CreatedAt: t0, DueAt: t0,
		Message: notify.Message{Kind: kind, Monitor: monitor, Title: monitor, Reason: reason, Priority: prio, Lang: "en"}}
	h.e.enqueue(in)
	return in
}

// drain forgets what waits, as delivery would.
func (h *digestHarness) drain() {
	for id := range h.e.intents {
		delete(h.e.intents, id)
	}
}

// coalesced runs storm control past the wait and returns the digests.
func (h *digestHarness) coalesced() []*Intent {
	h.e.coalesce(t0.Add(3 * time.Minute))
	return digestsOf(h.e)
}

// Incident-class presets (PagerDuty and kin) key trigger and resolve by
// GlobalIncidentID, falling back to DeliveryID. A digest gets a fresh
// DeliveryID every time, so without a stable GlobalIncidentID the
// recovery digest's resolve names a different incident and the original
// ticket stays open. The id must survive renaming the instance and
// renaming channels, and must differ between installations, policies,
// and a policy's service and network summaries.
func TestDigestResolveNamesTheSameIncidentAsTrigger(t *testing.T) {
	h := newDigestHarness(t)
	e := h.e
	e.digest("default", nil, false, "Services failing: 3", "", "web01 down", nil, t0)
	e.cfg.Instance = "renamed" // the operator renames the instance in between
	e.digest("default", nil, false, "Services back to normal: 3", StatusOK, "web01 back", nil, t0.Add(time.Hour))
	e.digest("default", []string{"netadmin"}, true, "Network fault", "", "names", nil, t0)
	e.digest("other", nil, false, "Services failing: 1", "", "db01 down", nil, t0)
	e.cfg.InstallID = "epoch-2" // another installation, same policy names
	e.digest("default", nil, false, "Services failing: 3", "", "web01 down", nil, t0)

	var digests []*Intent // in the order they were queued
	for _, in := range *h.sent {
		if in.Kind == "DIGEST" {
			digests = append(digests, in)
		}
	}
	if len(digests) != 5 {
		t.Fatalf("%d digests, want 5", len(digests))
	}
	trigger, resolve, network, other, elsewhere := digests[0], digests[1], digests[2], digests[3], digests[4]
	if trigger.Message.DeliveryID == resolve.Message.DeliveryID {
		t.Fatalf("test premise broken: digests share DeliveryID %q", trigger.Message.DeliveryID)
	}
	if trigger.Message.GlobalIncidentID == "" {
		t.Fatalf("failure digest has no GlobalIncidentID: presets fall back to its one-off DeliveryID")
	}
	if resolve.Message.GlobalIncidentID != trigger.Message.GlobalIncidentID {
		t.Errorf("recovery digest GlobalIncidentID %q, want trigger's %q: resolve cannot close the original incident",
			resolve.Message.GlobalIncidentID, trigger.Message.GlobalIncidentID)
	}
	for name, d := range map[string]*Intent{"network": network, "other policy": other, "other installation": elsewhere} {
		if d.Message.GlobalIncidentID == trigger.Message.GlobalIncidentID {
			t.Errorf("%s digest shares the service digest incident %q", name, d.Message.GlobalIncidentID)
		}
	}
}

// Names failing to resolve are told to the network chain; the names
// resolving again must be told there too, as a recovery naming the same
// incident, or the network team's ticket never closes.
func TestNetworkRecoveryDigestGoesToNetworkChain(t *testing.T) {
	h := newDigestHarness(t)
	for _, n := range []string{"a", "b", "c", "d"} {
		h.notice("PROBLEM", n, probe.ReasonDNSResolve, "high", nil)
	}
	digests := h.coalesced()
	if len(digests) != 1 || !slices.Equal(digests[0].Chain, []string{"netadmin"}) {
		t.Fatalf("DNS failure digests %+v, want one to netadmin", digests)
	}
	opened := digests[0].Message.GlobalIncidentID
	if digests[0].Message.Status == StatusOK {
		t.Fatalf("DNS failure digest claims recovery: %+v", digests[0].Message)
	}
	h.drain()

	for _, n := range []string{"a", "b", "c", "d"} {
		h.notice("RECOVERY", n, probe.ReasonDNSResolve, "high", nil)
	}
	digests = h.coalesced()
	if len(digests) != 1 {
		t.Fatalf("%d digests for the names resolving again, want 1", len(digests))
	}
	back := digests[0]
	if !slices.Equal(back.Chain, []string{"netadmin"}) {
		t.Errorf("DNS recovery digest chain %v, want [netadmin]: the network team never hears it is over", back.Chain)
	}
	if back.Message.Status != StatusOK || back.Message.Priority != "low" {
		t.Errorf("DNS recovery digest status %q priority %q, want ok/low", back.Message.Status, back.Message.Priority)
	}
	if back.Message.GlobalIncidentID != opened {
		t.Errorf("DNS recovery digest incident %q, want the failure digest's %q", back.Message.GlobalIncidentID, opened)
	}
	if strings.Contains(back.Message.Title, "Network fault") {
		t.Errorf("DNS recovery digest title %q still announces a fault", back.Message.Title)
	}
	h.drain()

	// Services failing while the names resolve again: each audience
	// hears its own half, and only the network incident closes.
	for _, n := range []string{"web1", "web2", "web3", "web4"} {
		h.notice("PROBLEM", n, probe.ReasonTimeout, "high", nil)
	}
	for _, n := range []string{"a", "b", "c"} {
		h.notice("RECOVERY", n, probe.ReasonDNSResolve, "high", nil)
	}
	digests = h.coalesced()
	if len(digests) != 2 {
		t.Fatalf("%d digests, want service + network", len(digests))
	}
	var svc, net *Intent
	for _, d := range digests {
		if slices.Equal(d.Chain, []string{"netadmin"}) {
			net = d
		} else {
			svc = d
		}
	}
	if svc == nil || net == nil {
		t.Fatalf("digests %+v, want one per audience", digests)
	}
	if net.Message.Status != StatusOK || net.Message.GlobalIncidentID != opened {
		t.Errorf("network half status %q incident %q, want ok/%q", net.Message.Status, net.Message.GlobalIncidentID, opened)
	}
	if svc.Message.Status == StatusOK || svc.Message.GlobalIncidentID == opened {
		t.Errorf("service half status %q incident %q: it must not close the network ticket", svc.Message.Status, svc.Message.GlobalIncidentID)
	}
}

// The DNS verdict counts monitors, not notices: one monitor told four
// times is one name failing, not a resolver outage.
func TestDNSClassifyCountsDistinctMonitors(t *testing.T) {
	h := newDigestHarness(t)
	for _, kind := range []string{"PROBLEM", "REPEAT", "REPEAT", "ESCALATE"} {
		h.notice(kind, "a", probe.ReasonDNSResolve, "high", nil)
	}
	digests := h.coalesced()
	if len(digests) != 1 || len(digests[0].Chain) != 0 {
		t.Fatalf("one monitor's notices became %+v, want one service digest", digests)
	}
	if strings.Contains(digests[0].Message.Body, "cannot resolve their names") {
		t.Errorf("one monitor blamed on DNS together:\n%s", digests[0].Message.Body)
	}
	h.drain()

	// Two names and two services: still not the network team's.
	for _, n := range []string{"a", "b"} {
		h.notice("PROBLEM", n, probe.ReasonDNSResolve, "high", nil)
	}
	for _, n := range []string{"web1", "web2"} {
		h.notice("PROBLEM", n, probe.ReasonTimeout, "high", nil)
	}
	digests = h.coalesced()
	if len(digests) != 1 || len(digests[0].Chain) != 0 {
		t.Fatalf("two names became %+v, want one service digest", digests)
	}
}

// An escalation is queued for its own channels; storm control must not
// fold it into the policy's digest, which would tell the first chain
// twice and the escalation channels never.
func TestCoalesceKeepsEscalationAudience(t *testing.T) {
	h := newDigestHarness(t)
	for _, n := range []string{"web1", "web2", "web3", "web4"} {
		h.notice("PROBLEM", n, probe.ReasonTimeout, "high", nil)
	}
	for _, n := range []string{"db1", "db2", "db3", "db4"} {
		h.notice("PROBLEM", n, probe.ReasonTimeout, "high", []string{"esc"})
	}
	digests := h.coalesced()
	if len(digests) != 2 {
		t.Fatalf("%d digests, want one per audience", len(digests))
	}
	var base, esc *Intent
	for _, d := range digests {
		if slices.Equal(d.Chain, []string{"esc"}) {
			esc = d
		} else {
			base = d
		}
	}
	if base == nil || esc == nil {
		t.Fatalf("digests chains %v / %v, want [] and [esc]", digests[0].Chain, digests[1].Chain)
	}
	if !strings.Contains(esc.Message.Body, "db1") || strings.Contains(esc.Message.Body, "web1") {
		t.Errorf("escalation digest body:\n%s", esc.Message.Body)
	}
	if !strings.Contains(base.Message.Body, "web1") || strings.Contains(base.Message.Body, "db1") {
		t.Errorf("policy digest body:\n%s", base.Message.Body)
	}
}

// A drill proves a chain by travelling it as itself; storm control
// must not merge it into a summary.
func TestCoalesceNeverMergesDrill(t *testing.T) {
	h := newDigestHarness(t)
	for _, n := range []string{"web1", "web2", "web3", "web4"} {
		h.notice("PROBLEM", n, probe.ReasonTimeout, "high", nil)
	}
	drill := &Intent{Kind: "DRILL", Policy: "default", CreatedAt: t0, DueAt: t0,
		Message: notify.Message{Kind: "DRILL", Priority: "low", Title: "unagikuma drill", DryRun: true, Lang: "en"}}
	h.e.enqueue(drill)
	digests := h.coalesced()
	if len(digests) != 1 {
		t.Fatalf("%d digests, want 1", len(digests))
	}
	if strings.Contains(digests[0].Message.Body, "drill") {
		t.Errorf("drill merged into the summary:\n%s", digests[0].Message.Body)
	}
	if h.e.intents[drill.ID] != drill || drill.State != IntentPending {
		t.Errorf("drill state %q, want still pending as itself", drill.State)
	}
}

// Minor problems merged are still minor: low priority, and no title
// asking anyone to act now.
func TestLowOnlyDigestStaysLow(t *testing.T) {
	h := newDigestHarness(t)
	for _, n := range []string{"web1", "web2", "web3", "web4"} {
		h.notice("PROBLEM", n, probe.ReasonValueBreach, "low", nil)
	}
	digests := h.coalesced()
	if len(digests) != 1 {
		t.Fatalf("%d digests, want 1", len(digests))
	}
	d := digests[0]
	if d.Message.Priority != "low" {
		t.Errorf("low-only digest priority %q, want low", d.Message.Priority)
	}
	if strings.Contains(d.Message.Title, "act now") || !strings.Contains(d.Message.Title, "Minor problems: 4") {
		t.Errorf("low-only digest title %q", d.Message.Title)
	}
	h.drain()

	for _, n := range []string{"web1", "web2", "web3"} {
		h.notice("PROBLEM", n, probe.ReasonValueBreach, "low", nil)
	}
	for _, n := range []string{"db1", "db2"} {
		h.notice("RECOVERY", n, probe.ReasonValueBreach, "low", nil)
	}
	digests = h.coalesced()
	if len(digests) != 1 {
		t.Fatalf("%d digests, want 1", len(digests))
	}
	d = digests[0]
	if d.Message.Priority != "low" || strings.Contains(d.Message.Title, "act now") ||
		!strings.Contains(d.Message.Title, "Minor problems: 3") || !strings.Contains(d.Message.Title, "back to normal: 2") {
		t.Errorf("mixed low digest priority %q title %q", d.Message.Priority, d.Message.Title)
	}
}

// The backstop summary of recoveries only is a recovery; of minor
// problems only, minor. Neither pages as a fresh failure, and neither
// batch is pinned to a standing incident of its own.
func TestBackstopSummaryKeepsItsKind(t *testing.T) {
	h := newDigestHarness(t)
	mk := func(kind, monitor, prio string, id int64) *Intent {
		return &Intent{IncidentID: id, Kind: kind, Policy: "default", CreatedAt: t0,
			Message: notify.Message{Kind: kind, Monitor: monitor, Title: monitor, Priority: prio, Lang: "en"}}
	}
	h.e.sendBackstop("default", nil, []*Intent{
		mk("RECOVERY", "web1", "high", 1), mk("RECOVERY", "web2", "high", 2)}, t0)
	d := digestsOf(h.e)[0]
	if d.Message.Status != StatusOK || d.Message.Priority != "low" {
		t.Errorf("pure-recovery backstop status %q priority %q, want ok/low", d.Message.Status, d.Message.Priority)
	}
	if d.Message.GlobalIncidentID != "" {
		t.Errorf("backstop summary pinned to incident %q", d.Message.GlobalIncidentID)
	}
	h.drain()

	h.e.sendBackstop("default", nil, []*Intent{
		mk("PROBLEM", "web1", "low", 1), mk("ESCALATE", "web2", "low", 7)}, t0)
	d = digestsOf(h.e)[0]
	if d.Message.Status == StatusOK || d.Message.Priority != "low" {
		t.Errorf("all-low backstop status %q priority %q, want \"\"/low", d.Message.Status, d.Message.Priority)
	}
	if !slices.Contains(d.Covers, 7) {
		t.Errorf("backstop summary covers %v, want the escalation's incident 7 credited", d.Covers)
	}
	h.drain()

	h.e.sendBackstop("default", nil, []*Intent{
		mk("PROBLEM", "web1", "high", 1), mk("RECOVERY", "web2", "high", 2)}, t0)
	d = digestsOf(h.e)[0]
	if d.Message.Status == StatusOK || d.Message.Priority != "high" {
		t.Errorf("mixed backstop status %q priority %q, want \"\"/high", d.Message.Status, d.Message.Priority)
	}
}

// Held alerts fold within their audience: an escalation held by the
// backstop is summarised to the escalation channels, not the policy's.
func TestBackstopKeepsEscalationAudience(t *testing.T) {
	h := newDigestHarness(t)
	for _, ch := range []string{"channel:ops", "channel:esc"} {
		for range 20 { // notify.backstop-max, the default share
			h.e.noteSent(ch, t0)
		}
	}
	base := h.notice("PROBLEM", "web1", probe.ReasonTimeout, "high", nil)
	esc := h.notice("ESCALATE", "db1", probe.ReasonTimeout, "high", []string{"esc"})
	if !h.e.backstop(base, t0) || !h.e.backstop(esc, t0) {
		t.Fatal("alerts over the share were not held")
	}
	h.e.flushBackstop(t0.Add(2 * time.Minute))
	digests := digestsOf(h.e)
	if len(digests) != 2 {
		t.Fatalf("%d backstop summaries, want one per audience", len(digests))
	}
	var toBase, toEsc *Intent
	for _, d := range digests {
		if slices.Equal(d.Chain, []string{"esc"}) {
			toEsc = d
		} else {
			toBase = d
		}
	}
	if toBase == nil || toEsc == nil {
		t.Fatalf("summary chains %v / %v, want [] and [esc]", digests[0].Chain, digests[1].Chain)
	}
	if !strings.Contains(toEsc.Message.Body, "db1") || strings.Contains(toEsc.Message.Body, "web1") {
		t.Errorf("escalation summary body:\n%s", toEsc.Message.Body)
	}
	if !strings.Contains(toBase.Message.Body, "web1") || strings.Contains(toBase.Message.Body, "db1") {
		t.Errorf("policy summary body:\n%s", toBase.Message.Body)
	}
}

// The daily reminder is not pinned to a standing incident: the open
// incidents have their own, and a pinned reminder would hide inside
// the first day's ticket instead of reminding again.
func TestReminderNamesNoStandingIncident(t *testing.T) {
	h := newDigestHarness(t)
	h.e.incidents[1] = &Incident{ID: 1, Monitor: "web1", Kind: IncidentNormal, Policy: "default",
		Title: "web1", State: IncidentState{OpenedAt: t0}}
	h.e.nextReminder = t0
	h.e.dailyReminder(t0.Add(time.Hour))
	digests := digestsOf(h.e)
	if len(digests) != 1 {
		t.Fatalf("%d reminder digests, want 1", len(digests))
	}
	if digests[0].Message.GlobalIncidentID != "" {
		t.Errorf("reminder pinned to incident %q", digests[0].Message.GlobalIncidentID)
	}
}
