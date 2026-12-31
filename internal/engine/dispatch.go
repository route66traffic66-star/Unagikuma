package engine

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/githubflyideas/unagikuma/internal/notify"
	"github.com/githubflyideas/unagikuma/internal/ratelimit"
)

// attemptResult is the outcome of sending one intent to one channel.
type attemptResult struct {
	intent string
	step   int
	att    notify.Attempt
	// more are the member attempts of a group channel; att then sums
	// them up (OK when any member got the message).
	more []notify.Attempt
}

// pendingIntents returns undelivered intents, oldest first.
func (e *Engine) pendingIntents() []*Intent {
	out := make([]*Intent, 0, len(e.intents))
	for _, in := range e.intents {
		out = append(out, in)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// dispatchIntents starts the channel attempts that are due, honouring
// per-channel rate limits, pauses during local outages and storm control.
func (e *Engine) dispatchIntents(ctx context.Context, wg *sync.WaitGroup) {
	now := e.now()
	if len(e.folded) > 0 {
		e.flushBackstop(now)
	}
	if len(e.intents) == 0 {
		return
	}
	e.releaseInTurn(now)
	e.coalesce(now)
	paused := func(ch string) bool {
		c, ok := e.cfg.Channels[ch]
		if !ok {
			return false
		}
		ex, _ := e.localnet.Affects(c.Scope, famOr(c.Family), c.OnLink, c.ByName)
		return ex
	}
	timeout := e.cfg.Tunables.Duration("notify.channel-timeout")
	late := e.cfg.Tunables.Duration("notify.intent-late")
	for _, in := range e.pendingIntents() {
		if !in.held.IsZero() || now.Before(in.DueAt) {
			continue
		}
		if in.redo {
			e.retell(in, now)
		}
		if e.waitForPeriod(in, now) || e.backstop(in, now) {
			continue
		}
		if len(in.Delivery.unasked()) > 0 && e.over(in) {
			// Those who heard of it are owed the recovery now, and the
			// others have nothing to hear.
			in.Delivery.spare("over before it was sent")
		}
		steps, st := in.Delivery.Next(now, paused)
		switch st {
		case DeliveryDone, DeliveryFailed:
			e.finishIntent(in, now)
			continue
		}
		for _, i := range steps {
			name := in.Delivery.Steps[i].Channel
			if i < in.ForceFail {
				in.Delivery.Begin(i)
				in.Delivery.Finish(i, false, "forced failure (drill)", now, 0, 0)
				in.Attempts = append(in.Attempts, notify.Attempt{Channel: name, Error: "forced failure (drill)"})
				continue
			}
			ch, ok := e.cfg.Channels[name]
			if !ok {
				// Channel removed from the configuration: count it as failed.
				in.Delivery.Begin(i)
				in.Delivery.Finish(i, false, "channel not configured", now, 0, 0)
				continue
			}
			if ch.NoRecipients != "" {
				in.Delivery.Begin(i)
				in.Delivery.Finish(i, false, ch.NoRecipients, now, 0, 0)
				in.Attempts = append(in.Attempts, notify.Attempt{Channel: name, Error: ch.NoRecipients})
				continue
			}
			if in.Kind == "REPORT" {
				if ch.NoReport {
					in.Delivery.Skip(i)
					in.Attempts = append(in.Attempts, notify.Attempt{Channel: name, Error: "does not take the daily report"})
					continue
				}
				if ch.ReportOpts != nil {
					ch.Channel.Opts = ch.ReportOpts
				}
			}
			if e.offHours(ch, now) {
				in.Delivery.Skip(i)
				in.Attempts = append(in.Attempts, notify.Attempt{Channel: name, Error: outsidePeriod})
				continue
			}
			if e.heldTooLong(in, i, name, now) {
				// The service told this channel to wait longer than an
				// alert should: the next channel takes it.
				in.Delivery.Begin(i)
				in.Delivery.Finish(i, false, "held by the service's rate limit", now, 0, 0)
				in.Attempts = append(in.Attempts, notify.Attempt{Channel: name, Error: "held by the service's rate limit"})
				continue
			}
			if !e.channelAllows(name, ch.Kind, now) {
				continue // rate limited: stays queued
			}
			// An alert counts once against each person it reaches, however
			// many channels carry it to them.
			if !backstopExempt(in) {
				e.countRecipients(in, name, now)
			}
			in.Delivery.Begin(i)
			in.UpdatedAt = now
			// Durable before the attempt: a crash now resends at most once.
			if err := e.deps.Sink.SaveIntent(in); err != nil {
				e.log.Error("cannot persist intent", "err", err)
			}
			msg := in.Message
			msg.Delayed = LateBy(in.due(), now, late)
			id, step, obs := in.ID, i, in.obs
			members := e.groupMembers(ch, now)
			wg.Add(1)
			go func() {
				defer wg.Done()
				sctx, cancel := context.WithTimeout(ctx, timeout)
				defer cancel()
				res := attemptResult{intent: id, step: step}
				if obs != nil && msg.Observations == nil {
					msg.Observations = obs.get()
				}
				switch {
				case len(ch.Members) == 0:
					res.att = e.deps.Send(sctx, ch.Channel, &msg)
				default:
					res.att, res.more = e.sendGroup(sctx, members, &msg)
				}
				res.att.Channel = ch.Name
				select {
				case e.attempts <- res:
				case <-ctx.Done():
				}
			}()
		}
		if in.Delivery.Status() == DeliveryFailed || in.Delivery.Status() == DeliveryDone {
			e.finishIntent(in, now)
		}
	}
}

// channelRate is a channel's own rate= or notify.channel-rate.
func (e *Engine) channelRate(name string) float64 {
	if ch, ok := e.cfg.Channels[name]; ok && ch.Rate > 0 {
		return ch.Rate
	}
	return e.cfg.Tunables.Rate("notify.channel-rate")
}

func (e *Engine) channelBucket(name string) *ratelimit.Bucket {
	b := e.chanRate[name]
	if b == nil {
		r := e.channelRate(name)
		b = ratelimit.New(r, max(1, int(r*60)))
		e.chanRate[name] = b
	}
	return b
}

// serviceWindow is the margin over a minute in which a service's limit is
// counted, so a clock a little off the service's does not go over.
const serviceWindow = 62 * time.Second

// serviceLimit is what a channel's service takes in a minute
// (notify.service-limits), 0 when it is not limited.
func (e *Engine) serviceLimit(kind string) int {
	for _, kv := range strings.Split(e.cfg.Tunables.Raw("notify.service-limits"), ",") {
		if k, v, ok := strings.Cut(strings.TrimSpace(kv), "="); ok && strings.EqualFold(strings.TrimSpace(k), kind) {
			n, _ := strconv.Atoi(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(v), "/m")))
			return n
		}
	}
	return 0
}

