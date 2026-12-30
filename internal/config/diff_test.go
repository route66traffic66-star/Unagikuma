package config

import (
	"strings"
	"testing"
)

const diffBase = `$FILE revision=7
ops     IN CHANNEL webhook url=https://example.com/a
two     IN CHANNEL webhook url=https://example.com/b
grp     IN CHANNEL group members=ops
work    IN PERIOD "mon-fri 09:00-18:00"
night   IN POLICY chain=ops repeat=1h escalate=30m:two
default IN POLICY chain=grp
page    IN STATUSPAGE "Service status" select="name:web" subscribe=mail
mail    IN CHANNEL email to=a@example.com
web     IN HTTP https://example.com/
w1      IN MAINT "Work" select="name:web" every=day start=01:00 duration=1h
w2      IN MAINT "Other" select="name:web" cron="0 3 * * 1" duration=1h
node2   IN NODE "Second"
$SCOPE node2
db      IN TCP 192.0.2.1:5432
`

// Comments and layout are not changes, and everything a record says is one:
// "unagikuma apply" does nothing when the list is empty, so a window, a
// period or a group's members left out of it were never applied.
func TestDiffOfRecords(t *testing.T) {
	load := func(text string) *Config {
		_, c, diags := Load("x", []byte(text), Options{})
		if HasErrors(diags) {
			t.Fatalf("%v\n%s", diags, text)
		}
		return c
	}
	base := load(diffBase)
	if cs := Diff(base, load(strings.Replace(diffBase, "ops ", "; a comment\n\n; and another\nops ", 1))); len(cs) != 0 {
		t.Errorf("a comment counts as %+v", cs)
	}
	for _, c := range []struct{ old, new, want string }{
		{"start=01:00", "start=03:00", "changed MAINT w1"},
		{`"0 3 * * 1"`, `"0 3 * * 2"`, "changed MAINT w2"},
		{`"Other" select="name:web"`, `"Other" select="name:web,db"`, "changed MAINT w2"},
		{"w2      IN MAINT \"Other\" select=\"name:web\" cron=\"0 3 * * 1\" duration=1h\n", "", "removed MAINT w2"},
		{"09:00-18:00", "08:00-18:00", "changed PERIOD work"},
		{"members=ops", "members=ops,two", "changed CHANNEL grp"},
		{"https://example.com/b", "https://example.com/b period=work", "changed CHANNEL two"},
		{"https://example.com/b", "https://example.com/b report=no", "changed CHANNEL two"},
		{"escalate=30m:two", "escalate=40m:two", "changed POLICY night"},
		{"subscribe=mail", "subscribe=mail theme=dark", "changed STATUSPAGE page"},
		{"revision=7", "revision=7 master=hq", "changed SETTINGS @"},
		{"$SCOPE node2\n", "", "changed MONITOR db"},
		{`"Second"`, `"Second" region=eu`, "changed NODE node2"},
	} {
		if !strings.Contains(diffBase, c.old) {
			t.Fatalf("%q is not in the text", c.old)
		}
		cs := Diff(base, load(strings.Replace(diffBase, c.old, c.new, 1)))
		if len(cs) != 1 || cs[0].Kind+" "+cs[0].Type+" "+cs[0].Record != c.want {
			t.Errorf("%q to %q: %+v, want %s", c.old, c.new, cs, c.want)
		}
	}
}
