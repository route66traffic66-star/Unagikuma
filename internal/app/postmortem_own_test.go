package app

import (
	"testing"
	"time"

	"github.com/githubflyideas/unagikuma/internal/engine"
)

// The report of a problem of this site's own monitor says what the monitor
// checks, on the web page and from the command line: it used to say that
// the monitor is no longer configured.
func TestReportOfOwnMonitor(t *testing.T) {
	a, _, _, dir := newApp(t, testConfig)
	t.Cleanup(func() { a.store.Close() })
	if _, diags, err := a.SetSiteLocal("own IN PING 192.0.2.7\n", "admin"); err != nil {
		t.Fatal(err, diags)
	}
	inc := &engine.Incident{Monitor: "own", Kind: engine.IncidentNormal}
	if err := a.store.SaveIncident(inc); err != nil {
		t.Fatal(err)
	}
	web, err := a.Postmortem(inc.ID, "en")
	if err != nil {
		t.Fatal(err)
	}
	cli, err := PostmortemFrom(a.store, inc.ID, "en", time.UTC, ConfigsIn(dir, a.ConfigPath())...)
	if err != nil {
		t.Fatal(err)
	}
	for where, c := range map[string]struct {
		known  bool
		target string
	}{"web": {web.Coverage.Known, web.Coverage.Target}, "command": {cli.Coverage.Known, cli.Coverage.Target}} {
		if !c.known || c.target != "192.0.2.7" {
			t.Errorf("%s: %+v", where, c)
		}
	}
}
