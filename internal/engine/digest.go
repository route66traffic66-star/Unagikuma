package engine

import (
	"slices"
	"strings"
	"time"

	"github.com/githubflyideas/unagikuma/internal/i18n"
	"github.com/githubflyideas/unagikuma/internal/notify"
	"github.com/githubflyideas/unagikuma/internal/probe"
)

// A digest says what kind of problem it is, because the reader acts on
// that: services failing need their owners now; name resolution failing
// for several monitors at once is the network team's. Targets that do
// not answer are not grouped by address block: a block says nothing
// certain about which switch or link failed.

// queuedSince is when a notice began to wait for its turn. What it waited
// before that was on purpose: for the rest of its machine, or for delay=.
func (in *Intent) queuedSince() time.Time {
	t := in.CreatedAt
	for _, o := range []time.Time{in.DueAt, in.ready} {
		if o.After(t) {
			t = o
		}
	}
	return t
}

// says names the monitors a notice counts as failing and as fine again.
func (in *Intent) says() (down, back []string) {
	switch {
	case in.down != nil || in.back != nil:
		return in.down, in.back
	case in.Message.Group != nil: // after a restart: those the message names
		return in.Message.Group.Counted(in.Kind)
	case NoticeKind(in.Kind) == NoticeRecovery:
		return nil, in.monitors()
	}
	return in.monitors(), nil
}

// standing says which monitors fail after all the notices of q, in the
// order they were queued: the last one about a monitor counts.
func standing(q []*Intent) (failing map[string]bool, down, back int) {
	failing = map[string]bool{}
	for _, in := range q {
		d, b := in.says()
		for _, m := range d {
			failing[m] = true
		}
		for _, m := range b {
			failing[m] = false
		}
	}
	for _, f := range failing {
		if f {
			down++
		} else {
			back++
		}
	}
	return failing, down, back
}

// classify splits the notices of a digest into service problems and the
// one network cause it can name with certainty: names failing to resolve
// together (notify.group-min or more distinct monitors). Targets that do
// not answer are not grouped by address: an address block says nothing
// certain about a switch or a link.
//
// Recoveries classify by the failure they end, so the summary that says
// the names resolve again goes to the network chain that heard they did
// not, and closes the incident that summary opened there.
func (e *Engine) classify(q []*Intent) (service, dns []*Intent) {
	names := map[string]bool{}
	for _, in := range q {
		if mons, ok := e.dnsMonitors(in); ok {
			dns = append(dns, in)
			for _, m := range mons {
				names[m] = true
			}
		} else {
			service = append(service, in)
		}
	}
	if len(names) < max(2, e.cfg.Tunables.Int("notify.group-min")) {
		return q, nil
	}
	return service, dns
}

// dnsMonitors names the monitors a notice speaks for when every one of
// them failed to resolve its name: the failure notices, and the
// recoveries that end such failures. A notice about a mix stays with
// the services; it cannot be split.
func (e *Engine) dnsMonitors(in *Intent) ([]string, bool) {
	reason := map[string]string{}
	add := func(monitor, why string) {
		if monitor == "" {
			return
		}
		if _, seen := reason[monitor]; !seen || why != "" {
			reason[monitor] = why
		}
	}
	for _, id := range in.about() {
		if inc := e.incidents[id]; inc != nil {
			add(inc.Monitor, inc.Reason)
		}
	}
	if g := in.Message.Group; g != nil {
		for _, h := range g.Hosts {
			for _, it := range h.Down {
				add(it.Monitor, it.Reason)
			}
			for _, it := range h.Pending {
				// The message speaks for the pending services too:
				// one failing for another reason makes the group a
				// mix, not names failing to resolve together.
				add(it.Monitor, it.Reason)
			}
			for _, it := range h.Back {
				// A group recovery clears the reason of the services
				// that are back; their incidents still carry it.
				add(it.Monitor, it.Reason)
				if reason[it.Monitor] == "" {
					if inc := e.incidentOf(it.Monitor); inc != nil {
						reason[it.Monitor] = inc.Reason
					}
				}
			}
		}
	} else if len(reason) == 0 {
		why := in.Message.Reason
		if why == "" {
			if rt := e.states[in.Message.Monitor]; rt != nil {
				why = rt.LastReason
			}
		}
		add(in.Message.Monitor, why)
	}
	if len(reason) == 0 {
		return nil, false
	}
	mons := make([]string, 0, len(reason))
	for m, why := range reason {
		if why != probe.ReasonDNSResolve {
			return nil, false
		}
		mons = append(mons, m)
	}
	return mons, true
}

