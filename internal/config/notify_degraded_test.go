package config

import "testing"

// notify-degraded= on a monitor is yes, no or left to its policy, and
// anything else is refused.
func TestNotifyDegraded(t *testing.T) {
	for v, want := range map[string]string{"": "", " notify-degraded=yes": "yes", " notify-degraded=no": "no", " notify-degraded=on": "yes"} {
		_, cfg, diags := load(t, "$FILE revision=1\nweb IN TCP 10.0.0.1:1"+v+"\n")
		if cfg == nil || len(cfg.Monitors) != 1 || cfg.Monitors[0].NotifyDegraded != want {
			t.Errorf("%q: %v", v, diags)
		}
	}
	_, _, diags := load(t, "$FILE revision=1\nweb IN TCP 10.0.0.1:1 notify-degraded=perhaps\n")
	if len(diags) != 1 || diags[0].Code != "invalid_value" {
		t.Errorf("perhaps: %v", diags)
	}
}
