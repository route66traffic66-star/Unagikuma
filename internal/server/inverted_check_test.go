package server

import "testing"

// Checks that an old importer turned around are counted for the console,
// which is where somebody who never opens the configuration sees them.
func TestTheConsoleCountsInvertedChecks(t *testing.T) {
	for opts, want := range map[string]int{"keyword=fatal absent=yes": 1, "absent=fatal": 0} {
		e := newEnv(t, "$FILE revision=2026110901 interval=1h\n$SET engine.first-round-delay=0s suspend.recheck-spread=0s\na IN HTTP http://127.0.0.1:1/ "+opts+"\n", nil)
		e.setup()
		var ov struct {
			Inverted int `json:"inverted_checks"`
		}
		if c := e.do("GET", "/api/v1/overview", nil, &ov); c != 200 || ov.Inverted != want {
			t.Errorf("%s: %d, inverted_checks %d, want %d", opts, c, ov.Inverted, want)
		}
	}
}
