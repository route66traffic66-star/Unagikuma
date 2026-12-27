package engine

import (
	"fmt"
	"time"

	"github.com/githubflyideas/unagikuma/internal/probe"
)

// Reasons of an incident about a service that works, but not well: it
// answers too slowly, or its check says something else is not right (a
// warning limit, lost packets, a certificate near its end).
const (
	reasonSlow     = "slow"
	reasonDegraded = "degraded"
)

// tellsSlow is the notification policy of a monitor's slowness. Nobody is
// told of it unless the monitor or its policy says so (notify-degraded=).
func tellsSlow(m *MonitorSpec, pol PolicySpec) NotifyPolicy {
	p := pol.Notify
	if m != nil && m.NotifyDegraded != "" {
		p.NotifyDegraded = m.NotifyDegraded == "yes"
	}
	return p
}

// countSlow counts the checks in a row that were slow or degraded, and
// those that were not. A check that could not judge counts for neither.
func (rt *monRuntime) countSlow(v Verdict) {
	switch {
	case v.Kind == VerdictUnknown:
	case rt.State.Avail != StatusOK:
		rt.unwell, rt.well = 0, 0
	case rt.SlowSince.IsZero():
		rt.unwell, rt.well = 0, rt.well+1
	default:
		rt.unwell, rt.well = rt.unwell+1, 0
	}
}

// judgeSlow opens and ends the low-priority incident of a monitor that is
// slow or degraded. Like a failure it is confirmed by attempts= checks in
// a row and over after recover-attempts= good ones, so that one late
// answer, or a service around its limit, tells nobody.
func (e *Engine) judgeSlow(m *MonitorSpec, rt *monRuntime, t Transition, pol PolicySpec, now time.Time) {
	inc, np := e.lowByMon[m.Name], tellsSlow(m, pol)
	open := inc != nil && inc.State.Open()
	switch {
	case open && t.To.Avail == StatusCritical && t.To.Hard:
		// Slow became down: the failure incident takes over. Saying
		// "no longer slow" now would read like good news.
		e.supersedeLow(m.Name, inc, now)
	case open && rt.well >= max(1, m.RecoverAttempts):
		notices := Recover(&inc.State, now, np)
		e.expireNotices(inc, now)
		e.saveIncident(inc)
		e.event(Event{Type: EventIncident, Severity: "info", Monitor: m.Name, Message: "incident resolved",
			Data: map[string]any{"msg": "incident_resolved", "incident_id": inc.ID, "duration_s": int(now.Sub(inc.State.Since()).Seconds()), "notified": inc.State.NotifyCount}})
		e.notices(inc, notices, now)
	case !open && np.NotifyDegraded && rt.unwell >= max(1, m.Attempts):
		e.openLow(m, rt, pol, np, now)
	}
}

// openLow opens the low-priority incident of a slow or degraded monitor,
// or reopens the one that ended a moment ago.
func (e *Engine) openLow(m *MonitorSpec, rt *monRuntime, pol PolicySpec, np NotifyPolicy, now time.Time) {
	inc := e.lowByMon[m.Name]
	var notices []PlannedNotice
	if inc != nil && inc.State.Reopenable(now, np) {
		var events []string
		_, notices, events = Fail(&inc.State, now, "", np)
		for _, ev := range events {
			e.incidentEvent(inc, ev)
		}
	} else {
		if inc != nil {
			e.retireIncident(inc)
		}
		inc = &Incident{Monitor: m.Name, Kind: IncidentLow, Policy: pol.Name, Title: m.Title,
			State: IncidentState{Low: true, OpenedAt: now, FailedAt: rt.SlowSince, HardAt: now, Tracked: true}}
	}
	inc.Reason, inc.Detail = slowReason(m, rt)
	if len(notices) == 0 && inc.State.NotifyCount == 0 {
		notices, _ = Advance(&inc.State, now, np)
	}
	e.saveIncident(inc)
	e.lowByMon[m.Name] = inc
	e.incidents[inc.ID] = inc
	e.notices(inc, notices, now)
}

// slowReason says what is not well about a service that works: that it
// answers slowly, with the time it took and the limit, or what its check
// found.
func slowReason(m *MonitorSpec, rt *monRuntime) (reason, detail string) {
	if l := rt.LastResult.Latency; m.SlowAfter > 0 && l > m.SlowAfter {
		return reasonSlow, fmt.Sprintf("answered in %s, limit %s", round(l), round(m.SlowAfter))
	}
	if r := rt.LastResult.Reason; r != "" && r != probe.ReasonOK {
		return r, rt.LastDetail
	}
	return reasonDegraded, rt.LastDetail
}

// round is a duration as people read it: 640ms, 2.4s.
func round(d time.Duration) time.Duration {
	if d < time.Second {
		return max(d.Round(time.Millisecond), time.Millisecond)
	}
	return d.Round(100 * time.Millisecond)
}

// supersedeLow closes a monitor's low-priority incident without a
// notification: a failure incident replaces it.
func (e *Engine) supersedeLow(name string, inc *Incident, now time.Time) {
	if inc.State.ResolvedAt.IsZero() {
		inc.State.ResolvedAt = now
	}
	inc.State.Closed = true
	inc.Detail = "superseded by a failure"
	e.saveIncident(inc)
	e.retireIncident(inc)
	delete(e.lowByMon, name)
	e.event(Event{Type: EventIncident, Severity: "info", Monitor: name, Message: "degraded incident closed: the monitor failed", Data: map[string]any{"msg": "degraded_superseded", "incident_id": inc.ID}})
}
