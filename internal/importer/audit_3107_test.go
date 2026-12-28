package importer

import (
	"strings"
	"testing"
)

// A recursive descent ([BODY]..id) is not a direct child: trimming
// the leading dot must not turn it into the .id check. The same goes
// for a dot before a bracket step, which is not a step form here.
func TestGatusRecursiveDescentNotCarried(t *testing.T) {
	for _, cond := range []string{"[BODY]..id == 1", "[BODY].[0] == 1"} {
		r, err := Gatus([]byte("endpoints:\n  - name: json\n    url: https://example.invalid\n    conditions: ['"+cond+"']\n"), nil, Options{Now: testNow})
		if err != nil {
			t.Fatal(err)
		}
		if it := item(r, "json"); it == nil || it.Status != StatusAttention || !strings.Contains(it.Why, "not carried over") {
			t.Errorf("gatus %s: %+v", cond, it)
		}
		if strings.Contains(r.Text, "json-path=") || strings.Contains(r.Text, "assert.") {
			t.Errorf("gatus %s written:\n%s", cond, r.Text)
		}
		apply(t, soaOnly, r)
	}
}

// A JSON path must start with a name, a bracket step, or "$" followed
// by one of those: ".status" and "$status" are not paths the source
// tools read as a direct child, so they are not carried over either.
func TestJSONPathLeadingForms(t *testing.T) {
	for _, p := range []string{".status", "$status", "$.status..code"} {
		if validJSONPath(p) {
			t.Errorf("validJSONPath(%q) = true", p)
		}
	}
	for _, p := range []string{"status", "status.code", "$.status", "$[0]", "[0]", `status["a b"]`} {
		if !validJSONPath(p) {
			t.Errorf("validJSONPath(%q) = false", p)
		}
	}
	r, err := Kuma([]byte(`{"version":"1.23.0","monitorList":[
		{"id":1,"name":"json","type":"json-query","url":"https://example.invalid","jsonPath":".status","jsonPathOperator":"==","expectedValue":"ok","interval":60,"active":true}
		],"notificationList":[]}`), nil, Options{Now: testNow})
	if err != nil {
		t.Fatal(err)
	}
	if it := item(r, "json"); it == nil || it.Status != StatusAttention {
		t.Errorf("kuma .status: %+v", it)
	}
	if strings.Contains(r.Text, "json-path=") {
		t.Errorf("kuma .status written:\n%s", r.Text)
	}
	apply(t, soaOnly, r)
}

// grace= and system-channel= are the owner's timing and notification
// settings, like retry= and policy=: adding them to an imported
// monitor must not make an unchanged re-import look like a changed
// check and spawn a corrected copy beside it.
func TestReimportOwnerSettings(t *testing.T) {
	if checkKey("HTTP", "https://example.invalid", map[string]string{"grace": "5m", "system-channel": "yes"}) !=
		checkKey("HTTP", "https://example.invalid", nil) {
		t.Error("grace/system-channel change the check key")
	}
	cfg := loadCfg(t, soaOnly+"shop 60s IN HTTP https://example.invalid title=shop expect=200 keyword=healthy attempts=1 timeout=10s grace=5m system-channel=yes disabled=yes\n")
	again, err := Gatus([]byte("endpoints:\n  - name: shop\n    url: https://example.invalid\n    conditions: ['[STATUS] == 200', '[BODY] == pat(*healthy*)']\n"), cfg, Options{Now: testNow})
	if err != nil {
		t.Fatal(err)
	}
	if again.Monitors != 0 || again.Items[0].Status != StatusSkipped {
		t.Fatalf("unchanged re-import with owner settings: %+v\n%s", again.Items, again.Text)
	}
}

// Spellings of the same check meet in the check key: a default port
// written with leading zeros, a bracketed IPv6 host without a port,
// a zero certificate warning, and an assertion whose quoted JSON key
// holds a space.
func TestCheckKeySpellings(t *testing.T) {
	same := [][2]struct {
		typ, target string
		opts        map[string]string
	}{
		{{"HTTP", "https://example.invalid:0443/a", nil}, {"HTTP", "https://example.invalid/a", nil}},
		{{"TCP", "10.0.0.1:0443", nil}, {"TCP", "10.0.0.1:443", nil}},
		{{"PING", "[::1]", nil}, {"PING", "::1", nil}},
		{{"HTTP", "https://example.invalid", map[string]string{"cert-days": "00"}}, {"HTTP", "https://example.invalid", nil}},
		{{"HTTP", "https://example.invalid", map[string]string{"assert.1": `json $["a b"] ne x`}},
			{"HTTP", "https://example.invalid", map[string]string{"assert.1": `json ["a b"] ne x`}}},
	}
	for i, pair := range same {
		a := checkKey(pair[0].typ, pair[0].target, pair[0].opts)
		b := checkKey(pair[1].typ, pair[1].target, pair[1].opts)
		if a != b {
			t.Errorf("same %d: %q != %q", i, a, b)
		}
	}
}
