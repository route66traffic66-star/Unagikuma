package importer

import (
	"strings"
	"testing"

	"github.com/githubflyideas/unagikuma/internal/config"
)

func loadCfg(t *testing.T, text string) *config.Config {
	t.Helper()
	_, cfg, diags := config.Load("monitors.conf", []byte(text), config.Options{SecretKnown: func(string) bool { return true }})
	if config.HasErrors(diags) {
		t.Fatalf("load: %v\n%s", diags, text)
	}
	return cfg
}

// A line break in the Kuma version or the file name must not end the
// header comment and inject records into monitors.conf.
func TestRenderHeaderInjection(t *testing.T) {
	r, err := Kuma([]byte(`{"version":"1.0\ninjected IN HTTP https://evil.example/","monitorList":[
		{"id":1,"name":"shop","type":"http","url":"https://example.invalid","interval":60,"active":true}],"notificationList":[]}`),
		nil, Options{Now: testNow, File: "backup.json\r\ninjected2 IN PING 10.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(r.Text, "\n") {
		if strings.HasPrefix(line, "injected") {
			t.Fatalf("injected record in block:\n%s", r.Text)
		}
	}
	_, cfg := apply(t, soaOnly, r)
	if cfg.FindMonitor("injected") != nil || cfg.FindMonitor("injected2") != nil || cfg.FindMonitor("shop") == nil {
		t.Fatalf("monitors: %+v", cfg.Monitors)
	}
}

func gatusShop(t *testing.T, cond string) *Result {
	t.Helper()
	r, err := Gatus([]byte("endpoints:\n  - name: shop\n    url: https://example.invalid\n    conditions: ['[STATUS] == 200', '"+cond+"']\n"), nil, Options{Now: testNow})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// Re-importing a Gatus or Checkmate monitor whose options changed
// must not skip it as unchanged: the corrected check is imported
// paused as name-2, the old record left alone, and a further
// re-import recognises the corrected copy.
func TestAdapterReimportChangedOptions(t *testing.T) {
	r := gatusShop(t, "[BODY] == pat(*healthy*)")
	_, cfg := apply(t, soaOnly, r)

	again, err := Gatus([]byte("endpoints:\n  - name: shop\n    url: https://example.invalid\n    conditions: ['[STATUS] == 200', '[BODY] == pat(*healthy*)']\n"), cfg, Options{Now: testNow})
	if err != nil {
		t.Fatal(err)
	}
	if again.Monitors != 0 || again.Items[0].Status != StatusSkipped {
		t.Fatalf("unchanged re-import: %+v\n%s", again.Items, again.Text)
	}

	changed, err := Gatus([]byte("endpoints:\n  - name: shop\n    url: https://example.invalid\n    conditions: ['[STATUS] == 200', '[BODY] != pat(*fatal*)']\n"), cfg, Options{Now: testNow})
	if err != nil {
		t.Fatal(err)
	}
	if changed.Monitors != 1 || len(changed.Records) != 1 || changed.Records[0].Name != "shop-2" {
		t.Fatalf("changed re-import: %+v\n%s", changed.Items, changed.Text)
	}
	if !strings.Contains(changed.Text, "absent=fatal") || !strings.Contains(changed.Text, "disabled=yes") {
		t.Fatalf("corrected copy not paused with new options:\n%s", changed.Text)
	}
	if it := changed.Items[0]; it.Status != StatusAttention || !strings.Contains(it.Why, "differ") {
		t.Fatalf("changed re-import not explained: %+v", it)
	}
	_, cfg2 := apply(t, soaOnly+"shop 60s IN HTTP https://example.invalid title=shop expect=200 keyword=healthy attempts=1 timeout=10s disabled=yes\n", changed)
	third, err := Gatus([]byte("endpoints:\n  - name: shop\n    url: https://example.invalid\n    conditions: ['[STATUS] == 200', '[BODY] != pat(*fatal*)']\n"), cfg2, Options{Now: testNow})
	if err != nil {
		t.Fatal(err)
	}
	if third.Monitors != 0 || third.Items[0].Status != StatusSkipped || third.Items[0].Name != "shop-2" {
		t.Fatalf("re-import after correction: %+v\n%s", third.Items, third.Text)
	}

	// The old inverted form an earlier import wrote (keyword=X with
	// absent=yes) is a changed-options case, not an unchanged one.
	old := loadCfg(t, soaOnly+"shop 60s IN HTTP https://example.invalid title=shop expect=200 keyword=fatal absent=yes attempts=1 timeout=10s disabled=yes\n")
	fixed, err := Gatus([]byte("endpoints:\n  - name: shop\n    url: https://example.invalid\n    conditions: ['[STATUS] == 200', '[BODY] != pat(*fatal*)']\n"), old, Options{Now: testNow})
	if err != nil {
		t.Fatal(err)
	}
	if fixed.Monitors != 1 || fixed.Records[0].Name != "shop-2" || !strings.Contains(fixed.Text, "absent=fatal") ||
		!strings.Contains(fixed.Items[0].Why, "opposite") {
		t.Fatalf("old inverted not corrected: %+v\n%s", fixed.Items, fixed.Text)
	}

	// Checkmate: a changed interval is a changed option too.
	cm := `[{"name":"cm","type":"http","url":"https://example.invalid","interval":60000,"isActive":true,"proxyMode":"none","statusWindowSize":1,"statusWindowThreshold":100}]`
	rc, err := Checkmate([]byte(cm), nil, Options{Now: testNow})
	if err != nil {
		t.Fatal(err)
	}
	_, cmCfg := apply(t, soaOnly, rc)
	rc2, err := Checkmate([]byte(strings.Replace(cm, "60000", "90000", 1)), cmCfg, Options{Now: testNow})
	if err != nil {
		t.Fatal(err)
	}
	if rc2.Monitors != 1 || rc2.Records[0].Name != "cm-2" || !strings.Contains(rc2.Items[0].Why, "interval") {
		t.Fatalf("checkmate changed re-import: %+v\n%s", rc2.Items, rc2.Text)
	}
}

// A DNS endpoint re-imports as already here: its record type is DNS
// even though the configuration reads it as a UDP check.
func TestGatusDNSReimportSkips(t *testing.T) {
	data := []byte("endpoints:\n  - name: resolver\n    url: dns://1.1.1.1\n    dns: {query-name: example.com, query-type: A}\n    conditions: ['[DNS_RCODE] == NOERROR', '[BODY] == 93.184.216.34']\n")
	r, err := Gatus(data, nil, Options{Now: testNow})
	if err != nil {
		t.Fatal(err)
	}
	if r.Monitors != 1 {
		t.Fatalf("dns import: %+v\n%s", r.Items, r.Text)
	}
	_, cfg := apply(t, soaOnly, r)
	again, err := Gatus(data, cfg, Options{Now: testNow})
	if err != nil {
		t.Fatal(err)
	}
	if again.Monitors != 0 || again.Items[0].Status != StatusSkipped {
		t.Fatalf("dns re-import: %+v\n%s", again.Items, again.Text)
	}
}

// pat() and any() are Gatus functions, never literal values: on a
// JSON path, on the whole body, and on [STATUS].
func TestGatusPatAny(t *testing.T) {
	r, err := Gatus([]byte(`endpoints:
  - name: json-pat
    url: https://example.invalid/a
    conditions: ["[BODY].name == pat(john*)", "[BODY].status != pat(*bad*)"]
  - name: json-any
    url: https://example.invalid/b
    conditions: ["[BODY].id == any(1, 2)", "[BODY].state != any(down, error)"]
  - name: whole-any
    url: https://example.invalid/c
    conditions: ["[BODY] == any(healthy, ok)"]
  - name: whole-not-any
    url: https://example.invalid/d
    conditions: ["[BODY] != any(stopped, halted)"]
  - name: status-any
    url: https://example.invalid/e
    conditions: ["[STATUS] == any(200, 429)"]
  - name: status-pat
    url: https://example.invalid/f
    conditions: ["[STATUS] == pat(2*)"]
`), nil, Options{Now: testNow})
	if err != nil {
		t.Fatal(err)
	}
	if r.Monitors != 6 {
		t.Fatalf("monitors: %+v\n%s", r.Items, r.Text)
	}
	for _, bad := range []string{"pat(", "any("} {
		if strings.Contains(r.Text, bad) {
			t.Fatalf("literal %s in block:\n%s", bad, r.Text)
		}
	}
	for _, want := range []string{
		`assert.1="json name regex ^john.*$"`,
		`assert.2="json status not-contains bad"`,
		`assert.1="json id regex ^(1|2)$"`,
		`assert.2="json state ne down"`,
		`assert.3="json state ne error"`,
		`keyword-regex="(healthy|ok)"`,
		`assert.1="not-contains stopped"`,
		`assert.2="not-contains halted"`,
		"expect=200,429",
		"expect=200-299",
	} {
		if !strings.Contains(r.Text, want) {
			t.Errorf("missing %q in:\n%s", want, r.Text)
		}
	}
	apply(t, soaOnly, r)
}

// An empty wanted or unwanted text, or an empty JSON value, is
// flagged degraded instead of silently becoming a check that passes
// everything.
func TestEmptyValuesFlagged(t *testing.T) {
	rk, err := Kuma([]byte(`{"version":"1.23.0","monitorList":[
		{"id":1,"name":"want","type":"keyword","url":"https://example.invalid/a","keyword":"","interval":60,"active":true},
		{"id":2,"name":"unwant","type":"keyword","url":"https://example.invalid/b","keyword":"","invertKeyword":true,"interval":60,"active":true},
		{"id":3,"name":"json","type":"json-query","url":"https://example.invalid/c","jsonPath":"$.status","jsonPathOperator":"==","expectedValue":"","interval":60,"active":true}
		],"notificationList":[]}`), nil, Options{Now: testNow})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"want", "unwant", "json"} {
		if it := item(rk, name); it == nil || it.Status != StatusAttention || !strings.Contains(it.Why, "empty") {
			t.Errorf("kuma %s: %+v", name, it)
		}
	}
	if strings.Contains(rk.Text, "keyword=") || strings.Contains(rk.Text, "absent=") || strings.Contains(rk.Text, "json-expect=") {
		t.Errorf("empty value written:\n%s", rk.Text)
	}

	rg, err := Gatus([]byte(`endpoints:
  - name: want
    url: https://example.invalid/a
    conditions: ["[BODY] == pat(**)"]
  - name: unwant
    url: https://example.invalid/b
    conditions: ["[BODY] != pat(**)"]
  - name: json
    url: https://example.invalid/c
    conditions: ['[BODY].status == ""']
  - name: whole
    url: https://example.invalid/d
    conditions: ['[BODY] != ""']
`), nil, Options{Now: testNow})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"want", "unwant", "json", "whole"} {
		if it := item(rg, name); it == nil || it.Status != StatusAttention || !strings.Contains(it.Why, "empty") {
			t.Errorf("gatus %s: %+v", name, it)
		}
	}
	if strings.Contains(rg.Text, "keyword=") || strings.Contains(rg.Text, "absent=") || strings.Contains(rg.Text, "json-expect=") {
		t.Errorf("empty value written:\n%s", rg.Text)
	}
	apply(t, soaOnly, rg)

	rn := nagiosImport(t, `
define command { command_name check_http
 command_line $USER1$/check_http -I $HOSTADDRESS$ $ARG1$ }
define host { host_name shop
 address 10.0.0.1 }
define service { host_name shop
 service_description empty-string
 check_command check_http!-u /a -s "" }
define service { host_name shop
 service_description empty-unwanted
 check_command check_http!-u /b -r "" --invert-regex }
`)
	for _, name := range []string{"shop / empty-string", "shop / empty-unwanted"} {
		if it := item(rn, name); it == nil || it.Status != StatusAttention || !strings.Contains(it.Why, "empty") {
			t.Errorf("nagios %s: %+v", name, it)
		}
	}
}

