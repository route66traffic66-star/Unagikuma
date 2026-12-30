package importer

import (
	"errors"
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/githubflyideas/unagikuma/internal/config"
)

const AdapterMaxBytes = 1 << 20

func placeholder(s string) bool {
	return strings.Contains(s, "$") || strings.Contains(s, "{{") || strings.Contains(s, "[CONTEXT]") || strings.Contains(s, "[ENDPOINT_") || strings.Contains(s, "[LOCAL_ADDRESS]") || strings.Contains(s, "[RANDOM_STRING_")
}
func cleanLabel(s string) bool {
	return len(s) <= 512 && !placeholder(s) && !strings.ContainsFunc(s, unicode.IsControl)
}

// adapterNote is something about a monitor that was imported anyway:
// what was not carried over, said in the report.
type adapterNote struct {
	why, todo string
	quiet     bool // about who is told, not about what is checked
}

// adapterMonitor is one monitor of a bounded adapter (Gatus, Checkmate)
// before it becomes a record. Nothing about it is dropped quietly:
// what cannot be carried at all lands in whys (the monitor is left
// out, with every reason), what is carried approximately or not at
// all lands in notes (the monitor is imported, and the report says).
type adapterMonitor struct {
	name, group, target, method, body, interval, timeout, expect, bearer, sourceType string
	// typ is the record type to build: "" or "HTTP", "PING", "TCP", "DNS".
	typ string
	// HTTP extras (Gatus conditions): a text the body must have, one it
	// must not have, JSON path check, assertions, certificate days.
	keyword, absent, keywordRegex, jsonPath, jsonExpect, jsonExpectNum, certDays string
	asserts                                                                      []string
	// DNS extras: the name to look up, its type, and (in expect) the
	// answer that must come back.
	query, qtype string
	// attempts overrides the record's attempts (Checkmate's status
	// window mapping); "" keeps the adapter default of 1.
	attempts                     string
	headers                      map[string]string
	disabled, insecure, noFollow bool
	sourceDisabled               bool // it was turned off in the source
	whys                         []string
	notes                        []adapterNote
}

// block adds a reason this monitor cannot be imported.
func (m *adapterMonitor) block(why string) { m.whys = append(m.whys, why) }

// note records something that was not carried over, or was carried
// approximately, about a monitor that is imported anyway.
func (m *adapterMonitor) note(why, todo string) {
	m.notes = append(m.notes, adapterNote{why: why, todo: todo})
}

// info records something that does not change what is checked (who is
// told): the monitor stays active.
func (m *adapterMonitor) info(why, todo string) {
	m.notes = append(m.notes, adapterNote{why: why, todo: todo, quiet: true})
}

func (m *adapterMonitor) blocked() bool { return len(m.whys) > 0 }

// joinReasons writes blocking reasons as sentences on one line.
func joinReasons(whys []string) string {
	parts := make([]string, len(whys))
	for i, w := range whys {
		w = strings.TrimSpace(w)
		if w != "" && !strings.HasSuffix(w, ".") {
			w += "."
		}
		parts[i] = w
	}
	return strings.Join(parts, " ")
}

