package config

import (
	"fmt"
	"sort"
	"strings"
)

// Change is one record-level difference between two configurations.
type Change struct {
	Kind   string      `json:"kind"`   // added | removed | changed
	Record string      `json:"record"` // record name
	Type   string      `json:"type"`   // MONITOR CHANNEL POLICY NODE STATUSPAGE MAINT PERIOD SETTINGS
	Class  ChangeClass `json:"class"`  // for changed monitors
	Fields []string    `json:"fields,omitempty"`
}

// Summary counts changes.
type Summary struct {
	Added   int `json:"added"`
	Removed int `json:"removed"`
	Changed int `json:"changed"`
}

// Summarize counts a change list.
func Summarize(cs []Change) Summary {
	var s Summary
	for _, c := range cs {
		switch c.Kind {
		case "added":
			s.Added++
		case "removed":
			s.Removed++
		default:
			s.Changed++
		}
	}
	return s
}

// Diff compares two configurations record by record (effective values).
func Diff(a, b *Config) []Change {
	var out []Change
	am, bm := map[string]*Monitor{}, map[string]*Monitor{}
	for _, m := range a.Monitors {
		am[m.Name] = m
	}
	for _, m := range b.Monitors {
		bm[m.Name] = m
	}
	for _, m := range b.Monitors {
		old, ok := am[m.Name]
		if !ok {
			out = append(out, Change{Kind: "added", Record: m.Name, Type: "MONITOR"})
			continue
		}
		cls, fields := ClassifyChange(old, m), diffOpts(old, m)
		if old.Area != m.Area { // moved to another $SCOPE, as written otherwise
			cls, fields = max(cls, ChangeMeta), append(fields, "scope")
		}
		if cls != ChangeNone {
			out = append(out, Change{Kind: "changed", Record: m.Name, Type: "MONITOR", Class: cls, Fields: fields})
		}
	}
	for _, m := range a.Monitors {
		if _, ok := bm[m.Name]; !ok {
			out = append(out, Change{Kind: "removed", Record: m.Name, Type: "MONITOR"})
		}
	}
	// Everything a record says is compared, and nothing of where it stands:
	// a comment or an empty line above it changes no record.
	channel := func(c *Channel) (string, string) {
		x := *c
		x.Pos, x.Lines, x.Aside = Pos{}, [2]int{}, nil
		return c.Name, fmt.Sprintf("%+v", x)
	}
	policy := func(p *Policy) (string, string) {
		x := *p
		x.Pos, x.Lines = Pos{}, [2]int{}
		return p.Name, fmt.Sprintf("%+v", x)
	}
	node := func(n *Node) (string, string) {
		x := *n
		x.Pos, x.Lines = Pos{}, [2]int{}
		return n.Name, fmt.Sprintf("%+v", x)
	}
	page := func(sp *StatusPage) (string, string) {
		x := *sp
		x.Pos, x.subscribePos, x.Lines = Pos{}, Pos{}, [2]int{}
		return sp.Name, fmt.Sprintf("%+v", x)
	}
	maint := func(m *Maint) (string, string) {
		when, cron := m.Schedule, ""
		if when.Cron != nil {
			when.Cron, cron = nil, fmt.Sprintf("%+v", *when.Cron)
		}
		sel := ""
		if m.Select != nil {
			sel = m.Select.String()
		}
		return m.Name, fmt.Sprintf("%q %q %+v %s %t", m.Title, sel, when, cron, m.Notify)
	}
	period := func(p *Period) (string, string) { return p.Name, fmt.Sprintf("%+v", p.Spec) }
	out = append(out, diffNamed("CHANNEL", names(a.Channels, channel), names(b.Channels, channel))...)
	out = append(out, diffNamed("POLICY", names(a.Policies, policy), names(b.Policies, policy))...)
	out = append(out, diffNamed("NODE", names(a.Nodes, node), names(b.Nodes, node))...)
	out = append(out, diffNamed("STATUSPAGE", names(a.StatusPages, page), names(b.StatusPages, page))...)
	out = append(out, diffNamed("MAINT", names(a.Maints, maint), names(b.Maints, maint))...)
	out = append(out, diffNamed("PERIOD", names(a.Periods, period), names(b.Periods, period))...)
	settings := func(c *Config) string {
		return fmt.Sprint(c.MName, c.RName, c.Defaults, c.Dialect, c.Tunables.Overrides(), c.Tags)
	}
	if settings(a) != settings(b) {
		out = append(out, Change{Kind: "changed", Record: "@", Type: "SETTINGS"})
	}
	return out
}

func names[T any](xs []T, f func(T) (string, string)) map[string]string {
	m := map[string]string{}
	for _, x := range xs {
		k, v := f(x)
		m[k] = v
	}
	return m
}

func diffNamed(typ string, a, b map[string]string) []Change {
	var out []Change
	keys := make([]string, 0, len(a)+len(b))
	seen := map[string]bool{}
	for k := range a {
		keys, seen[k] = append(keys, k), true
	}
	for k := range b {
		if !seen[k] {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		av, aok := a[k]
		bv, bok := b[k]
		switch {
		case !aok:
			out = append(out, Change{Kind: "added", Record: k, Type: typ})
		case !bok:
			out = append(out, Change{Kind: "removed", Record: k, Type: typ})
		case av != bv:
			out = append(out, Change{Kind: "changed", Record: k, Type: typ})
		}
	}
	return out
}

func diffOpts(a, b *Monitor) []string {
	var out []string
	if a.Type != b.Type {
		out = append(out, "type")
	}
	if a.Target != b.Target {
		out = append(out, "target")
	}
	if a.Interval != b.Interval {
		out = append(out, "interval")
	}
	keys := map[string]bool{}
	for k := range a.Opts {
		keys[k] = true
	}
	for k := range b.Opts {
		keys[k] = true
	}
	for k := range keys {
		if a.Opts[k] != b.Opts[k] {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// UnifiedDiff renders a line diff of two texts (for history views).
func UnifiedDiff(a, b string) string {
	al, bl := strings.Split(a, "\n"), strings.Split(b, "\n")
	// LCS table; files are small (hundreds to a few thousand lines).
	n, m := len(al), len(bl)
	if n*m > 25_000_000 {
		return "(files too large to diff)"
	}
	lcs := make([][]int32, n+1)
	for i := range lcs {
		lcs[i] = make([]int32, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if al[i] == bl[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}
	var out strings.Builder
	i, j := 0, 0
	for i < n || j < m {
		switch {
		case i < n && j < m && al[i] == bl[j]:
			out.WriteString("  " + al[i] + "\n")
			i++
			j++
		case j < m && (i == n || lcs[i][j+1] >= lcs[i+1][j]):
			out.WriteString("+ " + bl[j] + "\n")
			j++
		default:
			out.WriteString("- " + al[i] + "\n")
			i++
		}
	}
	return out.String()
}
