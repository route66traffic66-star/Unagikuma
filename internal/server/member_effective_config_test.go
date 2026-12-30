package server

import (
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
