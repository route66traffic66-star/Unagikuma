package server

import (
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/githubflyideas/unagikuma/internal/app"
)

// Member nodes must read the replicated effective configuration for secret
// occupancy, maintenance schedules, weekly report settings, config export,
// and group-scoped machine naming in incidents.
func TestMemberReadsEffectiveConfig(t *testing.T) {
	master := tlsEnv(t, `$FILE revision=2026102801 interval=1s retry=500ms timeout=300ms attempts=1
$SET engine.first-round-delay=0s suspend.recheck-spread=0s api.login-rate=100/s notify.group-wait=1s
`)
	var jc struct {
		Code string `json:"code"`
	}
	if c := master.do("POST", "/api/v1/cluster/join_codes", map[string]any{}, &jc); c != 200 {
		t.Fatalf("join_codes: %d", c)
	}
	member := tlsEnv(t, `$FILE revision=2026102801 interval=1s retry=500ms timeout=300ms attempts=1
$SET engine.first-round-delay=0s api.login-rate=100/s
`)
	var jerr any
	if c := member.do("POST", "/api/v1/cluster/join", map[string]any{"code": jc.Code, "node": "site2", "title": "Site 2"}, &jerr); c != 200 {
		t.Fatalf("join: %d %+v", c, jerr)
	}
	waitUntil(t, func() bool {
		var st app.AgentState
		member.do("GET", "/api/v1/cluster/agent", nil, &st)
		return st.Member != nil && st.Status != nil && st.Status.Connected
	})

	if err := master.app.SecretStore().Put("demo_sec", "top-secret", nil); err != nil {
		t.Fatalf("master put demo_sec: %v", err)
	}
	var cur struct {
		Text string `json:"text"`
	}
	if c := master.do("GET", "/api/v1/config", nil, &cur); c != 200 {
		t.Fatalf("GET config: %d", c)
	}
	var nodeLines []string
	for _, line := range strings.Split(cur.Text, "\n") {
		if strings.Contains(line, " IN NODE ") {
			nodeLines = append(nodeLines, line)
		}
	}
	shared := `$FILE revision=2026122901 interval=1s retry=500ms timeout=300ms attempts=1
$SET engine.first-round-delay=0s suspend.recheck-spread=0s api.login-rate=100/s notify.group-wait=1s
$SET notify.weekly-report=true notify.weekly-report-at="fri 18:00"
` + strings.Join(nodeLines, "\n") + `
log     IN CHANNEL log
default IN POLICY chain=log
web1    IN HTTP http://127.0.0.8:1/health group=web header="Authorization: Bearer ${secret:demo_sec}" disabled=yes
mweb1   IN TCP 127.0.0.8:1 group=web
mweb2   IN TCP 127.0.0.8:1 group=web
mdb1    IN TCP 127.0.0.8:1 group=db device=payroll-db
win1    IN MAINT - select=* at="2026-12-29 02:00" duration=2h
`
	var putResp any
	if c := master.do("PUT", "/api/v1/config", map[string]any{"text": shared}, &putResp); c != 200 {
		t.Fatalf("PUT config on master: %d %+v", c, putResp)
	}

	waitUntil(t, func() bool {
		cfg := member.app.EffectiveConfig()
		// The engine takes the configuration a moment after the app has it.
		return cfg != nil && cfg.FindMonitor("web1") != nil && cfg.FindMonitor("mdb1") != nil && len(member.app.Engine().Maintenance()) == 1
	})

	// 1. Secret referenced by a replicated shared monitor cannot be deleted on a member.
	if err := member.app.SecretStore().Put("demo_sec", "top-secret", nil); err != nil {
		t.Fatalf("member put demo_sec: %v", err)
	}
	if err := member.app.SecretStore().Put("unused_sec", "other", nil); err != nil {
		t.Fatalf("member put unused_sec: %v", err)
	}
	if c := member.do("DELETE", "/api/v1/secrets/demo_sec", nil, nil); c != http.StatusConflict {
		t.Fatalf("DELETE used secret on member: got %d, want 409", c)
	}
	if c := member.do("DELETE", "/api/v1/secrets/unused_sec", nil, nil); c != http.StatusNoContent {
		t.Fatalf("DELETE unused secret on member: got %d, want 204", c)
	}

	// 2. Maintenance list returns the replicated schedule text on a member.
	var maint struct {
		Items []struct {
			Name     string `json:"name"`
			Schedule string `json:"schedule"`
		} `json:"items"`
	}
	if c := member.do("GET", "/api/v1/maintenance", nil, &maint); c != 200 {
		t.Fatalf("GET maintenance on member: %d", c)
	}
	if len(maint.Items) != 1 || maint.Items[0].Name != "win1" || !strings.Contains(maint.Items[0].Schedule, "2026-12-29 02:00") {
		t.Fatalf("member maintenance schedule = %+v, want win1 with at=2026-12-29 02:00", maint.Items)
	}

	// 3. Weekly report preview reads effective tunables on a member.
	var weekly struct {
		Enabled bool   `json:"enabled"`
		At      string `json:"at"`
	}
	if c := member.do("GET", "/api/v1/reports/weekly", nil, &weekly); c != 200 {
		t.Fatalf("GET weekly report on member: %d", c)
	}
	if !weekly.Enabled || weekly.At != "fri 18:00" {
		t.Fatalf("member weekly report = %+v, want enabled=true at='fri 18:00'", weekly)
	}

	// 4. Config export returns the replicated shared monitors.conf on a member.
	req, err := http.NewRequest("GET", member.ts.URL+"/api/v1/backup?kind=config", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	resp, err := member.c.Do(req)
	if err != nil {
		t.Fatalf("GET backup config on member: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("GET backup config on member: status %d", resp.StatusCode)
	}
	if !strings.Contains(string(body), "web1") || !strings.Contains(string(body), "win1") {
		t.Fatalf("member config export missing replicated records: %q", string(body))
	}

	// 5. Group-restricted user on a member sees their own host key (not empty) for multi-group host incidents.
	member.register()
	if c := member.do("POST", "/api/v1/users", map[string]any{"username": "alice", "password": "secret123", "role": "operator", "groups": []string{"web"}}, nil); c != 200 {
		t.Fatalf("create alice on member: %d", c)
	}
	alice := member.loginAs("alice", "secret123")
	list := func(e *env) (l machineList) {
		t.Helper()
		if c := e.do("GET", "/api/v1/incidents?state=unhandled", nil, &l); c != 200 {
			t.Fatalf("incidents: %d", c)
		}
		return l
	}
	for end := time.Now().Add(15 * time.Second); len(list(member).Items) < 3; time.Sleep(100 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("timed out waiting for member incidents: %+v", list(member))
		}
	}
	a := list(alice)
	if len(a.Machines) != 1 || a.Machines[0].Name != "127.0.0.8" || a.Machines[0].Total != 2 || !slices.Equal(a.Machines[0].Monitors, []string{"mweb1", "mweb2"}) {
		t.Fatalf("member group-scoped machines = %+v, want Name=127.0.0.8 Total=2 Monitors=[mweb1 mweb2]", a.Machines)
	}
}

// A member answers "test now", the duplicate check, quick add, the
// configuration check and the history comparison from the configuration it
// runs, and a group's account cannot test a shared monitor outside its
// groups there either.
func TestMemberChecksUseEffectiveConfig(t *testing.T) {
	const targetURL = "http://192.0.2.10"

	master := tlsEnv(t, `$FILE revision=2026102801 interval=1s retry=500ms timeout=300ms attempts=1
$SET engine.first-round-delay=0s suspend.recheck-spread=0s api.login-rate=100/s notify.group-wait=1s
`)
	var jc struct {
		Code string `json:"code"`
	}
	if c := master.do("POST", "/api/v1/cluster/join_codes", map[string]any{}, &jc); c != 200 {
		t.Fatalf("join_codes: %d", c)
	}
	member := tlsEnv(t, `$FILE revision=2026102801 interval=1s retry=500ms timeout=300ms attempts=1
$SET engine.first-round-delay=0s api.login-rate=100/s
prejoin-stale IN HTTP http://127.0.0.8:1/stale
`)
	if c := member.do("POST", "/api/v1/cluster/join", map[string]any{"code": jc.Code, "node": "site2", "title": "Site 2"}, nil); c != 200 {
		t.Fatalf("join: %d", c)
	}
	waitUntil(t, func() bool {
		var st app.AgentState
		member.do("GET", "/api/v1/cluster/agent", nil, &st)
		return st.Member != nil && st.Status != nil && st.Status.Connected
	})

	var cur struct {
		Text string `json:"text"`
	}
	if c := master.do("GET", "/api/v1/config", nil, &cur); c != 200 {
		t.Fatalf("GET config: %d", c)
	}
	var nodeLines []string
	for _, line := range strings.Split(cur.Text, "\n") {
		if strings.Contains(line, " IN NODE ") {
			nodeLines = append(nodeLines, line)
		}
	}
	shared := `$FILE revision=2026123001 interval=1s retry=500ms timeout=300ms attempts=1
$SET engine.first-round-delay=0s suspend.recheck-spread=0s api.login-rate=100/s notify.group-wait=1s
` + strings.Join(nodeLines, "\n") + `
log     IN CHANNEL log
default IN POLICY chain=log
$DEFAULT method=HEAD
web1    IN HTTP ` + targetURL + `/web1 group=web
web2    IN HTTP ` + targetURL + `/web2 group=web
db1     IN HTTP ` + targetURL + `/web1 group=db
`
	if c := master.do("PUT", "/api/v1/config", map[string]any{"text": shared}, nil); c != 200 {
		t.Fatalf("PUT config on master: %d", c)
	}
	waitUntil(t, func() bool {
		cfg := member.app.EffectiveConfig()
		return cfg != nil && cfg.FindMonitor("db1") != nil
	})
	if c := member.do("PUT", "/api/v1/cluster/site_local", map[string]any{"text": "loc1 IN HTTP " + targetURL + "/loc1 group=web\n"}, nil); c != 200 {
		t.Fatalf("site-local configuration: %d", c)
	}
	waitUntil(t, func() bool { return member.app.SiteLocalMonitor("loc1") != nil })

	// 1. "Test now" takes the cluster's $DEFAULT method=HEAD on a member.
	probe := func(e *env, path string) string {
		var res struct {
			Evidence *struct {
				RequestHex string `json:"request_hex"`
			} `json:"evidence"`
		}
		if c := e.do("POST", "/api/v1/probe", map[string]any{"record": map[string]any{
			"name": "draft-" + strings.TrimPrefix(path, "/"), "type": "HTTP", "target": targetURL + path}}, &res); c != 200 {
			t.Fatalf("probe %s: %d", path, c)
		}
		probeMethodsMu.Lock()
		defer probeMethodsMu.Unlock()
		return probeMethods[targetURL+path]
	}
	if m, s := probe(master, "/m"), probe(member, "/s"); m != "HEAD" || s != "HEAD" {
		t.Fatalf("probe method: master %q, member %q, want HEAD on both", m, s)
	}

	// 2. A group's account cannot test a shared or site-local monitor outside its groups on a member.
	member.register()
	if c := member.do("POST", "/api/v1/users", map[string]any{"username": "bob", "password": "secret123", "role": "operator", "groups": []string{"db"}}, nil); c != 200 {
		t.Fatalf("create bob on member: %d", c)
	}
	bob := member.loginAs("bob", "secret123")
	for _, name := range []string{"web1", "loc1"} {
		if c := bob.do("POST", "/api/v1/probe", map[string]any{"record": map[string]any{
			"name": name, "type": "HTTP", "target": targetURL + "/x", "opts": map[string]string{"group": "db"}}}, nil); c != http.StatusForbidden {
			t.Errorf("bob testing %s on member: got %d, want 403", name, c)
		}
	}
	if c := bob.do("POST", "/api/v1/probe", map[string]any{"record": map[string]any{
		"name": "db1", "type": "HTTP", "target": targetURL + "/web1"}}, nil); c != 200 {
		t.Errorf("bob testing db1 on member: got %d, want 200", c)
	}

	// 3. The duplicate check sees the shared monitors on a member.
	type same struct {
		Same []struct {
			Name string `json:"name"`
		} `json:"same"`
		Host int `json:"host"`
	}
	var sm, ss same
	body := map[string]any{"record": map[string]any{"type": "HTTP", "target": targetURL + "/web1"}}
	master.do("POST", "/api/v1/monitors/same_check", body, &sm)
	member.do("POST", "/api/v1/monitors/same_check", body, &ss)
	names := func(x same) []string {
		var out []string
		for _, m := range x.Same {
			out = append(out, m.Name)
		}
		return out
	}
	// loc1 is the member's own monitor on the same host.
	if len(sm.Same) == 0 || !slices.Equal(names(sm), names(ss)) || ss.Host != sm.Host+1 {
		t.Errorf("same_check: master %+v, member %+v", sm, ss)
	}

	// 4. Quick add on a member avoids the names of shared monitors.
	type qa struct {
		Records []struct {
			Name string `json:"name"`
		} `json:"records"`
	}
	var qm, qs qa
	master.do("POST", "/api/v1/quickadd/parse", map[string]string{"text": targetURL + "/web1"}, &qm)
	member.do("POST", "/api/v1/quickadd/parse", map[string]string{"text": targetURL + "/web1"}, &qs)
	if len(qm.Records) != 1 || len(qs.Records) != 1 || qs.Records[0].Name != qm.Records[0].Name || member.app.EffectiveConfig().FindMonitor(qs.Records[0].Name) != nil {
		t.Errorf("quickadd: master %+v, member %+v", qm.Records, qs.Records)
	}

	// 5. Checking the running configuration on a member shows no difference.
	var eff struct {
		Text string `json:"text"`
	}
	member.do("GET", "/api/v1/config", nil, &eff)
	if !strings.Contains(eff.Text, "web1") {
		t.Fatalf("member effective config: %q", eff.Text)
	}
	var val struct {
		Diff    string `json:"diff"`
		Changes []any  `json:"changes"`
	}
	if c := member.do("POST", "/api/v1/config/validate", map[string]string{"text": eff.Text}, &val); c != 200 {
		t.Fatalf("validate on member: %d", c)
	}
	if strings.Contains(val.Diff, "\n+ ") || strings.Contains(val.Diff, "\n- ") || strings.HasPrefix(val.Diff, "+ ") || strings.HasPrefix(val.Diff, "- ") || len(val.Changes) != 0 {
		t.Errorf("validate of the running configuration on member: diff %q, changes %d", val.Diff, len(val.Changes))
	}

	// 6. The history comparison's "current" is the running configuration on a member.
	var hist struct {
		Items []struct {
			Serial uint32 `json:"serial"`
		} `json:"items"`
	}
	member.do("GET", "/api/v1/config/history", nil, &hist)
	if len(hist.Items) == 0 {
		t.Fatal("member has no configuration history")
	}
	var d struct {
		Unified string `json:"unified"`
	}
	if c := member.do("GET", fmt.Sprintf("/api/v1/config/diff?from=%d&to=current", hist.Items[0].Serial), nil, &d); c != 200 {
		t.Fatalf("diff on member: %d", c)
	}
	if !strings.Contains(d.Unified, "+web1") && !strings.Contains(d.Unified, "web1") || strings.Contains(d.Unified, "prejoin-stale") && !strings.Contains(d.Unified, "-prejoin-stale") {
		t.Errorf("member diff to current: %q", d.Unified)
	}
	if !strings.Contains(d.Unified, "web1") {
		t.Errorf("member diff to current does not show the running configuration: %q", d.Unified)
	}
}
