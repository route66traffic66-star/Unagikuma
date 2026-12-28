package engine

import (
	"slices"
	"testing"
	"time"

	"github.com/githubflyideas/unagikuma/internal/notify"
	"github.com/githubflyideas/unagikuma/internal/probe"
)

// A summary of minor problems only must not open, update or resolve the
// standing incident of the policy's real failures: its recovery would
// close the failure ticket while services are still down. Minor
// summaries pair with each other under their own standing incident.
func TestLowOnlyDigestHasItsOwnStandingIncident(t *testing.T) {
	h := newDigestHarness(t)
	h.e.digest("default", nil, false, "Services failing: 3", "", "web01 down", nil, t0)
	high := digestsOf(h.e)[0].Message.GlobalIncidentID
	h.drain()

	for _, n := range []string{"web1", "web2", "web3", "web4"} {
		h.notice("PROBLEM", n, probe.ReasonValueBreach, "low", nil)
	}
	digests := h.coalesced()
	if len(digests) != 1 {
		t.Fatalf("%d low digests, want 1", len(digests))
	}
	low := digests[0].Message.GlobalIncidentID
	if low == "" || low == high {
		t.Errorf("low-only digest incident %q, want its own, not the failure digest's %q", low, high)
	}
	h.drain()

	for _, n := range []string{"web1", "web2", "web3", "web4"} {
		h.notice("RECOVERY", n, probe.ReasonValueBreach, "low", nil)
	}
	digests = h.coalesced()
	if len(digests) != 1 {
		t.Fatalf("%d low recovery digests, want 1", len(digests))
	}
	if got := digests[0].Message.GlobalIncidentID; got != low {
		t.Errorf("low recovery digest incident %q, want the low failure digest's %q", got, low)
	}
}

// A recovery summary names only the services in its queue. When other
// services of the same policy and scope are still down, resolving the
// standing incident would close the ticket on a problem that goes on:
// the summary is told as a recovery, but names no standing incident.
// Once nothing of that scope is open, the all-back summary resolves it.
// The other scope still being down does not block a resolve.
func TestPartialRecoveryDigestDoesNotResolveStandingIncident(t *testing.T) {
	h := newDigestHarness(t)
	h.e.digest("default", nil, false, "Services failing: 5", "", "down", nil, t0)
	standing := digestsOf(h.e)[0].Message.GlobalIncidentID
	h.drain()
	still := &Incident{ID: 99, Monitor: "still-down", Kind: IncidentNormal, Policy: "default",
		Reason: probe.ReasonTimeout, State: IncidentState{OpenedAt: t0}}
	h.e.incidents[99] = still

	for _, n := range []string{"web1", "web2", "web3", "web4"} {
		h.notice("RECOVERY", n, probe.ReasonTimeout, "high", nil)
	}
	digests := h.coalesced()
	if len(digests) != 1 {
		t.Fatalf("%d recovery digests, want 1", len(digests))
	}
	if digests[0].Message.Status != StatusOK {
		t.Errorf("partial recovery status %q, want ok: those services are back", digests[0].Message.Status)
	}
	if got := digests[0].Message.GlobalIncidentID; got != "" {
		t.Errorf("partial recovery names standing incident %q while still-down is open: its resolve closes the ticket early", got)
	}
	h.drain()

	// The names resolving again resolve the network incident even while
	// a service is still down: separate scopes, separate tickets.
	for _, n := range []string{"a", "b", "c", "d"} {
		h.notice("RECOVERY", n, probe.ReasonDNSResolve, "high", nil)
	}
	digests = h.coalesced()
	if len(digests) != 1 || !slices.Equal(digests[0].Chain, []string{"netadmin"}) {
		t.Fatalf("DNS recovery digests %+v, want one to netadmin", digests)
	}
	if digests[0].Message.GlobalIncidentID == "" || digests[0].Message.GlobalIncidentID == standing {
		t.Errorf("DNS recovery incident %q, want the network standing incident", digests[0].Message.GlobalIncidentID)
	}
	h.drain()

	still.State.ResolvedAt = t0.Add(time.Hour)
	for _, n := range []string{"web1", "web2", "web3", "web4"} {
		h.notice("RECOVERY", n, probe.ReasonTimeout, "high", nil)
	}
	digests = h.coalesced()
	if len(digests) != 1 {
		t.Fatalf("%d all-back digests, want 1", len(digests))
	}
	if got := digests[0].Message.GlobalIncidentID; got != standing {
		t.Errorf("all-back digest incident %q, want the standing %q it closes", got, standing)
	}
}