// A JSON path the probe cannot read as written — a wildcard, a
// recursive descent, a filter, a huge index — is reported as not
// carried over, not written into the configuration.
func TestJSONPathValidation(t *testing.T) {
	for _, path := range []string{"$.items[*].id", "$..id", "$.items[99999999999999999999]", "$.a[?(@.x>1)]", "$.a[-1]", "$.a[1:2]"} {
		r, err := Kuma([]byte(`{"version":"1.23.0","monitorList":[
			{"id":1,"name":"json","type":"json-query","url":"https://example.invalid","jsonPath":`+quoteJSON(path)+`,"jsonPathOperator":"==","expectedValue":"1","interval":60,"active":true}
			],"notificationList":[]}`), nil, Options{Now: testNow})
		if err != nil {
			t.Fatal(err)
		}
		if it := item(r, "json"); it == nil || it.Status != StatusAttention {
			t.Errorf("kuma path %s: %+v", path, it)
		}
		if strings.Contains(r.Text, "json-path=") {
			t.Errorf("kuma path %s written:\n%s", path, r.Text)
		}
		apply(t, soaOnly, r)
	}
	for _, cond := range []string{"[BODY].items[*].id == 1", "[BODY].items[9999999999] == 1", "[BODY].* == 1"} {
		r, err := Gatus([]byte("endpoints:\n  - name: json\n    url: https://example.invalid\n    conditions: ['"+cond+"']\n"), nil, Options{Now: testNow})
		if err != nil {
			t.Fatal(err)
		}
		if it := item(r, "json"); it == nil || it.Status != StatusAttention {
			t.Errorf("gatus %s: %+v", cond, it)
		}
		if strings.Contains(r.Text, "json-path=") || strings.Contains(r.Text, "assert.") {
			t.Errorf("gatus %s written:\n%s", cond, r.Text)
		}
		apply(t, soaOnly, r)
	}
	if !validJSONPath("$.a[0].b") || !validJSONPath(`$["a b"].c`) || validJSONPath("$.a.*") || validJSONPath("") || validJSONPath("$") {
		t.Error("validJSONPath subset wrong")
	}
}

