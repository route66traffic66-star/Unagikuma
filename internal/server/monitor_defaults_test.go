package server

import (
	"fmt"
	"testing"
)

// The form of a monitor is told what the record says itself and what comes
// from the defaults: it used to write the interval of the day into every
// record it saved, and the monitor no longer followed the default.
func TestMonitorDetailTellsOwnFromDefaults(t *testing.T) {
	e := newEnv(t, `$FILE revision=7 interval=20s
$DEFAULT attempts=5 timeout=3s group=Shop
plain IN PING 192.0.2.1
own   45s IN PING 192.0.2.2 attempts=5 timeout=2s
`, nil)
	e.setup()
	for name, want := range map[string]string{
		"plain": `"" [attempts group timeout]`,
		"own":   `"45s" [group]`,
	} {
		var d struct {
			Interval  *string
			Inherited []string
			Opts      map[string]string
		}
		if code := e.do("GET", "/api/v1/monitors/"+name, nil, &d); code != 200 || d.Interval == nil {
			t.Fatalf("%s: %d %+v", name, code, d)
		}
		if got := fmt.Sprintf("%q %v", *d.Interval, d.Inherited); got != want {
			t.Errorf("%s: %s, want %s", name, got, want)
		}
		if d.Opts["group"] != "Shop" || d.Opts["attempts"] != "5" {
			t.Errorf("%s: the options in effect are missing: %v", name, d.Opts)
		}
	}
}
