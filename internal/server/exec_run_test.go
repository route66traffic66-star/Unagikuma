//go:build !windows

package server

import (
	"os"
	"path/filepath"
	"testing"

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
