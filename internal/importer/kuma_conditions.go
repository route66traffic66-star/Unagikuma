package importer

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/githubflyideas/unagikuma/internal/probe"
)

// Uptime Kuma 2 can hold a check's answer against conditions: the record a
// name must have, the number a query must return. One that a check here
// can judge is carried over; any other is named in the report, and the
// monitor stays paused, for without it the check passes what Uptime Kuma
// failed.

type kumaCondition struct {
	Type     string          `json:"type"`
	AndOr    string          `json:"andOr"`
	Variable string          `json:"variable"`
	Operator string          `json:"operator"`
	Value    any             `json:"value"`
	Children []kumaCondition `json:"children"`
}

// kumaConditions is the list, also when the backup holds it as text.
type kumaConditions []kumaCondition

func (l *kumaConditions) UnmarshalJSON(b []byte) error {
	var text string
	if json.Unmarshal(b, &text) == nil {
		b = []byte(text)
	}
	var out []kumaCondition
	_ = json.Unmarshal(b, &out) // anything else is no list
	*l = out
	return nil
}

func (c kumaCondition) value() string {
	switch v := c.Value.(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return ""
}

// one is the only condition of the list, ok when there is just one.
func (l kumaConditions) one() (kumaCondition, bool) {
	for len(l) == 1 && l[0].Type == "group" {
		l = l[0].Children
	}
	if len(l) != 1 {
		return kumaCondition{}, false
	}
	return l[0], true
}

func (l kumaConditions) text() string {
	var s strings.Builder
	for i, c := range l {
		if i > 0 {
			s.WriteString(" " + titleOr(c.AndOr, "and") + " ")
		}
		if c.Type == "group" {
			s.WriteString("(" + kumaConditions(c.Children).text() + ")")
			continue
		}
		s.WriteString(c.Variable + " " + strings.ReplaceAll(c.Operator, "_", " ") + " “" + c.value() + "”")
	}
	return s.String()
}

// conditionsLeft keeps a monitor paused whose conditions are not carried over.
func (b *kumaSpec) conditionsLeft(todo string) {
	b.degraded("Its conditions are not carried over: "+truncate(b.m.Conditions.text(), 200)+".", todo)
}

// conditions carries over what the answer is held against, for the monitor
// types of Uptime Kuma that have conditions.
func (b *kumaSpec) conditions() {
	if len(b.m.Conditions) == 0 {
		return
	}
	switch b.m.Type {
	case "dns":
		b.dnsConditions()
	case "postgres", "mysql", "sqlserver":
		// With the query, in query().
	default:
		b.conditionsLeft("Set what the answer must hold on the monitor.")
	}
}

// dnsConditions: one record of the answer has to meet them.
func (b *kumaSpec) dnsConditions() {
	c, ok := b.m.Conditions.one()
	whole := false // expect= names the whole record of these types
	switch strings.ToUpper(titleOr(b.m.DNSResolveType, "A")) {
	case "A", "AAAA", "CNAME", "NS", "PTR":
		whole = true
	}
	switch v := c.value(); {
	case !ok || c.Variable != "record" || v == "":
	case c.Operator == "equals":
		b.add("expect", v)
		if !whole {
			b.it.attention("Uptime Kuma compared the whole record with “"+truncate(v, 80)+"”; here the record must contain it.", "")
		}
		return
	case c.Operator == "contains" && !whole:
		b.add("expect", v)
		return
	}
	b.conditionsLeft("Set expect= to a record the answer must hold, or expect-all= to all of them.")
}

// breachOf is the limit a number breaks when it does not meet a condition.
var breachOf = map[string]string{"equals": "!=", "num_equals": "!=", "not_equals": "==", "num_not_equals": "==",
	"lt": ">=", "lte": ">", "gt": "<=", "gte": "<"}

// query carries over a database monitor's statement when a condition judges
// the number it returns. Without one only its success counted, and what it
// returns may be no number.
func (b *kumaSpec) query() {
	m := b.m
	q := strings.Join(strings.Fields(strings.TrimSuffix(strings.TrimSpace(m.DBQuery), ";")), " ")
	if len(m.Conditions) == 0 {
		if q != "" && !strings.EqualFold(q, "select 1") {
			b.it.attention("It signs in and runs SELECT 1; the query Uptime Kuma ran is not carried over.", "Set query= to a SELECT that returns one number to have it judged.")
		}
		return
	}
	c, ok := b.m.Conditions.one()
	breach := breachOf[c.Operator]
	if _, err := strconv.ParseFloat(c.value(), 64); ok && c.Variable == "result" && breach != "" && err == nil {
		opts := map[string]string{"proto": strings.ToLower(b.spec.Type), "query": m.DBQuery, "crit": breach + c.value()}
		for _, o := range b.opts {
			opts[o.Key] = o.Value
		}
		if q = strings.TrimSpace(m.DBQuery); probe.Validate(probe.Spec{Type: "TCP", Target: "db:1", Opts: opts}) == nil {
			b.add("query", q)
			b.add("crit", breach+c.value())
			return
		}
	}
	b.conditionsLeft("Set query= to a SELECT that returns one number, and crit= to the limit it must not break.")
}