func adapterResult(source string, monitors []adapterMonitor, existing *config.Config, o Options) *Result {
	r := &Result{Source: source, File: "upload", Area: o.Area, When: o.now(), Secrets: map[string]string{}, totalNow: o.TotalNow, totalLimit: o.TotalLimit, check: o.Check}
	used := map[string]bool{}
	for _, m := range monitors {
		recType := m.typ
		if recType == "" {
			recType = "HTTP"
		}
		it := Item{Kind: "monitor", Source: m.name, Group: m.group, Type: typeLabel(recType), Status: StatusLeftOut, Todo: "Add the check by hand if you need it."}
		// A title in monitors.conf is 1 to 64 characters.
		if !cleanLabel(m.name) || m.name == "" || len([]rune(m.name)) > 64 || !cleanLabel(m.group) {
			it.Source = "(invalid name)"
			it.Group = ""
			m.block("invalid name or group")
		}
		if m.sourceType != "" && !strings.EqualFold(m.sourceType, "http") && m.typ == "" && cleanLabel(m.sourceType) {
			it.Type = m.sourceType
		}
		keys := m.check()
		if m.blocked() {
			it.Why = joinReasons(m.whys)
			r.add(it)
			continue
		}
		// A monitor that checks less than the original did is kept paused,
		// so it cannot pass what the original failed, or fail what it passed.
		for _, n := range m.notes {
			if !n.quiet {
				m.disabled = true
			}
		}
		// Only a monitor that will be emitted needs a name; naming
		// a blocked one would pile a spurious collision reason on
		// top of the reasons that already keep it out.
		base := newNamer(nil).take(m.name, "endpoint")
		name, correctedFrom := base, ""
		var diffKeys []string
		oldInverted := false
		// The record as it would be written, for telling an unchanged
		// re-import from one whose options changed. Its secrets go to
		// a throwaway result: a skipped monitor stores none.
		cand := adapterRecord(source, base, m, keys, &Result{Secrets: map[string]string{}}, o)
		switch {
		case used[base]:
			m.block("record name collision; rename the source monitor explicitly")
		case existing != nil && (existing.HasName(base) || existing.MName == base):
			em := existingMonitor(existing, base)
			same, diff, sameTarget := false, []string(nil), false
			if em != nil {
				same, diff, sameTarget = adapterSameCheck(em, recType, cand)
			}
			switch {
			case em != nil && same:
				// Imported before, unchanged: a second run leaves
				// it as it is.
				used[base] = true
				it.Name, it.Target, it.Status, it.Todo = base, m.target, StatusSkipped, ""
				it.Why = "The same check is already here as " + base + "."
				r.add(it)
				continue
			case em == nil || !sameTarget:
				// The name is taken by a different check: nothing
				// is overwritten or renamed silently.
				m.block("record name collision; rename the source monitor explicitly")
			default:
				// The same check, but its options changed since it
				// was imported (or an older import wrote them the
				// wrong way round, as keyword=X absent=yes for a
				// text that must not appear). Skipping it would
				// keep the old options forever, so the corrected
				// check is imported paused under a -2 name and the
				// old record is left for its owner to remove.
				alt := base + "-2"
				oldInverted = em.Opts["absent"] == "yes" && (em.Opts["keyword"] != "" || em.Opts["keyword-regex"] != "")
				switch {
				case used[alt]:
					m.block("record name collision; rename the source monitor explicitly")
				case existing.HasName(alt) || existing.MName == alt:
					if em2 := existingMonitor(existing, alt); em2 != nil {
						if same2, _, _ := adapterSameCheck(em2, recType, cand); same2 {
							used[base], used[alt] = true, true
							it.Name, it.Target, it.Status, it.Todo = alt, m.target, StatusSkipped, ""
							it.Why = "The same check is already here as " + alt + "."
							r.add(it)
							continue
						}
					}
					m.block("record name collision; rename the source monitor explicitly")
				default:
					name, correctedFrom, diffKeys = alt, base, diff
					m.disabled = true
				}
			}
		}
		used[base], used[name] = true, true
		if m.blocked() {
			it.Why = joinReasons(m.whys)
			r.add(it)
			continue
		}
		rec := adapterRecord(source, name, m, keys, r, o)
		it.Name, it.Target, it.Status, it.Todo = name, m.target, StatusImported, ""
		for _, n := range m.notes {
			it.attention(n.why, n.todo)
		}
		if correctedFrom != "" {
			why := "A monitor named " + correctedFrom + " is already here, but its options differ (" + strings.Join(diffKeys, ", ") + "), so this corrected copy was imported paused as " + name + " and " + correctedFrom + " was left as it is."
			if oldInverted {
				why += " " + correctedFrom + " checks the opposite of what was meant: it asks for a text to be there and forbids only the word yes."
			}
			it.attention(why, "Compare the two, resume the one you want, and remove the other.")
		} else if m.disabled && !m.sourceDisabled {
			it.attention("It was imported paused: it checks less than the original did.", "Read the notes above, then resume it if this check is what you want.")
		}
		r.sections = append(r.sections, section{title: "Monitor", recs: []config.RecordSpec{rec}})
		r.Monitors++
		r.add(it)
	}
	r.finish()
	return r
}