// heldTooLong reports whether step i's channel is kept quiet by its
// service for longer than notify.retry-after-max while a later channel of
// a fallback chain could take the alert now.
func (e *Engine) heldTooLong(in *Intent, i int, name string, now time.Time) bool {
	until, held := e.chanHold[name]
	if !held || until.Sub(now) <= e.cfg.Tunables.Duration("notify.retry-after-max") || in.Delivery.Mode != DeliverFallback {
		return false
	}
	for _, s := range in.Delivery.Steps[i+1:] {
		if s.State == StepPending {
			return true
		}
	}
	return false
}

// channelAllows says whether a channel may send now: it is not held back
// by its service, the service's limit for a minute has room, and the
// channel's own rate allows it. What may not go stays queued, where a
// long queue becomes one summary instead of messages the service drops.
func (e *Engine) channelAllows(name, kind string, now time.Time) bool {
	if until, held := e.chanHold[name]; held {
		if now.Before(until) {
			return false
		}
		delete(e.chanHold, name)
	}
	if e.channelBucket(name).Delay(now) > 0 {
		return false
	}
	if lim := e.serviceLimit(kind); lim > 0 {
		w := e.chanWindow[name]
		if w == nil {
			w = &ratelimit.Window{Max: lim, Per: serviceWindow}
			e.chanWindow[name] = w
		}
		if !w.Allow(now) {
			return false
		}
	}
	return e.channelBucket(name).Allow(now)
}

