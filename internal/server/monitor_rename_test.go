package server

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

const monitorRenameBind = testBind + `job     IN PUSH period=1h parent=web
night   IN MAINT "Work" select="name:web,db" every=day start=00:00 duration=1h
page    IN STATUSPAGE "Page" select="name:web,db"
`

func (e *env) saveMonitor(old string, rec map[string]any) {
	e.t.Helper()
	method, path := "POST", "/api/v1/monitors"
	if old != "" {
		method, path = "PUT", path+"/"+old
	}
	var out map[string]any
	if code := e.do(method, path, map[string]any{"record": rec}, &out); code != 200 {
		e.t.Fatalf("save %v (was %q): %d %v", rec["name"], old, code, out)
	}
}

func (e *env) pushPath(name string) string {
	e.t.Helper()
	var p struct{ Path string }
	if code := e.do("GET", "/api/v1/monitors/"+name+"/push", nil, &p); code != 200 || p.Path == "" {
		e.t.Fatalf("push address of %s: %d", name, code)
	}
	return p.Path
}

// A rename in the web console takes the monitor's windows, pages and
// dependants along: it used to drop out of the first two unseen, and to be
// refused for the last.
func TestMonitorRenameFollowsReferences(t *testing.T) {
	e := newEnv(t, monitorRenameBind, nil)
	e.setup()
	e.saveMonitor("web", map[string]any{"name": "shop", "type": "HTTP", "target": "https://example.com/"})
	cfg := e.app.EffectiveConfig()
	if got := fmt.Sprint(cfg.Maints[0].Monitors); got != "[db shop]" && got != "[shop db]" {
		t.Errorf("the window selects %s", got)
	}
	if got := fmt.Sprint(cfg.FindMonitor("job").Parents); got != "[shop]" {
		t.Errorf("job depends on %s", got)
	}
	b, _ := os.ReadFile(e.app.ConfigPath())
	if !strings.Contains(string(b), `IN STATUSPAGE "Page" select="name:shop,db"`) {
		t.Errorf("the status page does not follow:\n%s", b)
	}
}

// A renamed push monitor keeps its address, also once somebody has looked
// at it, and a push monitor made later under the old name has its own.
func TestMonitorRenameKeepsPushAddress(t *testing.T) {
	e := newEnv(t, monitorRenameBind, nil)
	e.setup()
	was := e.pushPath("backup")
	if code, r := e.push(was, v("status", "up", "seq", "7")); code != 200 || r.Ignored != "" {
		t.Fatalf("push: %d %+v", code, r)
	}
	e.saveMonitor("backup", map[string]any{"name": "nightly", "type": "PUSH", "opts": map[string]string{"period": "1h"}})
	if now := e.pushPath("nightly"); now != was {
		t.Errorf("the address changed with the name")
	}
	if code, r := e.push(was, v("status", "up", "seq", "7")); code != 200 || r.Ignored == "" {
		t.Errorf("what the address took is forgotten: %d %+v", code, r)
	}
	if code, r := e.push(was, v("status", "up", "seq", "8")); code != 200 || r.Ignored != "" {
		t.Errorf("push after the rename: %d %+v", code, r)
	}
	e.saveMonitor("", map[string]any{"name": "backup", "type": "PUSH", "opts": map[string]string{"period": "1h"}})
	second := e.pushPath("backup")
	if second == was {
		t.Fatal("two monitors share an address")
	}
	if code, r := e.push(second, v("status", "up", "seq", "1")); code != 200 || r.Ignored != "" {
		t.Errorf("push to the new monitor: %d %+v", code, r)
	}
	if code, r := e.push(was, v("status", "up", "seq", "9")); code != 200 || r.Ignored != "" {
		t.Errorf("push to the renamed monitor: %d %+v", code, r)
	}
}

// A push monitor deleted and made again counts seq= from the start.
func TestPushMonitorMadeAgainStartsOver(t *testing.T) {
	e := newEnv(t, monitorRenameBind, nil)
	e.setup()
	if code, r := e.push(e.pushPath("backup"), v("status", "up", "seq", "500", "id", "a")); code != 200 || r.Ignored != "" {
		t.Fatalf("push: %d %+v", code, r)
	}
	if code := e.do("DELETE", "/api/v1/monitors/backup", nil, nil); code != 204 {
		t.Fatalf("delete: %d", code)
	}
	e.saveMonitor("", map[string]any{"name": "backup", "type": "PUSH", "opts": map[string]string{"period": "1h"}})
	if code, r := e.push(e.pushPath("backup"), v("status", "up", "seq", "1", "id", "a")); code != 200 || r.Ignored != "" {
		t.Errorf("first push of the new monitor: %d %+v", code, r)
	}
}

// A monitor of this site's own configuration is renamed like any other:
// history id, push address, place in the file and dependants.
func TestSiteLocalMonitorRename(t *testing.T) {
	e := newEnv(t, testBind, nil)
	e.setup()
	if code := e.do("PUT", "/api/v1/cluster/site_local", map[string]any{"text": "own IN PUSH period=1h\nleaf IN PUSH period=1h parent=own\n"}, nil); code != 200 {
		t.Fatalf("own configuration: %d", code)
	}
	id, was := e.app.Store().MonitorID("own"), e.pushPath("own")
	e.saveMonitor("own", map[string]any{"name": "mine", "type": "PUSH", "opts": map[string]string{"period": "1h"}})
	if got := e.app.Store().MonitorID("mine"); got != id || id == 0 {
		t.Errorf("id %d, was %d", got, id)
	}
	if e.pushPath("mine") != was {
		t.Error("the address changed with the name")
	}
	text := e.app.SiteLocal()
	if !strings.Contains(text, "parent=mine") || strings.Index(text, "mine ") > strings.Index(text, "leaf ") {
		t.Errorf("own configuration after the rename:\n%s", text)
	}
}
