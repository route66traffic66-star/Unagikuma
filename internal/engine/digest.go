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
	slow := map[string]bool{} // it works, only not well
	for _, in := range q {
		d, b := in.says()
		for _, m := range d {
			failing[m], slow[m] = true, in.Message.Slow
		}
		for _, m := range b {
			failing[m] = false
		}
	}
	for m, f := range failing {
		switch {
		case !f:
			back++
		case !slow[m]:
			down++
		}
	}
	return failing, down, back
}

// classify splits the notices of a digest into service problems and the
// one network cause it can name with certainty: names failing to resolve
// together (notify.group-min or more). Targets that do not answer are not
// grouped by address: an address block says nothing certain about a
// switch or a link.
func (e *Engine) classify(q []*Intent) (service, dns []*Intent) {
	for _, in := range q {
		rt := e.states[in.Message.Monitor]
		if rt != nil && NoticeKind(in.Kind) != NoticeRecovery && rt.LastReason == probe.ReasonDNSResolve {
			dns = append(dns, in)
		} else {
			service = append(service, in)
		}
	}
	if len(dns) < max(2, e.cfg.Tunables.Int("notify.group-min")) {
		return q, nil
	}
	return service, dns
}

// summary is what a digest says of the services in q. The title counts
// services, not notices, and says whether they fail or are fine again: a
// summary of recoveries that asks to act now sends people looking for a
// failure that is over. What still fails comes first.
func (e *Engine) summary(q []*Intent) (title, status string, lines []string) {
	failing, down, back := standing(q)
	var over []string
	unnamed := 0
	for _, in := range q {
		about, _ := in.says()
		if len(in.monitors()) == 0 {
			unnamed++
		}
		if slices.ContainsFunc(about, func(m string) bool { return failing[m] }) || len(in.monitors()) == 0 {
			lines = append(lines, digestLine(in))
		} else {
			over = append(over, digestLine(in))
		}
	}
	lines = append(lines, over...)
	switch {
	case down > 0 && back > 0:
		title = e.text("digest_mixed_title", down, back)
	case down+unnamed == 0 && len(failing) > back:
		title, status = e.text("digest_slow_title", len(failing)-back), StatusDegraded
	case back > 0:
		title, status = e.text("digest_back_title", back), StatusOK
	default:
		title = e.text("digest_service_title", down+unnamed)
	}
	return title, status, lines
}

// dnsSummary describes names that fail to resolve together.
func (e *Engine) dnsSummary(q []*Intent) (title, body string) {
	_, n, _ := standing(q)
	lines := make([]string, len(q))
	for i, in := range q {
		lines[i] = digestLine(in)
	}
	return e.text("digest_network_title", n), e.text("digest_dns", n) + "\n" + strings.Join(lines, "\n")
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
