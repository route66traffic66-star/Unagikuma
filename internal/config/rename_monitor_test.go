package config

import (
	"strings"
	"testing"
)

// A monitor's new name goes everywhere the file names it: its windows and
// pages, the monitors that depend on it and the COMPOSITE it is part of.
// Everything else of the file stays as written.
func TestRenameMonitorFollowsReferences(t *testing.T) {
	const before = `$FILE revision=7
web     IN HTTP https://example.com/ title="web of the shop"
web2    IN HTTP https://example.com/2 parent=web
db      IN TCP 192.0.2.1:5432 parent=router,web ; needs the web
router  IN PING 192.0.2.2
all     IN COMPOSITE members=web,db need=1
w1      IN MAINT "One" select="name:web,db" at="2027-01-01 10:00" duration=1h
w2      IN MAINT "Two" select="type:http -name:Web group:web" at="2027-01-01 10:00" duration=1h
w3      IN MAINT "Three" select="name:/^web/" at="2027-01-01 10:00" duration=1h
w4      IN MAINT "Four" select="web" at="2027-01-01 10:00" duration=1h
p1      IN STATUSPAGE "Page" select="name:db,web2,web"
p2      IN STATUSPAGE "Other"    select="name:db"
`
	f, diags := Parse("monitors.conf", []byte(before))
	if HasErrors(diags) {
		t.Fatal(diags)
	}
	if err := f.RenameMonitor("web", "shop"); err != nil {
		t.Fatal(err)
	}
	got := string(f.Bytes())
	for _, want := range []string{
		"shop     IN HTTP https://example.com/ title=\"web of the shop\"\n",
		"parent=shop\n", "parent=router,shop ; needs the web\n", "members=shop,db need=1\n",
		`select="name:shop,db"`, `select="type:http -name:shop group:web"`, `select="name:/^web/"`, `select=web `,
		`select="name:db,web2,shop"`, "p2      IN STATUSPAGE \"Other\"    select=\"name:db\"\n",
	} {
		if !strings.Contains(strings.ReplaceAll(got, `select="web"`, "select=web"), want) {
			t.Errorf("%q missing from:\n%s", want, got)
		}
	}
	if _, diags := Parse("monitors.conf", f.Bytes()); HasErrors(diags) {
		t.Fatal(diags)
	}
	if err := f.RenameMonitor("p1", "x"); err == nil {
		t.Error("a status page renamed as a monitor")
	}
	if err := f.RenameMonitor("shop", "db"); err == nil {
		t.Error("renamed onto a name in use")
	}
}

// name: does not mind case: a second monitor that answers to the old name
// stays selected.
func TestRenameMonitorSameNameInOtherCase(t *testing.T) {
	f, _ := Parse("monitors.conf", []byte("$FILE revision=7\nWeb IN PING 192.0.2.1\nweb IN PING 192.0.2.2\np IN STATUSPAGE \"P\" select=\"name:web\"\n"))
	if err := f.RenameMonitor("web", "shop"); err != nil {
		t.Fatal(err)
	}
	r, _ := f.Record("p")
	sel, err := ParseSelector(optValue(r, "select"))
	if err != nil || !sel.Match(&Monitor{Name: "Web"}) || !sel.Match(&Monitor{Name: "shop"}) {
		t.Fatalf("%s %v", optValue(r, "select"), err)
	}
}

func TestRenameInSelector(t *testing.T) {
	for in, want := range map[string]string{
		`name:web`:                  `name:shop`,
		`NAME:WEB`:                  `NAME:shop`,
		`name:"web",db  tag:web`:    `name:"shop",db  tag:web`,
		`"name:web" x`:              `"name:shop" x`,
		`name:"a,web"`:              `name:"a,shop"`,
		`-name:web`:                 `-name:shop`,
		`name:webs,my-web`:          `name:webs,my-web`,
		`title:web web name:/web/`:  `title:web web name:/web/`,
		``:                          ``,
		`https://name:web/ name:db`: `https://name:web/ name:db`,
	} {
		if got := renameInSelector(in, "web", "shop"); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