// onAttempt records a finished channel attempt.
func (e *Engine) onAttempt(a attemptResult) {
	in := e.intents[a.intent]
	if in == nil || a.step >= len(in.Delivery.Steps) {
		return
	}
	now := e.now()
	name := in.Delivery.Steps[a.step].Channel
	retries := e.cfg.Tunables.Int("notify.channel-retries")
	if ch, ok := e.cfg.Channels[name]; ok && (ch.RetriesSet || ch.Retries > 0) {
		retries = ch.Retries
	}
	if !a.att.OK && (a.att.Permanent || permanentNotifyErr(a.att)) {
		retries = 0 // a wrong token or a refused message: on to the next channel
		e.log.Info("notify permanent error; not retrying channel", "channel", a.att.Channel, "status", a.att.Status, "err", a.att.Error)
	}
	backoff := notifyRetryBackoff(in.Delivery.Steps[a.step].Attempts, e.cfg.Tunables.Duration("notify.retry-backoff"))
	if wait := a.att.RetryAfter; !a.att.OK && wait > 0 {
		// The service is limiting this channel: nothing else goes through
		// it until then either.
		e.chanHold[name] = now.Add(wait)
		if wait <= e.cfg.Tunables.Duration("notify.retry-after-max") {
			backoff = wait
		} else {
			retries = 0 // too long to wait: the next channel takes the message
		}
	}
	in.Delivery.Finish(a.step, a.att.OK, a.att.Error, now, retries, backoff)
	in.UpdatedAt = now
	in.Attempts = append(in.Attempts, a.more...)
	if len(a.more) == 0 {
		in.Attempts = append(in.Attempts, a.att)
	}
	e.saveIntent(in)
	if st := in.Delivery.Status(); st == DeliveryDone || st == DeliveryFailed {
		e.finishIntent(in, now)
	}
}

// saveIntent persists an intent and logs any storage failure rather than
// dropping it silently.
func (e *Engine) saveIntent(in *Intent) {
	if err := e.deps.Sink.SaveIntent(in); err != nil && e.deps.Log != nil {
		e.deps.Log.Error("could not save notification intent", "id", in.ID, "err", err)
	}
}