// adapterSameCheck tells whether the existing monitor em is the check
// the candidate record cand would write: same type and target, and
// the same options. It also names the options that differ, and
// whether type and target at least agree (a changed-options copy may
// be imported beside it; a different check under the name may not).
// Paused or running is the owner's switch, not the check's identity,
// and a secret counts by its presence, as in checkKey.
func adapterSameCheck(em *config.Monitor, recType string, cand config.RecordSpec) (same bool, diff []string, sameTarget bool) {
	written := em.Written
	if written == "" {
		written = em.Type
	}
	candOpts, emOpts := optMap(cand.Opts), em.Opts
	sameTarget = written == recType &&
		canonicalTarget(recType, em.Target, emOpts) == canonicalTarget(recType, cand.Target, candOpts)
	if !sameTarget {
		return false, nil, false
	}
	candSet := map[string]string{}
	for _, kv := range canonicalOpts(recType, candOpts) {
		k, v, _ := strings.Cut(kv, "=")
		candSet[k] = v
	}
	emSet := map[string]string{}
	for _, kv := range canonicalOpts(recType, emOpts) {
		k, v, _ := strings.Cut(kv, "=")
		emSet[k] = v
	}
	for k, v := range candSet {
		if emSet[k] != v {
			diff = append(diff, k)
		}
	}
	for k := range emSet {
		if _, ok := candSet[k]; !ok {
			diff = append(diff, k)
		}
	}
	// What canonicalOpts leaves out because it is not the check
	// itself, an adapter record nevertheless writes: its title and
	// group, and its timing.
	if title := emOpts["title"]; title != candOpts["title"] && !(title == "" && candOpts["title"] == em.Name) {
		diff = append(diff, "title")
	}
	if em.Group != candOpts["group"] {
		diff = append(diff, "group")
	}
	if d, err := time.ParseDuration(cand.Interval); err != nil || d != em.Interval {
		diff = append(diff, "interval")
	}
	if d, err := time.ParseDuration(candOpts["timeout"]); err != nil || d != em.Timeout {
		diff = append(diff, "timeout")
	}
	if a, err := strconv.Atoi(candOpts["attempts"]); err != nil || a != em.Attempts {
		diff = append(diff, "attempts")
	}
	sort.Strings(diff)
	return len(diff) == 0, diff, true
}

