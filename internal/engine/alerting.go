package engine

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/githubflyideas/unagikuma/internal/i18n"
	"github.com/githubflyideas/unagikuma/internal/notify"
	"github.com/githubflyideas/unagikuma/internal/probe"
)

// inPeriod reports whether a channel may be used now: always, unless it
// is limited to a time period (or to outside one).
func (e *Engine) inPeriod(ch ChannelSpec, now time.Time) bool {
	if ch.Period == nil {
		return true
	}
	return ch.Period.Contains(now, e.location()) != ch.Outside
}

// offHours reports whether a channel may not be used now because of its
// time period, or of its members' when it is a contact group.
func (e *Engine) offHours(ch ChannelSpec, now time.Time) bool {
	if !e.inPeriod(ch, now) {
		return true
	}
	off := false
	for _, name := range ch.Members {
		if m, ok := e.cfg.Channels[name]; ok {
			if e.inPeriod(m, now) {
				return false
			}
			off = true
		}
	}
	return off
}

// allOff reports whether every channel of a chain is outside its time
// period now. One that cannot be used for another reason is not: trying it
// says why.
func (e *Engine) allOff(chain []string, now time.Time) bool {
	for _, name := range chain {
		if c, ok := e.cfg.Channels[name]; !ok || c.NoRecipients != "" || !e.offHours(c, now) {
			return false
		}
	}
	return len(chain) > 0
}

// nextOn is when the first channel of a chain may be used again. Periods
// are weekly and change on the minute.
func (e *Engine) nextOn(chain []string, now time.Time) time.Time {
	for t, end := now.Truncate(time.Minute), now.Add(8*24*time.Hour); t.Before(end); {
		if t = t.Add(time.Minute); !e.allOff(chain, t) {
			return t
		}
	}
	return now.Add(24 * time.Hour) // never: a group's period and its members' exclude each other
}

// waitForPeriod puts off a notice that no channel may carry now, and
// reports whether it did. A problem is told when the first channel may be
// used, if it is still open then: nobody has heard of it, so it does not
// count as sent. A recovery and a notice about the system wait themselves.
func (e *Engine) waitForPeriod(in *Intent, now time.Time) bool {
	if in.Message.DryRun || !untouched(in) || in.Delivery.Pos() > 0 || !e.allOff(in.Delivery.Channels(), now) {
		return false
	}
	var problems []int64
	switch in.Kind {
	case string(NoticeProblem), string(NoticeRepeat), string(NoticeReopen):
		if len(in.Chain) > 0 {
			return false // a copy for the system channels: the notice itself is tried again
		}
		problems = in.about()
	case "DIGEST":
		if in.System {
			return false // the daily reminder: there is one tomorrow
		}
		problems = in.Covers
	case string(NoticeRecovery), "SYSTEM":
	case string(NoticeEscalate):
		for _, id := range in.about() {
			if inc := e.incidents[id]; inc != nil && inc.State.Escalated > 0 {
				inc.State.Escalated-- // the step goes out once it reaches someone
				e.saveIncident(inc)
			}
		}
		e.dropIntent(in, now)
		e.notInPeriod(in)
		return true
	default:
		return false // a report, a drill, a test
	}
	until := e.nextOn(in.Delivery.Channels(), now)
	if len(problems) == 0 {
		in.DueAt, in.UpdatedAt = until, now
		if in.Kind == string(NoticeRecovery) {
			e.toldLate(&in.Message)
		}
		_ = e.deps.Sink.SaveIntent(in)
	} else {
		for _, id := range problems {
			if inc := e.incidents[id]; inc != nil && inc.State.Open() {
				inc.State.PutOff(until)
				e.saveIncident(inc)
			}
		}
		e.dropIntent(in, now)
	}
	e.notInPeriod(in)
	return true
}

