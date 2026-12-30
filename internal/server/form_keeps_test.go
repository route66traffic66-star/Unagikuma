package server

import (
	"os"
	"strings"
	"testing"
)

// The forms of a channel and of a node send back what they were given:
// what the server leaves out of its answer is gone from the record with
// the next save. Channels lost retries=, rate= and report=yes, nodes
// node-timeout=.
func TestFormsAreGivenEveryOption(t *testing.T) {
	const channel = "ops IN CHANNEL log retries=3 rate=20/m report=yes period=work\n"
	e := newEnv(t, "$FILE revision=7 master=hq\nwork IN PERIOD \"mon-fri 09:00-18:00\"\n"+channel+
		"b IN NODE \"Old office\" node-timeout=5m\n", nil)
	e.setup()
	var chans struct {
		Items []struct {
			Name, Kind string
			Opts       map[string]string
		}
	}
	if code := e.do("GET", "/api/v1/channels", nil, &chans); code != 200 || len(chans.Items) != 1 {
		t.Fatalf("channels: %d %+v", code, chans)
	}
	c := chans.Items[0]
	if code := e.do("POST", "/api/v1/channels", map[string]any{"name": c.Name, "kind": c.Kind, "opts": c.Opts, "from": c.Name}, nil); code != 200 {
		t.Fatalf("save the channel: %d", code)
	}
	var nodes struct {
		Nodes []struct {
			Name    string
			Timeout string `json:"timeout_text"`
			Probe   bool
		}
	}
	if code := e.do("GET", "/api/v1/nodes", nil, &nodes); code != 200 {
		t.Fatalf("nodes: %d", code)
	}
	for _, n := range nodes.Nodes {
		if n.Name != "b" {
			continue
		}
		if code := e.do("PUT", "/api/v1/nodes/b", map[string]any{"title": "New office", "probe": n.Probe, "node_timeout": n.Timeout}, nil); code != 200 {
			t.Fatalf("save the node: %d", code)
		}
	}
	b, _ := os.ReadFile(e.app.ConfigPath())
	for _, want := range []string{"retries=3", "rate=20/m", "report=yes", "period=work", `"New office" node-timeout=5m`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("%s is gone:\n%s", want, b)
		}
	}
}
