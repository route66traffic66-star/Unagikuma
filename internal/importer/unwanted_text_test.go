package importer

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/githubflyideas/unagikuma/internal/config"
	"github.com/githubflyideas/unagikuma/internal/probe"
)

// judged runs an imported monitor against a page that answers body.
func judged(t *testing.T, cfg *config.Config, name string, page *string, body string) bool {
	t.Helper()
	m := cfg.FindMonitor(name)
	if m == nil {
		t.Fatalf("%s was not imported", name)
	}
	*page = body
	opts := map[string]string{} // what the check itself reads, not the timing and the names
	for k, v := range m.Opts {
		switch {
		case strings.HasPrefix(k, "assert"), strings.HasPrefix(k, "keyword"), k == "absent", k == "expect", k == "no-follow", k == "host":
			opts[k] = v
		}
	}
	r := probe.Run(context.Background(), probe.Spec{Name: name, Type: m.Type, Target: m.Target, Opts: opts, Timeout: 5 * time.Second})
	if r.Vote == probe.VoteAbstain {
		t.Fatalf("%s: no verdict: %s", name, r.Detail)
	}
	return r.Vote == probe.VoteOK
}

func pageServer(t *testing.T) (url string, page *string) {
	page = new(string)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, *page) }))
	t.Cleanup(srv.Close)
	return srv.URL, page
}

// A check that a text must NOT be on the page judges the same way after the
// import as it did in the other tool: the page is fine without the text and
// has failed with it.
func TestUnwantedTextKeepsItsMeaning(t *testing.T) {
	url, page := pageServer(t)
	host := strings.TrimPrefix(url, "http://")
	addr, port, _ := strings.Cut(host, ":")
	from := map[string]func() *Result{
		"kuma": func() *Result {
			r, err := Kuma([]byte(fmt.Sprintf(`{"version":"1.23.0","monitorList":[
			 {"id":1,"name":"shop","type":"keyword","url":%q,"keyword":"fatal error","invertKeyword":true,"interval":60,"active":true}],"notificationList":[]}`, url)), nil, Options{Now: testNow})
			if err != nil {
				t.Fatal(err)
			}
			return r
		},
		"gatus": func() *Result {
			r, err := Gatus([]byte("endpoints:\n  - name: shop\n    url: "+url+"\n    conditions: [\"[STATUS] == 200\", \"[BODY] != pat(*fatal error*)\"]\n"), nil, Options{Now: testNow})
			if err != nil {
				t.Fatal(err)
			}
			return r
		},
		"nagios": func() *Result {
			return nagiosImport(t, `
define command { command_name check_http
 command_line $USER1$/check_http -I $HOSTADDRESS$ $ARG1$ }
define host { host_name shop
 address `+addr+` }
define service { host_name shop
 service_description page
 check_command check_http!-p `+port+` -r "fatal error" --invert-regex }
`)
		},
	}
	for tool, imported := range from {
		res := imported()
		_, cfg := apply(t, soaOnly, res)
		name := map[string]string{"kuma": "shop", "gatus": "shop", "nagios": "shop-page"}[tool]
		if !judged(t, cfg, name, page, "<h1>Welcome, yes</h1>") {
			t.Errorf("%s: the healthy page is reported as failed: %v", tool, cfg.FindMonitor(name).Opts)
		}
		if judged(t, cfg, name, page, "fatal error: database gone") {
			t.Errorf("%s: the page with the unwanted text is reported as fine: %v", tool, cfg.FindMonitor(name).Opts)
		}
		for _, it := range res.Items {
			if it.Kind == "monitor" && it.Name == name && it.Status != StatusImported {
				t.Errorf("%s: carried over as it was, so nothing needs a look: %+v", tool, it)
			}
		}
	}
}

// Gatus can ask for one text and forbid another in the same endpoint. Both
// are carried; a second one of a kind is named.
func TestGatusWantedAndUnwantedText(t *testing.T) {
	url, page := pageServer(t)
	r, err := Gatus([]byte("endpoints:\n  - name: shop\n    url: "+url+"\n    conditions: [\"[BODY] == pat(*healthy*)\", \"[BODY] != pat(*degraded*)\"]\n"+
		"  - name: two\n    url: "+url+"/two\n    conditions: [\"[BODY] != pat(*a1*)\", \"[BODY] != pat(*b2*)\"]\n"+
		"  - name: whole\n    url: "+url+"/whole\n    conditions: [\"[BODY] != stopped\"]\n"), nil, Options{Now: testNow})
	if err != nil {
		t.Fatal(err)
	}
	_, cfg := apply(t, soaOnly, r)
	for body, want := range map[string]bool{"healthy": true, "healthy but degraded": false, "nothing": false} {
		if got := judged(t, cfg, "shop", page, body); got != want {
			t.Errorf("%q: fine %v, want %v", body, got, want)
		}
	}
	if it := item(r, "two"); it == nil || it.Status != StatusAttention || !strings.Contains(it.Why, "b2") {
		t.Errorf("the second unwanted text is not named: %+v", it)
	}
	if it := item(r, "whole"); it == nil || it.Status != StatusAttention || !strings.Contains(it.Why, "whole reply") {
		t.Errorf("Gatus compares the whole body, this check searches it: %+v", it)
	}
}