func quoteJSON(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
}

// checkKey tells apart checks that differ in what they ask or judge,
// and recognises the same check spelled another way.
func TestCheckKey(t *testing.T) {
	type spec struct {
		typ, target string
		opts        map[string]string
	}
	same := [][2]spec{
		{{"HTTP", "https://EXAMPLE.invalid:443/Path?Q=Ab", map[string]string{"method": "GET"}},
			{"HTTP", "https://example.invalid/Path?Q=Ab", nil}},
		{{"HTTP", "https://example.invalid", map[string]string{"assert.1": "contains a", "assert.2": "json $.s ne x"}},
			{"HTTP", "https://example.invalid/", map[string]string{"assert.1": "json s ne x", "assert.2": "contains a"}}},
		{{"HTTP", "https://example.invalid", map[string]string{"expect": "404,200-299,201"}},
			{"HTTP", "https://example.invalid", map[string]string{"expect": "200-299,404"}}},
		{{"HTTP", "https://example.invalid", map[string]string{"json-path": "$.status"}},
			{"HTTP", "https://example.invalid", map[string]string{"json-path": "status"}}},
		{{"DNS", "1.1.1.1:53", map[string]string{"query": "Example.COM", "qtype": "A"}},
			{"DNS", "1.1.1.1", map[string]string{"query": "example.com"}}},
	}
	for i, pair := range same {
		a := checkKey(pair[0].typ, pair[0].target, pair[0].opts)
		b := checkKey(pair[1].typ, pair[1].target, pair[1].opts)
		if a != b {
			t.Errorf("same %d: %q != %q", i, a, b)
		}
	}
	baseOpts := map[string]string{"json-path": "$.s", "json-expect": "down", "expect": "404", "body": "pong", "host": "example.com", "header.x-token": "b", "keyword": "healthy", "absent": "error", "method": "PUT"}
	base := checkKey("HTTP", "https://example.invalid/Path?Q=Ab", baseOpts)
	for i, opts := range []map[string]string{
		{"json-expect": "ok"},
		{"expect": "200"},
		{"body": "ping"},
		{"host": "other.example.com"},
		{"header.x-token": "a"},
		{"keyword": "fatal"},
		{"absent": "fatal"},
		{"method": "POST"},
		{"insecure": "yes"},
	} {
		merged := map[string]string{}
		for k, v := range baseOpts {
			merged[k] = v
		}
		for k, v := range opts {
			merged[k] = v
		}
		if checkKey("HTTP", "https://example.invalid/Path?Q=Ab", merged) == base {
			t.Errorf("differ %d (%v) merged", i, opts)
		}
	}
	// Path and query case matter.
	if checkKey("HTTP", "https://example.invalid/Path", nil) == checkKey("HTTP", "https://example.invalid/path", nil) {
		t.Error("path case merged")
	}
	if checkKey("HTTP", "https://example.invalid/?Q=Ab", nil) == checkKey("HTTP", "https://example.invalid/?q=ab", nil) {
		t.Error("query case merged")
	}
	// Two Kuma monitors on one URL expecting different JSON values
	// are two checks.
	r, err := Kuma([]byte(`{"version":"1.23.0","monitorList":[
		{"id":1,"name":"a","type":"json-query","url":"https://example.invalid","jsonPath":"$.s","jsonPathOperator":"==","expectedValue":"ok","interval":60,"active":true},
		{"id":2,"name":"b","type":"json-query","url":"https://example.invalid","jsonPath":"$.s","jsonPathOperator":"==","expectedValue":"down","interval":60,"active":true}
		],"notificationList":[]}`), nil, Options{Now: testNow})
	if err != nil {
		t.Fatal(err)
	}
	if r.Monitors != 2 {
		t.Fatalf("differing json-expect merged: %+v\n%s", r.Items, r.Text)
	}
}

// The destination file's $DEFAULT must not leak into imported
// records: the import block resets it.
func TestImportResetsDefault(t *testing.T) {
	r := gatusShop(t, "[BODY] == pat(*healthy*)")
	if !strings.Contains(r.Text, "\n$DEFAULT\n") {
		t.Fatalf("no $DEFAULT reset in block:\n%s", r.Text)
	}
	base := soaOnly + "$DEFAULT group=web tags=env:prod\nold IN PING 10.0.0.1\n"
	_, cfg := apply(t, base, r)
	if old := cfg.FindMonitor("old"); old == nil || old.Group != "web" {
		t.Fatalf("existing monitor lost its defaults: %+v", old)
	}
	shop := cfg.FindMonitor("shop")
	if shop == nil || shop.Group != "" || len(shop.Tags) != 0 {
		t.Fatalf("$DEFAULT leaked into import: %+v", shop)
	}
}