// finishIntent closes a delivered or failed intent.
func (e *Engine) finishIntent(in *Intent, now time.Time) {
	if _, ok := e.intents[in.ID]; !ok {
		return
	}
	if in.Delivery.Unused() && !in.Message.DryRun && !slices.ContainsFunc(in.Attempts, func(a notify.Attempt) bool { return a.Error != outsidePeriod }) {
		e.dropIntent(in, now)
		e.notInPeriod(in)
		return
	}
	delete(e.intents, in.ID)
	ok := in.Delivery.Status() == DeliveryDone
	in.State, in.UpdatedAt = IntentFailed, now
	if ok {
		in.State = IntentDone
	}
	e.saveIntent(in)
	step := map[bool]string{true: LedSent, false: LedFailed}[ok]
	e.decideIntent(in, step, "")
	e.deps.Sink.Delivery(DeliveryRecord{
		IntentID: in.ID, IncidentID: in.IncidentID, Kind: in.Kind, Seq: in.Seq, At: now,
		Attempts: in.Attempts, OK: ok, Fallback: in.Delivery.Fallback(), Drill: in.Message.DryRun,
		Delayed: LateBy(in.due(), now, e.cfg.Tunables.Duration("notify.intent-late")),
	})
	sev := "info"
	if !ok {
		sev = "critical"
	}
	// Each service a message told of has it in its own history.
	e.notified(in, in.IncidentID, in.Message.Monitor, sev, ok)
	if in.Message.Group != nil {
		for _, id := range in.Covers {
			if inc := e.incidents[id]; inc != nil {
				e.notified(in, id, inc.Monitor, sev, ok)
				e.decide(Decision{IncidentID: id, IntentID: in.ID, Monitor: inc.Monitor, Kind: in.Kind, Step: step, Class: in.Message.Class,
					DetectedAt: inc.State.HardAt, Recipients: in.Delivery.Channels(), Receipts: in.Attempts})
			}
		}
	}
	if ok {
		e.credit(in)
		if inc := e.system[SystemAllFailed]; inc != nil && inc.State.Open() && !in.System {
			e.resolveSystem(SystemAllFailed, now, "")
		}
		return
	}
	if !in.System {
		first := in.Delivery.Round == 0
		if first {
			e.openSystem(SystemAllFailed, now, e.text("all_failed", in.Policy, in.Message.Title))
		}
		if e.notDelivered(in, now) && first {
			e.tellOnFail(in, now)
		}
		e.sendLater(in, now)
	} else if in.Kind == "SYSTEM" && !in.Message.DryRun {
		// Most likely this host's own network: said in its summary.
		e.unsent = append(e.unsent[max(0, len(e.unsent)-9):], unsentNote{at: in.CreatedAt, text: firstLine(cmp.Or(in.Message.Body, in.Message.Title))})
	}
}

// notified records the outcome of a message in a monitor's events.
func (e *Engine) notified(in *Intent, incident int64, monitor, sev string, ok bool) {
	e.event(Event{Type: EventNotify, Severity: sev, Monitor: monitor, Message: in.Kind + " notification " + map[bool]string{true: "delivered", false: "failed"}[ok],
		Data: map[string]any{"msg": map[bool]string{true: "notify_delivered", false: "notify_failed"}[ok], "kind": in.Kind, "intent_id": in.ID, "incident_id": incident, "fallback": in.Delivery.Fallback()}})
}

// notDelivered books a problem notification that no channel delivered on
// its incident, which sends it again after notify.failed-retry. It
// reports whether this is the first failure in a row: the system channels
// are told once, not at every try.
func (e *Engine) notDelivered(in *Intent, now time.Time) bool {
	switch NoticeKind(in.Kind) {
	case NoticeProblem, NoticeRepeat, NoticeReopen:
	default:
		return true
	}
	wait := e.cfg.Tunables.Duration("notify.failed-retry")
	if wait <= 0 || in.Message.DryRun {
		return true // off: the repeat interval decides, as before
	}
	open, first := false, false
	for _, id := range in.about() {
		inc := e.incidents[id]
		if inc == nil || !inc.State.Open() {
			continue
		}
		inc.State.NotDelivered(now, wait, e.effectivePolicy(inc, e.policy(inc.Policy)).Repeat)
		e.saveIncident(inc)
		open, first = true, first || inc.State.Undelivered == 1
	}
	return first || !open
}

// keepSending is how long sendLater tries.
const keepSending = 24 * time.Hour

// sendLater queues again what no channel took and no incident sends again:
// a recovery, without which people think that the service is still down,
// and a summary, which is all they would hear of a storm. It waits as a
// problem does, notify.failed-retry and twice as long each time.
func (e *Engine) sendLater(in *Intent, now time.Time) {
	wait := e.cfg.Tunables.Duration("notify.failed-retry")
	if in.Kind != string(NoticeRecovery) && in.Kind != "DIGEST" || in.Message.DryRun || wait <= 0 || now.Sub(in.CreatedAt) >= keepSending {
		return
	}
	most := time.Hour
	if r := e.policy(in.Policy).Notify.Repeat; r > 0 {
		most = min(most, r)
	}
	most = max(most, wait)
	for i := 0; i < in.Delivery.Round && wait < most; i++ {
		wait *= 2
	}
	in.Delivery.again()
	in.State, in.DueAt, in.Attempts = IntentPending, now.Add(min(wait, most)), nil
	if in.Kind == string(NoticeRecovery) {
		e.toldLate(&in.Message)
	}
	e.intents[in.ID] = in
	e.saveIntent(in)
	e.decideIntent(in, LedQueued, "no channel took it: sent again later")
}