// incidentOf is a monitor's current incident, open or just resolved:
// the indexes keep pointing at it until the next failure replaces it.
func (e *Engine) incidentOf(monitor string) *Incident {
	if inc := e.byMonitor[monitor]; inc != nil {
		return inc
	}
	if inc := e.lowByMon[monitor]; inc != nil {
		return inc
	}
	return e.regional[monitor]
}

// allLow reports whether every notice of q is a low-priority one: a
// summary of minor problems must not borrow the urgency of a failure.
func allLow(q []*Intent) bool {
	if len(q) == 0 {
		return false
	}
	for _, in := range q {
		if in.Message.Priority != "low" {
			return false
		}
	}
	return true
}

// summary is what a digest says of the services in q. The title counts
// services, not notices, and says whether they fail or are fine again: a
// summary of recoveries that asks to act now sends people looking for a
// failure that is over. What still fails comes first.
func (e *Engine) summary(q []*Intent) (title, status string, lines []string) {
	failing, down, back := standing(q)
	var over []string
	for _, in := range q {
		about, _ := in.says()
		if slices.ContainsFunc(about, func(m string) bool { return failing[m] }) || len(in.monitors()) == 0 {
			lines = append(lines, digestLine(in))
		} else {
			over = append(over, digestLine(in))
		}
	}
	lines = append(lines, over...)
	switch {
	case back > 0 && down == 0:
		title, status = e.text("digest_back_title", back), StatusOK
	case allLow(q) && back > 0:
		title = e.text("digest_low_mixed_title", down, back)
	case allLow(q):
		title = e.text("digest_low_title", max(down, len(lines)))
	case down > 0 && back > 0:
		title = e.text("digest_mixed_title", down, back)
	default:
		title = e.text("digest_service_title", max(down, len(lines)))
	}
	return title, status, lines
}

// dnsSummary describes names that fail to resolve together, or that
// resolve again: the latter is a recovery, said as one, so it closes
// the incident the failure summary opened instead of opening another.
func (e *Engine) dnsSummary(q []*Intent) (title, status, body string) {
	_, down, back := standing(q)
	lines := make([]string, len(q))
	for i, in := range q {
		lines[i] = digestLine(in)
	}
	if down == 0 && back > 0 {
		return e.text("digest_back_title", back), StatusOK, strings.Join(lines, "\n")
	}
	return e.text("digest_network_title", down), "", e.text("digest_dns", down) + "\n" + strings.Join(lines, "\n")
}

// failuresIn lists the incidents whose failure the notices tell.
func failuresIn(q []*Intent) (ids []int64) {
	for _, in := range q {
		if NoticeKind(in.Kind) != NoticeRecovery {
			ids = append(ids, in.about()...)
		}
	}
	return ids
}

// digestLine is one merged notice as people read it: what happened to
// which monitor, why and for how long ("Problem: web — connection
// refused (5m)").
func digestLine(in *Intent) string {
	m := in.Message
	name := m.Title
	if name == "" {
		name = m.Monitor
	}
	line := i18n.T(m.Lang, "msg.kind."+in.Kind) + ": " + name
	if m.Reason != "" && m.Reason != "ok" && NoticeKind(in.Kind) != NoticeRecovery {
		line += " — " + i18n.T(m.Lang, "reason."+m.Reason)
	}
	if m.Duration >= time.Minute {
		line += " (" + i18n.Duration(m.Duration.Round(time.Minute), m.Lang) + ")"
	}
	obs := m.Observations
	if obs == nil && in.obs != nil {
		// Built in the engine loop: never wait for the store here. The
		// read was started ahead when the alert was queued or restored.
		obs = in.obs.ready()
	}
	if obs != nil {
		line += " — " + i18n.T(m.Lang, "msg.observations", "table", notify.ObservationText(m.Lang, obs, m.Site))
	}
	return line
}

// scopeStillOpen reports whether an incident of the policy's digest
// scope is still open: the network scope when the policy has a network
// chain, the minor scope for a summary of minor problems only, the
// service scope otherwise (every incident, when there is no network
// chain to take the name failures). A recovery summary must not
// resolve the standing incident while its scope is still down.
func (e *Engine) scopeStillOpen(pol string, network, low bool) bool {
	for _, inc := range e.incidents {
		if inc.Policy != pol || !inc.State.Open() || inc.State.Drill {
			continue
		}
		if low != (inc.Kind == IncidentLow || inc.Kind == IncidentRegional) {
			continue
		}
		if !low && inc.Kind != IncidentNormal {
			continue
		}
		dns := inc.Reason == probe.ReasonDNSResolve
		switch {
		case network && !dns:
			continue
		case !network && dns && len(e.policy(pol).Network) > 0:
			continue // the network summary's ticket, not this one
		}
		return true
	}
	return false
}