// toldLate adds to a recovery that is told long after it when the problem
// was: "was down for 6m" alone would read like a moment ago.
func (e *Engine) toldLate(m *notify.Message) {
	if m.Group != nil {
		return // names the machines and their services, not one time
	}
	line := i18n.T(e.cfg.Lang, "msg.started", "time", m.Time.Add(-m.Duration).Format("2006-01-02 15:04:05"), "duration", i18n.Duration(m.Duration, e.cfg.Lang))
	if !strings.Contains(m.Body, line) {
		m.Body = strings.TrimSpace(m.Body + "\n" + line)
	}
}

func (e *Engine) dropIntent(in *Intent, now time.Time) {
	in.State, in.UpdatedAt = IntentDropped, now
	_ = e.deps.Sink.SaveIntent(in)
	delete(e.intents, in.ID)
}

// notInPeriod records that a notice was not sent for want of a channel
// inside its time period.
func (e *Engine) notInPeriod(in *Intent) {
	e.decideIntent(in, LedSuppressed, "no channel is inside its time period")
	mons := in.monitors()
	if len(mons) == 0 {
		mons = []string{""}
	}
	for _, m := range mons {
		e.event(Event{Type: EventNotify, Severity: "info", Monitor: m, Message: "not notified: no channel is inside its time period",
			Data: map[string]any{"msg": "not_notified_period", "kind": in.Kind}})
	}
}

// periodsChanged looks again at what waits for a time period, with the
// configuration as it is now.
func (e *Engine) periodsChanged(now time.Time) {
	when := func(chain []string) time.Time {
		if e.allOff(chain, now) {
			return e.nextOn(chain, now)
		}
		return now
	}
	for _, inc := range e.incidents {
		if s := &inc.State; s.Open() && !s.RetryAt.IsZero() && s.Undelivered == 0 {
			if at := when(e.policy(inc.Policy).Chain); !at.Equal(s.RetryAt) {
				s.RetryAt = at
				if s.ToldUp {
					s.DownAgain = at
				}
				e.saveIncident(inc)
			}
		}
	}
	for _, in := range e.intents {
		if in.Delivery.Round == 0 && in.DueAt.After(now) && untouched(in) {
			in.DueAt = when(in.Delivery.Channels())
		}
	}
}

func (e *Engine) location() *time.Location {
	if e.cfg.Location != nil {
		return e.cfg.Location
	}
	return time.Local
}

// groupMembers returns the members of a contact group usable now.
func (e *Engine) groupMembers(ch ChannelSpec, now time.Time) []ChannelSpec {
	var out []ChannelSpec
	for _, name := range ch.Members {
		if m, ok := e.cfg.Channels[name]; ok && e.inPeriod(m, now) {
			out = append(out, m)
		}
	}
	return out
}

// sendGroup notifies every member at once; the group succeeds when any
// member does. Runs outside the engine loop.
func (e *Engine) sendGroup(ctx context.Context, members []ChannelSpec, msg *notify.Message) (notify.Attempt, []notify.Attempt) {
	if len(members) == 0 {
		return notify.Attempt{Error: "none of its members is configured"}, nil
	}
	atts := make([]notify.Attempt, len(members))
	var wg sync.WaitGroup
	for i, m := range members {
		wg.Add(1)
		go func() {
			defer wg.Done()
			m2 := *msg
			atts[i] = e.deps.Send(ctx, m.Channel, &m2)
			atts[i].Channel = m.Name
		}()
	}
	wg.Wait()
	sum := notify.Attempt{}
	var errs []string
	for _, a := range atts {
		sum.Latency = max(sum.Latency, a.Latency)
		if a.OK {
			sum.OK = true
		} else {
			errs = append(errs, a.Channel+": "+a.Error)
		}
	}
	if !sum.OK {
		sum.Error = strings.Join(errs, "; ")
	}
	return sum, atts
}