// An explicit chain is delivered to all its channels, so the same
// channels in another order are the same audience: storm control must
// merge them together, not count two half-queues that never coalesce.
func TestCoalesceSameAudienceDifferentChainOrder(t *testing.T) {
	h := newDigestHarness(t)
	for _, n := range []string{"web1", "web2"} {
		h.notice("PROBLEM", n, probe.ReasonTimeout, "high", []string{"esc", "ops"})
	}
	for _, n := range []string{"web3", "web4"} {
		h.notice("PROBLEM", n, probe.ReasonTimeout, "high", []string{"ops", "esc"})
	}
	h.e.coalesce(t0) // queue past the limit, wait not yet: only a merged audience coalesces
	digests := digestsOf(h.e)
	if len(digests) != 1 {
		t.Fatalf("%d digests, want 1 for the one audience", len(digests))
	}
	if len(h.e.intents) != 1 {
		t.Errorf("%d intents left, want only the digest", len(h.e.intents))
	}
}

// A restored intent with no delivery steps must not panic storm
// control; dispatch is what fails it.
func TestCoalesceEmptyDeliveryDoesNotPanic(t *testing.T) {
	h := newDigestHarness(t)
	in := &Intent{ID: "restored-empty", Kind: "PROBLEM", Policy: "default", CreatedAt: t0, DueAt: t0,
		State:   IntentPending,
		Message: notify.Message{Kind: "PROBLEM", Monitor: "web1", Title: "web1", Priority: "high", Lang: "en"}}
	h.e.intents[in.ID] = in
	h.e.coalesce(t0.Add(3 * time.Minute))
	if h.e.intents[in.ID] != in {
		t.Errorf("empty-delivery intent was merged away; want it left for dispatch to fail")
	}
}

// A group message also speaks for its pending services: when one of
// them fails for another reason, the group is not names failing to
// resolve together and must not go to the network chain as one.
func TestDNSClassifyGroupPendingOtherReason(t *testing.T) {
	h := newDigestHarness(t)
	group := &Intent{Kind: "PROBLEM", Policy: "default", CreatedAt: t0, DueAt: t0,
		Message: notify.Message{Kind: "PROBLEM", Monitor: "a", Title: "host", Priority: "high", Lang: "en",
			Group: &notify.Group{Hosts: []notify.GroupHost{{Name: "host", Total: 4,
				Down: []notify.GroupItem{
					{Monitor: "a", Title: "a", Reason: probe.ReasonDNSResolve},
					{Monitor: "b", Title: "b", Reason: probe.ReasonDNSResolve},
					{Monitor: "c", Title: "c", Reason: probe.ReasonDNSResolve},
				},
				Pending: []notify.GroupItem{{Monitor: "d", Title: "d", Reason: probe.ReasonTimeout}},
			}}}}}
	h.e.enqueue(group)
	for _, n := range []string{"web1", "web2", "web3"} {
		h.notice("PROBLEM", n, probe.ReasonTimeout, "high", nil)
	}
	digests := h.coalesced()
	if len(digests) != 1 || len(digests[0].Chain) != 0 {
		t.Fatalf("group with a non-DNS pending service became %+v, want one service digest", digests)
	}
}

// The backstop folds held alerts by the same audience: the same
// channels in another order are one summary, not two.
func TestBackstopSameAudienceDifferentChainOrder(t *testing.T) {
	h := newDigestHarness(t)
	for _, ch := range []string{"channel:ops", "channel:esc"} {
		for range 20 {
			h.e.noteSent(ch, t0)
		}
	}
	a := h.notice("PROBLEM", "web1", probe.ReasonTimeout, "high", []string{"esc", "ops"})
	b := h.notice("ESCALATE", "db1", probe.ReasonTimeout, "high", []string{"ops", "esc"})
	if !h.e.backstop(a, t0) || !h.e.backstop(b, t0) {
		t.Fatal("alerts over the share were not held")
	}
	h.e.flushBackstop(t0.Add(2 * time.Minute))
	if digests := digestsOf(h.e); len(digests) != 1 {
		t.Fatalf("%d backstop summaries, want 1 for the one audience", len(digests))
	}
}