// over reports a message that tells of problems only, all of which have
// ended.
func (e *Engine) over(in *Intent) bool {
	if classOfNotice(in.Kind) == classBack || in.Kind == "DIGEST" {
		return false
	}
	if g := in.Message.Group; g != nil {
		if _, back := g.Counted(in.Kind); len(back) > 0 {
			return false
		}
	}
	ids := in.about()
	for _, id := range ids {
		if inc := e.incidents[id]; inc != nil && inc.State.Open() {
			return false
		}
	}
	return len(ids) > 0
}

// due is when a message should have gone out: a later round of it is late
// since the first.
func (in *Intent) due() time.Time {
	if in.Delivery.Round > 0 {
		return in.CreatedAt
	}
	return in.DueAt
}

// tellOnFail sends a notice that could not be delivered to each of the
// policy's OnFail chains (the system channels, and the administrators),
// saying so.
func (e *Engine) tellOnFail(in *Intent, now time.Time) {
	pol := e.policy(in.Policy)
	if len(pol.OnFail) == 0 || in.Message.DryRun || len(in.Chain) > 0 {
		return
	}
	msg := in.Message
	msg.Body = strings.TrimSpace(e.text("all_failed", in.Policy, in.Message.Title) + "\n" + msg.Body)
	for _, chain := range pol.OnFail {
		tell := &Intent{IncidentID: in.IncidentID, Seq: in.Seq, Kind: in.Kind, Policy: in.Policy, Message: msg,
			CreatedAt: now, DueAt: now, System: true, Chain: chain}
		if e.enqueue(tell) {
			e.decideIntent(tell, LedQueued, "alert channels failed")
		}
	}
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}

// unsentNote is a system notice that could not be sent.
type unsentNote struct {
	at   time.Time
	text string
}

// takeUnsent returns, once, the system notices that could not be sent
// since a time, as one line.
func (e *Engine) takeUnsent(since time.Time) string {
	var items []string
	for _, u := range e.unsent {
		if !u.at.Before(since) && !slices.Contains(items, u.text) {
			items = append(items, u.text)
		}
	}
	e.unsent = nil
	return strings.Join(items, "; ")
}

// digestIncidentID is the standing incident a policy's summaries open
// and close at incident-class channels (PagerDuty and kin key trigger
// and resolve by it, falling back to the one-off DeliveryID). It must
// not be the digest's own DeliveryID: that is fresh every summary, so a
// recovery summary's resolve would name a different incident and leave
// the original ticket open. One incident per policy: a storm is one
// ticket, however many summaries it takes, and the all-back summary
// closes it. A policy with a network chain has a second one for the
// network summaries, so neither resolve closes the other's ticket;
// without a network chain there is only the one summary stream, and
// every summary names it, whatever the queue held. Derived, not
// stored, so it survives restarts between the failure and the
// recovery; seeded by the installation's stable identity, not by the
// instance name, which the operator can rename in between. The
// channel names are no part of it either: renaming a channel must not
// orphan the ticket, and an escalation summary speaks for the same
// standing incident as the policy's own. A summary of minor problems
// only has its own: sharing the failures' incident would let a minor
// recovery resolve their ticket while services are still down.
func (e *Engine) digestIncidentID(pol string, network, low bool) string {
	scope := "service"
	if network {
		scope = "network"
	}
	if low {
		scope += "-low"
	}
	sum := sha256.Sum256([]byte(e.cfg.InstallID + "\x00" + pol + "\x00" + scope))
	return "digest-" + hex.EncodeToString(sum[:8])
}