// check fills in the defaults and collects a reason for anything that
// would not behave the same here; it returns the header names, sorted.
func (m *adapterMonitor) check() []string {
	switch m.typ {
	case "PING":
		if m.target == "" || strings.Contains(m.target, "://") || strings.ContainsAny(m.target, "/ \t") || placeholder(m.target) {
			m.block("only a plain host name or address, without a placeholder, can be pinged")
		}
	case "TCP":
		host, port, err := net.SplitHostPort(m.target)
		p, perr := strconv.Atoi(port)
		if err != nil || host == "" || perr != nil || p < 1 || p > 65535 || placeholder(m.target) {
			m.block("only a host:port target without a placeholder can be checked")
		}
	case "DNS":
		host := m.target
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if host == "" || strings.Contains(host, "://") || strings.ContainsAny(host, "/ \t") || placeholder(m.target) {
			m.block("only a DNS server address without a placeholder can be checked")
		}
	default: // HTTP
		u, err := url.Parse(m.target)
		if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Fragment != "" || placeholder(m.target) {
			m.block("only HTTP(S) URLs without credentials, fragments or placeholders are supported")
		}
		if m.method == "" {
			m.method = "GET"
		}
		if !contains([]string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"}, m.method) {
			m.block("unsupported HTTP method")
		}
		if placeholder(m.body) || placeholder(m.bearer) {
			m.block("unresolved secret/environment/body placeholder")
		}
	}
	if m.interval == "" {
		m.interval = "60s"
	}
	if m.timeout == "" {
		m.timeout = "10s"
	}
	for _, s := range []string{m.interval, m.timeout} {
		d, e := time.ParseDuration(s)
		if e != nil || d < time.Second || d > 24*time.Hour || d%time.Second != 0 {
			m.block("interval/timeout must be whole seconds between 1s and 24h")
		}
	}
	if m.attempts != "" {
		if a, err := strconv.Atoi(m.attempts); err != nil || a < 1 || a > 100 {
			m.block("attempts must be a number between 1 and 100")
		}
	}
	keys := make([]string, 0, len(m.headers))
	lower := map[string]bool{}
	for k, v := range m.headers {
		if m.typ != "" && m.typ != "HTTP" {
			continue // headers belong to HTTP records
		}
		lk := strings.ToLower(k)
		if !optKeyOK("header."+lk) || lower[lk] || strings.ContainsAny(v, "\r\n") || placeholder(v) {
			m.block("unsupported or duplicate header, or unresolved placeholder")
		}
		lower[lk] = true
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// adapterRecord writes the record of a checked monitor; credentials
// (body, bearer token, headers) become secrets.
func adapterRecord(source, name string, m adapterMonitor, keys []string, r *Result, o Options) config.RecordSpec {
	typ := m.typ
	if typ == "" {
		typ = "HTTP"
	}
	rec := config.RecordSpec{Name: name, Type: typ, Target: m.target}
	d, _ := time.ParseDuration(m.interval)
	rec.Interval = strconv.FormatInt(int64(d/time.Second), 10) + "s"
	add := func(k, v string) {
		if v != "" {
			rec.Opts = append(rec.Opts, config.Opt{Key: k, Value: v})
		}
	}
	secret := func(k, v string) string {
		base := strings.ToLower(source) + "_" + strings.ReplaceAll(name, "-", "_") + "_" + strings.ReplaceAll(strings.ReplaceAll(strings.ToLower(k), "-", "_"), ".", "_")
		n := base
		for i := 2; r.Secrets[n] != "" || o.SecretExists != nil && o.SecretExists(n); i++ {
			n = base + "_" + strconv.Itoa(i)
		}
		r.Secrets[n] = v
		return "${secret:" + n + "}"
	}
	add("title", m.name)
	add("group", m.group)
	switch typ {
	case "HTTP":
		add("method", m.method)
		add("expect", m.expect)
		add("keyword", m.keyword)
		add("absent", m.absent)
		add("keyword-regex", m.keywordRegex)
		add("json-path", m.jsonPath)
		add("json-expect", m.jsonExpect)
		add("json-expect-num", m.jsonExpectNum)
		for i, a := range m.asserts {
			add("assert."+strconv.Itoa(i+1), a)
		}
		add("cert-days", m.certDays)
	case "DNS":
		add("query", m.query)
		add("qtype", m.qtype)
		add("expect", m.expect)
	}
	add("timeout", m.timeout)
	if m.attempts != "" {
		add("attempts", m.attempts)
	} else {
		add("attempts", "1")
	}
	if m.disabled {
		add("disabled", "yes")
	}
	if typ == "HTTP" {
		for _, flag := range []struct {
			on  bool
			key string
		}{{m.insecure, "insecure"}, {m.noFollow, "no-follow"}} {
			if flag.on {
				add(flag.key, "yes")
			}
		}
		if m.body != "" {
			add("body", secret("body", m.body))
		}
		if m.bearer != "" {
			add("bearer", secret("bearer", m.bearer))
		}
		for _, k := range keys {
			add("header."+strings.ToLower(k), secret(k, m.headers[k]))
		}
	}
	return rec
}

// ActivationError is checked by both CLI and application before any writes.
func (r *Result) ActivationError() error {
	if r.Source == "Unagikuma" {
		for _, it := range r.Items {
			if it.Kind == "secret" && it.Status == StatusLeftOut {
				return errors.New("import blocked: add the secrets listed in the preview first")
			}
		}
	}
	if r.refused != "" {
		return errors.New("import blocked: " + r.refused)
	}
	// The bounded adapters (Gatus, Checkmate) import what they can and
	// list the rest in the report; a monitor that was left out no
	// longer blocks the ones that were carried over faithfully.
	return nil
}

// existingMonitor is the monitor of that name in the configuration, if any.
func existingMonitor(c *config.Config, name string) *config.Monitor {
	if c == nil {
		return nil
	}
	return c.FindMonitor(name)
}
