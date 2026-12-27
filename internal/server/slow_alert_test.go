package server

import (
	"testing"
	"time"
)

// The console's switch for slow services: off for an installation that
// never touched it, on for every monitor that does not say otherwise, and
// left as it is by a client that does not know it.
func TestSlowServicesAreToldWhenSwitchedOn(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "$FILE revision=2026110901 interval=1s retry=1s timeout=5s attempts=2\n$SET engine.first-round-delay=0s suspend.recheck-spread=0s localnet.gateway-monitors=off\n"+
		"hook IN CHANNEL log\ndefault IN POLICY chain=hook\n"+
		"web IN HTTP http://10.0.0.1/ degraded=1ms\nquiet IN HTTP http://10.0.0.2/ degraded=1ms notify-degraded=no\n", nil) // every check takes longer here
	e.setup()
	type channels struct {
		Channels []string `json:"channels"`
		Mode     string   `json:"mode"`
		Slow     bool     `json:"notify_degraded"`
	}
	read := func() (c channels) {
		t.Helper()
		if code := e.do("GET", "/api/v1/alert_channels", nil, &c); code != 200 {
			t.Fatalf("alert channels: %d", code)
		}
		return c
	}
	type row struct {
		Status   string `json:"status"`
		Tells    bool   `json:"notify_degraded"`
		Incident *struct {
			Max int `json:"notify_max"`
		} `json:"incident"`
	}
	monitor := func(name string) (r row) {
		t.Helper()
		d := struct {
			Row *row `json:"row"`
		}{&r}
		if code := e.do("GET", "/api/v1/monitors/"+name, nil, &d); code != 200 {
			t.Fatalf("%s: %d", name, code)
		}
		return r
	}
	wait := func(what string, f func() bool) {
		t.Helper()
		for end := time.Now().Add(20 * time.Second); !f(); time.Sleep(100 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("%s: web %+v, quiet %+v", what, monitor("web"), monitor("quiet"))
			}
		}
	}
	if read().Slow {
		t.Fatal("on without anybody asking")
	}
	wait("slow", func() bool { return monitor("web").Status == "degraded" && monitor("quiet").Status == "degraded" })
	if r := monitor("web"); r.Tells || r.Incident != nil {
		t.Fatalf("told although it is off: %+v", r)
	}
	if code := e.do("PUT", "/api/v1/alert_channels", map[string]any{"channels": []string{"hook"}, "mode": "fallback", "notify_degraded": true}, nil); code != 200 {
		t.Fatalf("switch on: %d", code)
	}
	wait("told", func() bool { r := monitor("web"); return r.Tells && r.Incident != nil && r.Incident.Max == 1 })
	if r := monitor("quiet"); r.Tells || r.Incident != nil {
		t.Fatalf("a monitor that opted out: %+v", r)
	}
	if code := e.do("PUT", "/api/v1/alert_channels", map[string]any{"channels": []string{"hook"}, "mode": "all"}, nil); code != 200 {
		t.Fatalf("an older client: %d", code)
	}
	if c := read(); !c.Slow || c.Mode != "all" {
		t.Fatalf("after an older client: %+v", c)
	}
	if code := e.do("PUT", "/api/v1/alert_channels", map[string]any{"channels": []string{"hook"}, "mode": "", "notify_degraded": false}, nil); code != 200 || read().Slow {
		t.Fatalf("switch off: %d, %+v", code, read())
	}
}
