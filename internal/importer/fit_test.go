package importer

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/githubflyideas/unagikuma/internal/config"
)

func kumaOf(t *testing.T, o Options, monitors ...map[string]any) *Result {
	t.Helper()
	for i, m := range monitors {
		for k, v := range map[string]any{"id": i + 1, "type": "http", "url": "https://example.com/" + m["name"].(string), "interval": 60, "retryInterval": 60,
			"timeout": 48, "active": true, "accepted_statuscodes": []string{"200-299"}, "maxredirects": 10} {
			if _, ok := m[k]; !ok {
				m[k] = v
			}
		}
	}
	b, _ := json.Marshal(map[string]any{"version": "1.23.16", "notificationList": []any{}, "monitorList": monitors})
	r, err := Kuma(b, nil, o)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func recOf(r *Result, name string) *config.RecordSpec {
	for i := range r.Records {
		if r.Records[i].Name == name {
			return &r.Records[i]
		}
	}
	return nil
}

func itemNamed(r *Result, source string) Item {
	for _, it := range r.Items {
		if it.Source == source {
			return it
		}
	}
	return Item{}
}

// What Uptime Kuma allows and a check here may not have is brought to the
// bound, and the report says it: a check an hour, with the timeout of four
// fifths of it that Uptime Kuma sets, is the ordinary case.
func TestTimingsOutOfBoundsAreFittedAndSaid(t *testing.T) {
	r := kumaOf(t, Options{},
		map[string]any{"name": "hourly", "interval": 3600, "timeout": 2880},
		map[string]any{"name": "often", "maxretries": 200},
		map[string]any{"name": "rare", "interval": 60 * 86400, "retryInterval": 45 * 86400},
		map[string]any{"name": "plain"})
	for name, want := range map[string]string{"hourly": "timeout=10m", "often": "attempts=100", "rare": "retry=30d", "plain": "timeout=48s"} {
		if rec := recOf(r, name); rec == nil || !strings.Contains(rec.Render(), want) {
			t.Errorf("%s: %+v, want %s", name, rec, want)
		}
		if it := itemNamed(r, name); (it.Status == StatusAttention) != (name != "plain") {
			t.Errorf("%s is reported as %s: %s", name, it.Status, it.Why)
		}
	}
	if rec := recOf(r, "rare"); rec.Interval != "30d" {
		t.Errorf("interval %s", rec.Interval)
	}
	if why := itemNamed(r, "hourly").Why; !strings.Contains(why, "48m") || !strings.Contains(why, "10m") {
		t.Errorf("the report says %q", why)
	}
}

// A line of monitors.conf holds no line break. What means the same on one
// line is written so; what does not is left out alone.
func TestValuesOfSeveralLines(t *testing.T) {
	r := kumaOf(t, Options{},
		map[string]any{"name": "json", "method": "POST", "body": "{\n  \"a b\": \"c  d\",\r\n  \"n\": 1.0\n}"},
		map[string]any{"name": "xml", "method": "POST", "body": "<a>\n <b/>\n</a>"},
		map[string]any{"name": "word", "type": "keyword", "keyword": "\n first line\nsecond"},
		map[string]any{"name": "head", "headers": `{"X-Two": "a\nb"}`},
		map[string]any{"name": "value", "type": "json-query", "jsonPath": "$.a", "jsonPathOperator": "==", "expectedValue": "x\ny"},
		map[string]any{"name": "plain"})
	for name, want := range map[string]string{"json": `body="{\"a b\":\"c  d\",\"n\":1.0}"`, "xml": `body="<a>  <b/> </a>"`, "word": `keyword="first line"`, "head": `header.x-two="a b"`} {
		if rec := recOf(r, name); rec == nil || !strings.Contains(rec.Render(), want) {
			t.Errorf("%s: %+v, want %s", name, rec, want)
		}
	}
	if s := itemNamed(r, "json").Status; s != StatusImported {
		t.Errorf("the same JSON on one line is reported as %s", s)
	}
	if it := itemNamed(r, "value"); recOf(r, "value") != nil || it.Status != StatusLeftOut || !strings.Contains(it.Why, "json-expect") {
		t.Errorf("a value of two lines: %+v", it)
	}
	if recOf(r, "plain") == nil || r.Monitors != 5 {
		t.Errorf("%d monitors", r.Monitors)
	}
	if strings.Count(r.Text, "second") > 0 {
		t.Errorf("a line of its own:\n%s", r.Text)
	}
}

func TestAnyStatusUpTo999(t *testing.T) {
	r := kumaOf(t, Options{}, map[string]any{"name": "any", "accepted_statuscodes": []string{"100-999"}}, map[string]any{"name": "two", "accepted_statuscodes": []string{"200-299", "404"}})
	if rec := recOf(r, "any").Render(); !strings.Contains(rec, "expect=100-599 ") {
		t.Error(rec)
	}
	if rec := recOf(r, "two").Render(); !strings.Contains(rec, "expect=200-299,404 ") {
		t.Error(rec)
	}
}

// A record the server would refuse is left out with the server's reason and
// takes its secrets with it; what named it keeps the rest.
func TestARefusedRecordCostsNoOther(t *testing.T) {
	r := &Result{Secrets: map[string]string{"a": "1", "b": "2"}, PushTokens: map[string]string{"job": "t"}, When: time.Now(), Monitors: 4, Channels: 2}
	opt := func(kv ...string) (out []config.Opt) {
		for i := 0; i < len(kv); i += 2 {
			out = append(out, config.Opt{Key: kv[i], Value: kv[i+1]})
		}
		return out
	}
	r.sections = []section{{recs: []config.RecordSpec{
		{Name: "gw", Type: "PING", Target: "bad"},
		{Name: "web", Type: "HTTP", Target: "https://example.com", Opts: opt("parent", "gw,sw", "policy", "pol")},
		{Name: "sw", Type: "PING", Target: "192.0.2.1", Opts: opt("policy", "lone")},
		{Name: "job", Type: "PUSH", Opts: opt("period", "1h")},
	}}, {shared: true, recs: []config.RecordSpec{
		{Name: "mail", Type: "CHANNEL", Target: "email", Opts: opt("password", "${secret:a}")},
		{Name: "chat", Type: "CHANNEL", Target: "slack", Opts: opt("url", "${secret:b}")},
		{Name: "pol", Type: "POLICY", Opts: opt("chain", "mail,chat")},
		{Name: "lone", Type: "POLICY", Opts: opt("chain", "mail")},
		{Name: "night", Type: "MAINT", Opts: opt("select", "name:gw,web")},
		{Name: "early", Type: "MAINT", Opts: opt("select", "name:gw")},
	}}}
	for _, s := range r.sections {
		for _, rec := range s.recs {
			kind := strings.ToLower(rec.Type)
			if config.IsMonitorType(rec.Type) {
				kind = "monitor"
			}
			r.add(Item{Kind: kind, Source: rec.Name, Name: rec.Name, Status: StatusImported})
		}
	}
	rounds := 0
	r.check = func(r *Result) map[string]string {
		rounds++
		wrong := map[string]string{}
		for _, s := range r.sections {
			for _, rec := range s.recs {
				m := optMap(rec.Opts)
				switch {
				case rec.Target == "bad" || rec.Name == "mail" || rec.Name == "job":
					wrong[rec.Name] = "no good"
				case rec.Type == "POLICY" && m["chain"] == "":
					wrong[rec.Name] = "needs a chain"
				case rec.Type == "MAINT" && m["select"] == "":
					wrong[rec.Name] = "needs select="
				}
			}
		}
		return wrong
	}
	r.finish()
	var names []string
	for _, rec := range r.Records {
		names = append(names, rec.Name)
	}
	if got := strings.Join(names, " "); got != "web sw chat pol night" {
		t.Fatalf("kept %s", got)
	}
	web, sw, pol, night := optMap(recOf(r, "web").Opts), optMap(recOf(r, "sw").Opts), optMap(recOf(r, "pol").Opts), optMap(recOf(r, "night").Opts)
	if web["parent"] != "sw" || web["policy"] != "pol" || sw["policy"] != "" || pol["chain"] != "chat" || night["select"] != "name:web" {
		t.Errorf("web %v, sw %v, pol %v, night %v", web, sw, pol, night)
	}
	if len(r.Secrets) != 1 || r.Secrets["b"] == "" || len(r.PushTokens) != 0 || r.Monitors != 2 || r.Channels != 1 {
		t.Errorf("secrets %v, push URLs %v, %d monitors, %d channels", r.Secrets, r.PushTokens, r.Monitors, r.Channels)
	}
	if it := itemNamed(r, "gw"); it.Status != StatusLeftOut || !strings.Contains(it.Why, "no good") {
		t.Errorf("%+v", it)
	}
	if it := itemNamed(r, "sw"); it.Status != StatusAttention || !strings.Contains(it.Why, "policy") {
		t.Errorf("%+v", it)
	}
	if rounds > 5 {
		t.Errorf("checked %d times", rounds)
	}
	if r.Blocked {
		t.Error("the rest is blocked")
	}
}

// Something wrong with the configuration itself, not with a record of the
// import, blocks it: nothing would be taken.
func TestAnImportThatCannotBeWrittenSaysSoInThePreview(t *testing.T) {
	r := kumaOf(t, Options{Check: func(*Result) map[string]string { return map[string]string{"": "line 3 is broken"} }}, map[string]any{"name": "plain"})
	if err := r.ActivationError(); !r.Blocked || err == nil || !strings.Contains(err.Error(), "line 3") {
		t.Fatalf("blocked %v: %v", r.Blocked, err)
	}
}
