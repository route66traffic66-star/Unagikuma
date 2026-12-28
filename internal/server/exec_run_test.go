//go:build !windows

package server

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/githubflyideas/unagikuma/internal/config"
	"github.com/githubflyideas/unagikuma/internal/engine"
	"github.com/githubflyideas/unagikuma/internal/probe"
)

func TestExecCheckRuns(t *testing.T) {
	dir := t.TempDir()
	script := "#!/bin/sh\necho \"DISK CRITICAL - /data 3% free|/data=97%;80;90\"\nexit 2\n"
	if err := os.WriteFile(filepath.Join(dir, "check_disk"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	probe.SetPluginDirs([]string{dir})
	t.Cleanup(func() { probe.SetPluginDirs(nil) })
	e := newEnv(t, `@ IN SOA unagikuma. admin.localhost. ( 2026102801 1s 500ms 300ms 1 )
$SET engine.first-round-delay=0s
disk IN EXEC check_disk args="-p /data" device=db1
`, nil)
	e.setup()
	waitUntil(t, func() bool {
		r, _ := e.app.Engine().Row("disk")
		return r.Status == "critical"
	})
	r, _ := e.app.Engine().Row("disk")
	if r.Reason != probe.ReasonPluginCritical || r.Detail != "DISK CRITICAL - /data 3% free" || r.Metrics["perf./data"] != 97 {
		t.Fatalf("row: %+v", r)
	}
	if rep := e.app.Engine().DailyReport(); rep.OK {
		t.Fatalf("report: %+v", rep)
	}
}

func TestScriptInventoryAndEnable(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "check_ok"), []byte("#!/bin/sh\necho OK\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	probe.SetPluginDirs([]string{dir})
	t.Cleanup(func() { probe.SetPluginDirs(nil) })
	e := newEnv(t, `@ IN SOA unagikuma. admin.localhost. ( 2026102801 1m 15s 5s 2 )
running IN EXEC check_gone
`, nil)
	e.setup()
	var ov struct {
		Problems int `json:"script_problems"`
	}
	e.do("GET", "/api/v1/overview", nil, &ov)
	if ov.Problems != 1 {
		t.Fatalf("script problems: %d", ov.Problems)
	}
	// New script checks start paused.
	if c := e.do("POST", "/api/v1/monitors", map[string]any{"record": map[string]any{"name": "ok", "type": "EXEC", "target": "check_ok"}}, nil); c != 200 {
		t.Fatalf("create: %d", c)
	}
	if m := e.app.Config().Config.FindMonitor("ok"); m == nil || !m.Disabled {
		t.Fatalf("not paused: %+v", m)
	}
	if c := e.do("POST", "/api/v1/monitors/ok/pause", map[string]any{"paused": false}, nil); c != 200 {
		t.Fatalf("enable with the script in place: %d", c)
	}
	if m := e.app.Config().Config.FindMonitor("ok"); m == nil || m.Disabled {
		t.Fatalf("shared disabled was not cleared on enable: %+v", m)
	}
	if c := e.do("POST", "/api/v1/monitors", map[string]any{"record": map[string]any{"name": "gone", "type": "EXEC", "target": "check_missing"}}, nil); c != 200 {
		t.Fatalf("create: %d", c)
	}
	var refused struct {
		Code  string
		Nodes []scriptCell
	}
	if c := e.do("POST", "/api/v1/monitors/gone/pause", map[string]any{"paused": false}, &refused); c != 409 || refused.Code != CodeScriptsMissing || len(refused.Nodes) != 1 {
		t.Fatalf("enable without the script: %d %+v", c, refused)
	}
	if c := e.do("POST", "/api/v1/monitors/gone/pause", map[string]any{"paused": false, "force": true}, nil); c != 200 {
		t.Fatalf("forced: %d", c)
	}
	if m := e.app.Config().Config.FindMonitor("gone"); m == nil || !m.Disabled {
		t.Fatalf("forced enable should keep shared disabled=yes: %+v", m)
	}
	var rep struct {
		Checks   []scriptCheck
		Problems int
	}
	e.do("GET", "/api/v1/scripts", nil, &rep)
	if rep.Problems != 2 || len(rep.Checks) != 3 || !rep.Checks[0].Problem {
		t.Fatalf("report: %+v", rep)
	}
}

func TestScriptInventoryChecksClusterMembersWhenNodesEmpty(t *testing.T) {
	emptyDir := t.TempDir()
	probe.SetPluginDirs([]string{emptyDir})
	t.Cleanup(func() { probe.SetPluginDirs(nil) })

	master := tlsEnv(t, `@ IN SOA unagikuma. admin.localhost. ( 2026102801 1m 15s 5s 2 )
$SET engine.first-round-delay=0s
`+fastLogin)
	var jc struct {
		Code string `json:"code"`
	}
	if c := master.do("POST", "/api/v1/cluster/join_codes", map[string]any{}, &jc); c != 200 {
		t.Fatalf("join code: %d", c)
	}
	member := tlsEnv(t, `@ IN SOA box. admin.localhost. ( 2026102801 1m 15s 5s 2 )
$SET engine.first-round-delay=0s
`)
	if c := member.do("POST", "/api/v1/cluster/join", map[string]any{"code": jc.Code, "node": "osaka", "title": "Osaka"}, nil); c != 200 {
		t.Fatalf("join: %d", c)
	}
	waitUntil(t, func() bool {
		for _, n := range master.app.Engine().Nodes() {
			if n.Node == "osaka" && n.Online {
				return true
			}
		}
		return false
	})
	if c := master.do("POST", "/api/v1/monitors", map[string]any{"record": map[string]any{"name": "cluster-ok", "type": "EXEC", "target": "check_cluster"}}, nil); c != 200 {
		t.Fatalf("create: %d", c)
	}
	var refused struct {
		Code  string       `json:"code"`
		Nodes []scriptCell `json:"nodes"`
	}
	if c := master.do("POST", "/api/v1/monitors/cluster-ok/pause", map[string]any{"paused": false}, &refused); c != 409 || refused.Code != CodeScriptsMissing {
		t.Fatalf("expected 409 scripts_missing when member lacks script, got %d %+v", c, refused)
	}
	foundOsaka := false
	for _, n := range refused.Nodes {
		if n.Node == "osaka" && n.State == "missing" {
			foundOsaka = true
		}
	}
	if !foundOsaka || len(refused.Nodes) != 2 {
		t.Fatalf("expected both master and osaka missing in refused nodes: %+v", refused.Nodes)
	}
}

func TestBulkResumeClearsSharedDisabledAndOfflineRefuses(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "check_ok"), []byte("#!/bin/sh\necho OK\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	probe.SetPluginDirs([]string{dir})
	t.Cleanup(func() { probe.SetPluginDirs(nil) })
	e := newEnv(t, `@ IN SOA unagikuma. admin.localhost. ( 2026102801 1m 15s 5s 2 )
`, nil)
	e.setup()
	create := func(name string) {
		if c := e.do("POST", "/api/v1/monitors", map[string]any{"record": map[string]any{"name": name, "type": "EXEC", "target": "check_ok"}}, nil); c != 200 {
			t.Fatalf("create %s: %d", name, c)
		}
	}
	create("bulk-ok")
	var bulk struct {
		Changed   int
		Skipped   []string
		SiteLocal bool `json:"site_local"`
	}
	if c := e.do("POST", "/api/v1/monitors/bulk_pause", map[string]any{"names": []string{"bulk-ok"}, "paused": false}, &bulk); c != 200 || bulk.Changed != 1 || bulk.SiteLocal || len(bulk.Skipped) != 0 {
		t.Fatalf("bulk resume: %d %+v", c, bulk)
	}
	if m := e.app.Config().Config.FindMonitor("bulk-ok"); m == nil || m.Disabled {
		t.Fatalf("bulk resume did not clear shared disabled: %+v", m)
	}
	// A node that is offline may or may not have the script: enabling
	// refuses (single) or skips (bulk) unless forced, and force keeps
	// shared disabled=yes.
	e = newEnv(t, `@ IN SOA unagikuma. admin.localhost. ( 2026102801 1m 15s 5s 2 )
osaka IN NODE "Osaka"
`, nil)
	e.setup()
	create("offline-ok")
	var refused struct {
		Code  string
		Nodes []scriptCell
	}
	if c := e.do("POST", "/api/v1/monitors/offline-ok/pause", map[string]any{"paused": false}, &refused); c != 409 || refused.Code != CodeScriptsMissing {
		t.Fatalf("enable with offline node: %d %+v", c, refused)
	}
	foundOffline := false
	for _, n := range refused.Nodes {
		if n.Node == "osaka" && n.State == "offline" {
			foundOffline = true
		}
	}
	if !foundOffline {
		t.Fatalf("offline node not named: %+v", refused.Nodes)
	}
	if c := e.do("POST", "/api/v1/monitors/bulk_pause", map[string]any{"names": []string{"offline-ok"}, "paused": false}, &bulk); c != 200 || bulk.Changed != 0 || len(bulk.Skipped) != 1 {
		t.Fatalf("bulk resume with offline node: %d %+v", c, bulk)
	}
	if c := e.do("POST", "/api/v1/monitors/bulk_pause", map[string]any{"names": []string{"offline-ok"}, "paused": false, "force": true}, &bulk); c != 200 || bulk.Changed != 1 || !bulk.SiteLocal {
		t.Fatalf("forced bulk resume: %d %+v", c, bulk)
	}
	if m := e.app.Config().Config.FindMonitor("offline-ok"); m == nil || !m.Disabled {
		t.Fatalf("forced bulk resume should keep shared disabled=yes: %+v", m)
	}
}

// A forced enable runs the check here only and keeps shared disabled=yes.
// Once the other node is back with the script, a bulk resume clears the
// shared flag, as a single resume does — even though it already runs here.
func TestBulkResumeAfterForceClearsSharedDisabled(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "check_ok"), []byte("#!/bin/sh\necho OK\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	probe.SetPluginDirs([]string{dir})
	t.Cleanup(func() { probe.SetPluginDirs(nil) })
	e := newEnv(t, "@ IN SOA unagikuma. admin.localhost. ( 2026102801 1m 15s 5s 2 )\nosaka IN NODE \"Osaka\"\n", nil)
	e.setup()
	if c := e.do("POST", "/api/v1/monitors", map[string]any{"record": map[string]any{"name": "x", "type": "EXEC", "target": "check_ok"}}, nil); c != 200 {
		t.Fatalf("create: %d", c)
	}
	var bulk struct {
		Changed   int
		Skipped   []string
		SiteLocal bool `json:"site_local"`
	}
	if c := e.do("POST", "/api/v1/monitors/bulk_pause", map[string]any{"names": []string{"x"}, "paused": false, "force": true}, &bulk); c != 200 || !bulk.SiteLocal {
		t.Fatalf("forced bulk resume: %d %+v", c, bulk)
	}
	if !e.app.Config().Config.FindMonitor("x").Disabled || e.app.EffectivelyPaused("x") {
		t.Fatal("forced enable should run here and keep shared disabled=yes")
	}
	e.app.Engine().NodeState(engine.NodeStatus{Node: "osaka", Online: true, Scripts: []probe.Script{{Name: "check_ok", Exec: true, Hash: "h"}}})
	bulk = struct {
		Changed   int
		Skipped   []string
		SiteLocal bool `json:"site_local"`
	}{}
	if c := e.do("POST", "/api/v1/monitors/bulk_pause", map[string]any{"names": []string{"x"}, "paused": false}, &bulk); c != 200 {
		t.Fatalf("bulk resume: %d", c)
	}
	if bulk.Changed != 1 || bulk.SiteLocal || e.app.Config().Config.FindMonitor("x").Disabled {
		t.Fatalf("bulk resume after the node returned: %+v disabled=%v", bulk, e.app.Config().Config.FindMonitor("x").Disabled)
	}
}

// A node that reported the script and then went offline may not have it
// any more: its stale report does not enable the check.
func TestOfflineNodesStaleScriptDoesNotEnable(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "check_ok"), []byte("#!/bin/sh\necho OK\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	probe.SetPluginDirs([]string{dir})
	t.Cleanup(func() { probe.SetPluginDirs(nil) })
	e := newEnv(t, "@ IN SOA unagikuma. admin.localhost. ( 2026102801 1m 15s 5s 2 )\nosaka IN NODE \"Osaka\"\n", nil)
	e.setup()
	if c := e.do("POST", "/api/v1/monitors", map[string]any{"record": map[string]any{"name": "x", "type": "EXEC", "target": "check_ok"}}, nil); c != 200 {
		t.Fatalf("create: %d", c)
	}
	e.app.Engine().NodeState(engine.NodeStatus{Node: "osaka", Online: true, Scripts: []probe.Script{{Name: "check_ok", Exec: true, Hash: "h"}}})
	e.app.Engine().NodeState(engine.NodeStatus{Node: "osaka", Online: false, Scripts: []probe.Script{{Name: "check_ok", Exec: true, Hash: "h"}}})
	var rep struct {
		Checks []scriptCheck
	}
	e.do("GET", "/api/v1/scripts", nil, &rep)
	if len(rep.Checks) != 1 || len(rep.Checks[0].Nodes) != 2 || rep.Checks[0].Nodes[1].State != "offline" {
		t.Fatalf("scripts report: %+v", rep.Checks)
	}
	var refused struct {
		Code  string
		Nodes []scriptCell
	}
	if c := e.do("POST", "/api/v1/monitors/x/pause", map[string]any{"paused": false}, &refused); c != 409 || refused.Code != CodeScriptsMissing {
		t.Fatalf("enable with an offline node that once had the script: %d %+v", c, refused)
	}
	if !e.app.Config().Config.FindMonitor("x").Disabled {
		t.Fatal("shared disabled was cleared for an offline node")
	}
}

// The seeded gateway monitors live in this site's own zone: pausing one,
// alone or in a bulk pause with shared monitors, works like any pause.
func TestSiteLocalGatewayPause(t *testing.T) {
	e := newEnv(t, "@ IN SOA unagikuma. admin.localhost. ( 2026102801 1m 15s 5s 2 )\nweb IN HTTP http://127.0.0.1:9/\n", nil)
	e.setup()
	if err := e.app.EditSiteLocalRecord("admin", &config.RecordSpec{Name: "lan-gateway", Type: "PING", Target: "192.168.1.1", Opts: []config.Opt{{Key: "attempts", Value: "1"}}}, ""); err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if c := e.do("POST", "/api/v1/monitors/lan-gateway/pause", map[string]any{"paused": true}, &out); c != 200 || !e.app.EffectivelyPaused("lan-gateway") {
		t.Fatalf("single pause of the gateway monitor: %d %v", c, out)
	}
	if c := e.do("POST", "/api/v1/monitors/bulk_pause", map[string]any{"names": []string{"web", "lan-gateway"}, "paused": true}, &out); c != 200 || !e.app.LocalPaused("web") {
		t.Fatalf("bulk pause with the gateway monitor: %d %v web paused=%v", c, out, e.app.LocalPaused("web"))
	}
	if c := e.do("POST", "/api/v1/monitors/lan-gateway/pause", map[string]any{"paused": false}, &out); c != 200 || e.app.EffectivelyPaused("lan-gateway") {
		t.Fatalf("resume of the gateway monitor: %d %v", c, out)
	}
}

// Editing a running check onto a script that is not deployed, or turning
// another check into one, is refused like enabling it would be.
func TestExecEditToMissingScriptRefused(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "check_ok"), []byte("#!/bin/sh\necho OK\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	probe.SetPluginDirs([]string{dir})
	t.Cleanup(func() { probe.SetPluginDirs(nil) })
	e := newEnv(t, "@ IN SOA unagikuma. admin.localhost. ( 2026102801 1m 15s 5s 2 )\nosaka IN NODE \"Osaka\"\nweb IN HTTP http://127.0.0.1:9/\n", nil)
	e.setup()
	if c := e.do("POST", "/api/v1/monitors", map[string]any{"record": map[string]any{"name": "x", "type": "EXEC", "target": "check_ok"}}, nil); c != 200 {
		t.Fatalf("create: %d", c)
	}
	if c := e.do("POST", "/api/v1/monitors/x/pause", map[string]any{"paused": false, "force": true}, nil); c != 200 {
		t.Fatalf("forced enable: %d", c)
	}
	var out struct {
		Code string
	}
	if c := e.do("PUT", "/api/v1/monitors/x", map[string]any{"record": map[string]any{"name": "x", "type": "EXEC", "target": "check_missing"}}, &out); c != 409 || out.Code != CodeScriptsMissing {
		t.Fatalf("retarget a running EXEC check to a missing script: %d %+v", c, out)
	}
	if m := e.app.Config().Config.FindMonitor("x"); m.Target != "check_ok" {
		t.Fatalf("refused edit was saved: %+v", m)
	}
	if c := e.do("PUT", "/api/v1/monitors/web", map[string]any{"record": map[string]any{"name": "web", "type": "EXEC", "target": "check_missing"}}, &out); c != 409 || out.Code != CodeScriptsMissing {
		t.Fatalf("convert HTTP to EXEC with a missing script: %d %+v", c, out)
	}
	if m := e.app.Config().Config.FindMonitor("web"); m.Type != "HTTP" || m.Disabled {
		t.Fatalf("refused conversion was saved: %+v", m)
	}
	// An edit that keeps the script is not refused for the offline node.
	if c := e.do("PUT", "/api/v1/monitors/x", map[string]any{"record": map[string]any{"name": "x", "type": "EXEC", "target": "check_ok", "opts": map[string]string{"disabled": "yes", "title": "X"}}}, nil); c != 200 {
		t.Fatalf("title edit of a running EXEC check: %d", c)
	}
}

// A superseded master cannot write the shared configuration, but pausing
// and resuming on its own site still works, EXEC checks included.
func TestSupersededMasterExecEnableIsLocal(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "check_ok"), []byte("#!/bin/sh\necho OK\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	probe.SetPluginDirs([]string{dir})
	t.Cleanup(func() { probe.SetPluginDirs(nil) })
	e := newEnv(t, "@ IN SOA unagikuma. admin.localhost. ( 2026102801 1m 15s 5s 2 )\nweb IN HTTP http://127.0.0.1:9/\n", nil)
	e.setup()
	if c := e.do("POST", "/api/v1/monitors", map[string]any{"record": map[string]any{"name": "x", "type": "EXEC", "target": "check_ok"}}, nil); c != 200 {
		t.Fatalf("create: %d", c)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(e.app.ConfigPath()), "cluster-superseded.json"), []byte(`{"term":2,"by":"newmaster"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if c := e.do("POST", "/api/v1/monitors/x/pause", map[string]any{"paused": false, "force": true}, &out); c != 200 || e.app.EffectivelyPaused("x") {
		t.Fatalf("local enable on a superseded master: %d %v", c, out)
	}
	e.do("POST", "/api/v1/monitors/web/pause", map[string]any{"paused": true}, nil)
	if c := e.do("POST", "/api/v1/monitors/bulk_pause", map[string]any{"names": []string{"web", "x"}, "paused": false}, &out); c != 200 || e.app.EffectivelyPaused("web") || e.app.EffectivelyPaused("x") {
		t.Fatalf("bulk resume on a superseded master: %d %v", c, out)
	}
	if !e.app.Config().Config.FindMonitor("x").Disabled {
		t.Fatal("a superseded master cleared shared disabled=yes")
	}
}

// On a member, enabling an EXEC check runs it on that member only: the
// member's own script is what counts, not a peer it cannot see. Its
// scripts report names the member itself as the local node.
func TestMemberEnablesExecWithItsOwnScript(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "check_ok"), []byte("#!/bin/sh\necho OK\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	probe.SetPluginDirs([]string{dir})
	t.Cleanup(func() { probe.SetPluginDirs(nil) })
	master := tlsEnv(t, "@ IN SOA unagikuma. admin.localhost. ( 2026102801 1m 15s 5s 2 )\n$SET engine.first-round-delay=0s\n"+fastLogin)
	join := func(node string) *env {
		var jc struct {
			Code string `json:"code"`
		}
		if c := master.do("POST", "/api/v1/cluster/join_codes", map[string]any{}, &jc); c != 200 {
			t.Fatalf("join code: %d", c)
		}
		m := tlsEnv(t, "@ IN SOA box. admin.localhost. ( 2026102801 1m 15s 5s 2 )\n$SET engine.first-round-delay=0s\n")
		if c := m.do("POST", "/api/v1/cluster/join", map[string]any{"code": jc.Code, "node": node, "title": node}, nil); c != 200 {
			t.Fatalf("join %s: %d", node, c)
		}
		return m
	}
	osaka := join("osaka")
	join("kyoto")
	waitUntil(t, func() bool {
		n := 0
		for _, nd := range master.app.Engine().Nodes() {
			if nd.Online {
				n++
			}
		}
		return n >= 2
	})
	if c := master.do("POST", "/api/v1/monitors", map[string]any{"record": map[string]any{"name": "x", "type": "EXEC", "target": "check_ok"}}, nil); c != 200 {
		t.Fatalf("create: %d", c)
	}
	waitUntil(t, func() bool {
		cfg := osaka.app.EffectiveConfig()
		return cfg != nil && cfg.FindMonitor("x") != nil && len(osaka.app.Engine().Nodes()) >= 2
	})
	var rep struct {
		Checks   []scriptCheck
		Problems int
		Nodes    []nodeScripts
	}
	osaka.do("GET", "/api/v1/scripts", nil, &rep)
	if rep.Problems != 0 || len(rep.Nodes) != 1 || rep.Nodes[0].Node != "osaka" || !rep.Nodes[0].Local {
		t.Fatalf("member scripts report: problems=%d nodes=%+v checks=%+v", rep.Problems, rep.Nodes, rep.Checks)
	}
	var out struct {
		Changed   int
		SiteLocal bool `json:"site_local"`
		Code      string
		Skipped   []string
	}
	if c := osaka.do("POST", "/api/v1/monitors/x/pause", map[string]any{"paused": false}, &out); c != 200 || !out.SiteLocal || osaka.app.EffectivelyPaused("x") {
		t.Fatalf("member enable: %d %+v", c, out)
	}
	if c := osaka.do("POST", "/api/v1/monitors/bulk_pause", map[string]any{"names": []string{"x"}, "paused": false}, &out); c != 200 || len(out.Skipped) != 0 {
		t.Fatalf("member bulk enable: %d %+v", c, out)
	}
}

// A rename carries this site's pause overlay with it, as it carries the
// history: a paused site-local check retargeted at a missing script
// under a new name stays paused (and resuming it then refuses), and a
// forced-run shared check renamed onto a missing script is refused,
// because the forced run follows the name too.
func TestExecRenameKeepsLocalPause(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "check_ok"), []byte("#!/bin/sh\necho OK\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	probe.SetPluginDirs([]string{dir})
	t.Cleanup(func() { probe.SetPluginDirs(nil) })
	e := newEnv(t, "@ IN SOA unagikuma. admin.localhost. ( 2026102801 1m 15s 5s 2 )\nweb IN HTTP http://127.0.0.1:9/\n", nil)
	e.setup()
	if err := e.app.EditSiteLocalRecord("admin", &config.RecordSpec{Name: "x", Type: "EXEC", Target: "check_ok"}, ""); err != nil {
		t.Fatal(err)
	}
	if c := e.do("POST", "/api/v1/monitors/x/pause", map[string]any{"paused": true}, nil); c != 200 {
		t.Fatalf("pause site-local EXEC: %d", c)
	}
	if c := e.do("PUT", "/api/v1/monitors/x", map[string]any{"record": map[string]any{"name": "y", "type": "EXEC", "target": "check_missing"}}, nil); c != 200 {
		t.Fatalf("rename paused site-local EXEC onto a missing script: %d", c)
	}
	if !e.app.EffectivelyPaused("y") || !e.app.LocalPaused("y") {
		t.Fatal("renamed check lost this site's pause and runs a missing script")
	}
	if row, ok := e.app.Engine().Row("y"); !ok || !row.Paused {
		t.Fatalf("engine row for renamed check: %+v ok=%v, want paused", row, ok)
	}
	var out struct{ Code string }
	if c := e.do("POST", "/api/v1/monitors/y/pause", map[string]any{"paused": false}, &out); c != 409 || out.Code != CodeScriptsMissing {
		t.Fatalf("resume renamed check with a missing script: %d %+v", c, out)
	}

	e2 := newEnv(t, "@ IN SOA unagikuma. admin.localhost. ( 2026102801 1m 15s 5s 2 )\nosaka IN NODE \"Osaka\"\n", nil)
	e2.setup()
	if c := e2.do("POST", "/api/v1/monitors", map[string]any{"record": map[string]any{"name": "x", "type": "EXEC", "target": "check_ok"}}, nil); c != 200 {
		t.Fatalf("create: %d", c)
	}
	if c := e2.do("POST", "/api/v1/monitors/x/pause", map[string]any{"paused": false, "force": true}, nil); c != 200 {
		t.Fatalf("forced enable: %d", c)
	}
	if c := e2.do("PUT", "/api/v1/monitors/x", map[string]any{"record": map[string]any{"name": "y", "type": "EXEC", "target": "check_missing", "opts": map[string]string{"disabled": "yes"}}}, &out); c != 409 || out.Code != CodeScriptsMissing {
		t.Fatalf("rename forced-run EXEC onto a missing script: %d %+v", c, out)
	}
	if m := e2.app.Config().Config.FindMonitor("x"); m == nil || m.Target != "check_ok" {
		t.Fatalf("refused rename was saved: %+v", m)
	}
	if c := e2.do("PUT", "/api/v1/monitors/x", map[string]any{"record": map[string]any{"name": "y", "type": "EXEC", "target": "check_ok", "opts": map[string]string{"disabled": "yes"}}}, nil); c != 200 {
		t.Fatalf("rename forced-run EXEC keeping its script: %d", c)
	}
	if v, ok := e2.app.LocalPause("y"); !ok || v || e2.app.EffectivelyPaused("y") {
		t.Fatalf("forced run did not follow the rename: overlay=%v ok=%v", v, ok)
	}
}

// A bulk resume that cannot clear shared disabled=yes because a node
// still lacks the script (or is offline) reports the check as skipped,
// even when a forced enable already runs it on this site.
func TestBulkResumeAfterForceReportsSkippedWhileNodeMissing(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "check_ok"), []byte("#!/bin/sh\necho OK\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	probe.SetPluginDirs([]string{dir})
	t.Cleanup(func() { probe.SetPluginDirs(nil) })
	e := newEnv(t, "@ IN SOA unagikuma. admin.localhost. ( 2026102801 1m 15s 5s 2 )\nosaka IN NODE \"Osaka\"\n", nil)
	e.setup()
	if c := e.do("POST", "/api/v1/monitors", map[string]any{"record": map[string]any{"name": "x", "type": "EXEC", "target": "check_ok"}}, nil); c != 200 {
		t.Fatalf("create: %d", c)
	}
	if c := e.do("POST", "/api/v1/monitors/bulk_pause", map[string]any{"names": []string{"x"}, "paused": false, "force": true}, nil); c != 200 {
		t.Fatalf("forced bulk resume: %d", c)
	}
	var bulk struct {
		Changed int
		Skipped []string
	}
	if c := e.do("POST", "/api/v1/monitors/bulk_pause", map[string]any{"names": []string{"x"}, "paused": false}, &bulk); c != 200 {
		t.Fatalf("bulk resume: %d", c)
	}
	if bulk.Changed != 0 || len(bulk.Skipped) != 1 || bulk.Skipped[0] != "x" {
		t.Fatalf("bulk resume while the node is still offline: %+v, want x skipped", bulk)
	}
	if !e.app.Config().Config.FindMonitor("x").Disabled {
		t.Fatal("shared disabled was cleared while a node is offline")
	}
}