// digest queues one summary notice standing for the notices q; chain
// replaces the policy's channels (all of them notified) when set.
// network says the summary is the policy's network one, which stands
// for its own incident (see digestIncidentID).
func (e *Engine) digest(pol string, chain []string, network bool, title, status, body string, q []*Intent, now time.Time) {
	low := allLow(q)
	prio := "high"
	if status == StatusOK || low {
		prio = "low"
	}
	network = network && len(e.policy(pol).Network) > 0
	gid := e.digestIncidentID(pol, network, low)
	if status == StatusOK && e.scopeStillOpen(pol, network, low) {
		// The queue is all back, the policy is not: resolving the
		// standing incident now would close its ticket on services
		// still down. The summary still says these are back; it
		// names no standing incident, so no resolve is sent. The
		// summary that finds nothing of the scope open closes it.
		gid = ""
	}
	d := &Intent{Kind: "DIGEST", Policy: pol, CreatedAt: now, DueAt: now, Chain: chain, Covers: failuresIn(q),
		Message: notify.Message{Kind: "DIGEST", Priority: prio, Status: status, Title: title, Body: body, Time: now, Instance: e.cfg.Instance, Lang: e.cfg.Lang,
			GlobalIncidentID: gid}}
	e.enqueue(d)
}

// credit books a delivered problem notice on its incident (or on every
// incident a digest stood for), so a recovery is owed only to people who
// actually heard about the problem.
func (e *Engine) credit(in *Intent) {
	ids := in.Covers
	switch NoticeKind(in.Kind) {
	case NoticeRecovery:
		return
	case NoticeProblem, NoticeRepeat, NoticeReopen, NoticeEscalate:
		ids = in.about()
	}
	for _, id := range ids {
		if inc := e.incidents[id]; inc != nil {
			first := !inc.State.told()
			inc.State.Delivered()
			e.saveIncident(inc)
			if first && !inc.State.ResolvedAt.IsZero() {
				// It ended while the message was on its way, when nobody had
				// been told yet and no recovery was owed. Now one is.
				now := e.now()
				e.notices(inc, recovered(&inc.State, now, e.effectivePolicy(inc, e.policy(inc.Policy))), now)
			}
		}
	}
}