// escalate sends the policy's escalation steps of open, unacknowledged
// incidents once they are old enough — one step per incident per tick.
func (e *Engine) escalate(now time.Time) {
	for _, inc := range e.incidents {
		if (inc.Kind != IncidentNormal && inc.Kind != IncidentSystem) || !inc.State.Open() || inc.State.Drill ||
			inc.State.Acked || now.Before(inc.State.SilencedUntil) {
			continue
		}
		pol := e.policy(inc.Policy)
		if inc.State.Escalated >= len(pol.Escalate) || e.maintenanceIncident(inc) || e.pausedIncident(inc) {
			continue
		}
		// The first step that is due and reaches someone: one whose
		// channels are all outside their time periods waits for them, but
		// does not hold up the next.
		n := inc.State.Escalated
		for n < len(pol.Escalate) && now.Sub(inc.State.OpenedAt) >= pol.Escalate[n].After {
			if !e.allOff(pol.Escalate[n].Channels, now) {
				break
			}
			n++
		}
		if n == len(pol.Escalate) || now.Sub(inc.State.OpenedAt) < pol.Escalate[n].After {
			continue
		}
		step := pol.Escalate[n]
		inc.State.Escalated = n + 1
		e.saveIncident(inc)
		msg := e.message(inc, PlannedNotice{Kind: NoticeEscalate, Seq: inc.State.NotifyCount}, now)
		in := &Intent{IncidentID: inc.ID, Kind: string(NoticeEscalate), Policy: inc.Policy, Message: msg,
			CreatedAt: now, DueAt: now, Chain: step.Channels, System: inc.Kind == IncidentSystem}
		if inc.Kind != IncidentSystem {
			e.observe(in, inc.Monitor)
		}
		if e.enqueue(in) {
			e.hold(in, inc, now)
		}
		e.event(Event{Type: EventIncident, Severity: "warning", Monitor: inc.Monitor,
			Message: "escalated to " + strings.Join(step.Channels, ", "),
			Data:    map[string]any{"msg": "escalated", "channels": strings.Join(step.Channels, ", "), "incident_id": inc.ID, "step": inc.State.Escalated}})
	}
}

// nagiosState names a state the way Nagios event handlers expect.
func nagiosState(s string) string {
	switch s {
	case StatusOK:
		return "OK"
	case StatusDegraded:
		return "WARNING"
	case StatusCritical:
		return "CRITICAL"
	}
	return "UNKNOWN"
}

// runHandler starts the monitor's event handler for a state change, in
// the background and at most one at a time per monitor. Nagios macros in
// its arguments are substituted and the same values are in the
// environment.
func (e *Engine) runHandler(m *MonitorSpec, t Transition, rt *monRuntime) {
	if e.runCtx == nil || e.handling[m.Name] {
		return
	}
	state, stype := nagiosState(t.To.Display()), "SOFT"
	if t.To.Hard {
		stype = "HARD"
	}
	attempt := strconv.Itoa(max(t.To.Attempt, 1))
	addr := m.Probe.Opts["address"]
	if addr == "" {
		addr = targetHost(m.Probe)
	}
	cmdline := m.Handler
	macros := map[string]string{"$SERVICESTATE$": state, "$SERVICESTATETYPE$": stype, "$SERVICEATTEMPT$": attempt,
		"$HOSTADDRESS$": addr, "$SERVICEDESC$": m.Name}
	env := []string{"UNAGIKUMA_MONITOR=" + m.Name, "UNAGIKUMA_STATE=" + state, "UNAGIKUMA_STATE_TYPE=" + stype,
		"UNAGIKUMA_ATTEMPT=" + attempt, "UNAGIKUMA_ADDRESS=" + addr, "UNAGIKUMA_REASON=" + rt.LastReason}
	timeout := e.cfg.Tunables.Duration("engine.handler-timeout")
	e.handling[m.Name] = true
	name := m.Name
	go func() {
		ctx, cancel := context.WithTimeout(e.runCtx, timeout)
		code, out, err := probe.RunHandler(ctx, cmdline, macros, env)
		cancel()
		e.do(func() {
			delete(e.handling, name)
			sev, text := "info", "event handler exited "+strconv.Itoa(code)
			if err != nil {
				sev, text = "warning", "event handler failed: "+err.Error()
			} else if code != 0 {
				sev = "warning"
			}
			e.event(Event{Type: EventSystem, Severity: sev, Monitor: name, Message: text,
				Data: map[string]any{"msg": "handler_ran", "code": code, "output": out, "state": state, "state_type": stype}})
		})
	}()
}