// A pattern that Nagios must not find is carried when it is plain text, or a
// choice between plain texts. Any other pattern has no opposite here: the
// report says that it is not checked, and the monitor does not look for it
// the other way round.
func TestNagiosUnwantedPattern(t *testing.T) {
	url, page := pageServer(t)
	addr, port, _ := strings.Cut(strings.TrimPrefix(url, "http://"), ":")
	service := func(name, args string) string {
		return "define service { host_name shop\n service_description " + name + "\n check_command check_http!-p " + port + " " + args + " }\n"
	}
	res := nagiosImport(t, `
define command { command_name check_http
 command_line $USER1$/check_http -I $HOSTADDRESS$ $ARG1$ }
define host { host_name shop
 address `+addr+` }
`+service("choice", `-r "fatal|time\.out|gone" --invert-regex`)+service("pattern", `-u /p -r "err[0-9]+" --invert-regex`)+
		service("nocase", `-u /n -R "fatal" --invert-regex`)+service("string", `-s "Welcome" --invert-regex`))
	_, cfg := apply(t, soaOnly, res)
	for body, want := range map[string]bool{"all well": true, "fatal": false, "a time.out": false, "a timeXout": true, "gone": false} {
		if got := judged(t, cfg, "shop-choice", page, body); got != want {
			t.Errorf("choice, %q: fine %v, want %v (%v)", body, got, want, cfg.FindMonitor("shop-choice").Opts)
		}
	}
	for _, n := range []string{"pattern", "nocase"} {
		if it := item(res, "shop / "+n); it == nil || it.Status != StatusAttention || !strings.Contains(it.Why, "--invert-regex") {
			t.Errorf("%s: what is not checked is not named: %+v", n, it)
		}
		if !judged(t, cfg, "shop-"+n, page, "all well") {
			t.Errorf("%s: the healthy page is reported as failed: %v", n, cfg.FindMonitor("shop-"+n).Opts)
		}
	}
	// In double quotes a shell keeps the backslash of a pattern.
	wanted := nagiosImport(t, `
define command { command_name check_http
 command_line $USER1$/check_http -I $HOSTADDRESS$ $ARG1$ }
define host { host_name shop
 address `+addr+` }
`+service("version", `-r "v1\.2"`))
	_, wcfg := apply(t, soaOnly, wanted)
	if !judged(t, wcfg, "shop-version", page, "v1.2") || judged(t, wcfg, "shop-version", page, "v1x2") {
		t.Errorf("pattern: %v", wcfg.FindMonitor("shop-version").Opts)
	}
	// --invert-regex is about -r and -R; the text of -s must still be there.
	if !judged(t, cfg, "shop-string", page, "Welcome") || judged(t, cfg, "shop-string", page, "nothing") {
		t.Errorf("-s: %v", cfg.FindMonitor("shop-string").Opts)
	}
}

func TestPlainChoicesGroupedAlternation(t *testing.T) {
	cases := []struct {
		pattern string
		want    []string
	}{
		{"Maintenance", []string{"Maintenance"}},
		{"(Maintenance)", []string{"Maintenance"}},
		{"fatal|out of memory", []string{"fatal", "out of memory"}},
		{"(fatal|out of memory)", []string{"fatal", "out of memory"}},
		{"(fatal|(out of memory|panic))", []string{"fatal", "out of memory", "panic"}},
		{"err[0-9]+", nil},
		{"(?i)fatal|panic", nil},
		{"fatal|", nil},
		{" leading|ok", nil},
	}
	for _, tc := range cases {
		got := plainChoices(tc.pattern)
		if len(got) != len(tc.want) {
			t.Errorf("plainChoices(%q) = %v, want %v", tc.pattern, got, tc.want)
			continue
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("plainChoices(%q)[%d] = %q, want %q", tc.pattern, i, got[i], tc.want[i])
			}
		}
	}
}