// coalesce applies storm control: when a policy's queue of undelivered
// notices grows past notify.coalesce-queue, or one has been in it for longer
// than notify.coalesce-wait, the queued notices are replaced by one digest.
//
// Notices merge only within the audience they were queued for: the
// policy's own chain, or an escalation step's channels (Chain). Folding
// an escalation into the policy's digest would tell the first chain
// twice and the escalation channels never. A drill is never merged: it
// proves a chain by travelling it as itself.
func (e *Engine) coalesce(now time.Time) {
	if len(e.localnet.Active()) > 0 {
		// Notices held by a local outage are judged when it ends, not merged.
		return
	}
	maxQ := e.cfg.Tunables.Int("notify.coalesce-queue")
	maxWait := e.cfg.Tunables.Duration("notify.coalesce-wait")
	type audience struct {
		policy, chain string
		rest          bool // the others of the chain have had it already
	}
	byAudience := map[audience][]*Intent{}
	var order []audience
	for _, in := range e.pendingIntents() {
		if !in.held.IsZero() || waits(in, now) || in.System || in.Message.DryRun || len(in.Delivery.Steps) == 0 {
			continue
		}
		rest := in.Delivery.unasked()
		if len(rest) == 0 && (in.Delivery.Pos() > 0 || !untouched(in)) {
			continue // only untouched, mergeable notices
		}
		switch NoticeKind(in.Kind) {
		case NoticeProblem, NoticeRepeat, NoticeReopen, NoticeEscalate, NoticeRecovery:
		default:
			continue // digests, drills, reports and the like stand alone
		}
		k := audience{policy: in.Policy, chain: audienceKey(in.Chain)}
		if len(rest) > 0 {
			k.chain, k.rest = audienceKey(in.unasked()), true
		}
		if byAudience[k] == nil {
			order = append(order, k)
		}
		byAudience[k] = append(byAudience[k], in)
	}
	for _, k := range order {
		pol, q := k.policy, byAudience[k]
		slices.SortStableFunc(q, func(a, b *Intent) int { return a.queuedSince().Compare(b.queuedSince()) })
		if len(q) <= maxQ && now.Sub(q[0].queuedSince()) <= maxWait {
			continue
		}
		chain := q[0].Chain // the audience every notice of q was queued for
		netChain := e.policy(pol).Network
		if k.rest {
			// A summary for the channels still waiting; the others have
			// had each notice, and so has the network team.
			chain, netChain = q[0].unasked(), nil
		}
		for _, in := range q {
			if in.redo {
				e.retell(in, now)
			}
			e.saved(CounterOutageMerged, in.Message.Monitor, 1)
			if k.rest {
				in.Delivery.spare("merged into a summary")
				in.UpdatedAt = now
				e.saveIntent(in)
				continue // it is done with the channels that took it
			}
			in.State, in.UpdatedAt = IntentMerged, now
			e.saveIntent(in)
			delete(e.intents, in.ID)
			e.decideIntent(in, LedMerged, "storm control: merged into a summary")
		}
		// Services first and urgent; network causes said as such, to the
		// network team when the policy names one (network=), and the
		// names resolving again to that same team, so its incident is
		// the one closed.
		service, dns := e.classify(q)
		title, status, lines := e.summary(service)
		body := e.text("digest_body", lines, e.cfg.BaseURL)
		if len(dns) == 0 {
			e.digest(pol, chain, false, title, status, body, q, now)
			continue
		}
		netTitle, netStatus, netBody := e.dnsSummary(dns)
		switch {
		case len(service) == 0:
			e.digest(pol, unionChain(chain, netChain), true, netTitle, netStatus, netBody, dns, now)
		case len(netChain) > 0:
			e.digest(pol, chain, false, title, status, body, service, now)
			e.digest(pol, unionChain(chain, netChain), true, netTitle, netStatus, netBody, dns, now)
		case status == StatusOK && netStatus == StatusOK:
			// All of it is back: one recovery, counted together.
			t, _, l := e.summary(q)
			e.digest(pol, chain, false, t, StatusOK, e.text("digest_body", l, e.cfg.BaseURL), q, now)
		case status == StatusOK: // the names are the only failure
			e.digest(pol, chain, false, netTitle, netStatus, netBody+"\n\n"+body, q, now)
		default:
			e.digest(pol, chain, false, title, status, body+"\n\n"+netBody, q, now)
		}
	}
}

// unasked names the channels of Delivery.unasked.
func (in *Intent) unasked() []string {
	var out []string
	for _, i := range in.Delivery.unasked() {
		out = append(out, in.Delivery.Steps[i].Channel)
	}
	return out
}

// waits reports a recovery that is put off on purpose: it queues for
// nothing, and a summary would tell it early.
func waits(in *Intent, now time.Time) bool {
	return in.Kind == string(NoticeRecovery) && now.Before(in.DueAt)
}

// unionChain is two audiences as one chain, each channel once: an
// escalation summary about names that do not resolve is for the
// escalation channels and the network team both.
func unionChain(a, b []string) []string {
	if len(a) == 0 {
		return b
	}
	out := slices.Clone(a)
	for _, c := range b {
		if !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return out
}

// audienceKey names an explicit chain as the audience it reaches: every
// channel of it is notified, so order and repeats do not make another
// audience. The policy's own chain is the empty key.
func audienceKey(chain []string) string {
	if len(chain) == 0 {
		return ""
	}
	sorted := slices.Clone(chain)
	slices.Sort(sorted)
	return strings.Join(slices.Compact(sorted), "\x00")
}
