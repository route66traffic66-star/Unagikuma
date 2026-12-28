package notify

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestRecoveryDigestPresetsAreNotHighSeverityAlarms(t *testing.T) {
	rec := &Message{
		Kind:       "DIGEST",
		Priority:   "low",
		Status:     "ok",
		Title:      "34 services are back",
		Body:       "web01: back\ndb01: all 20 services are back",
		Time:       time.Date(2026, 12, 28, 1, 0, 0, 0, time.UTC),
		Instance:   "hq",
		DeliveryID: "d-rec-1",
		Lang:       "en",
	}
	fail := &Message{
		Kind:       "DIGEST",
		Priority:   "high",
		Title:      "Services failing: 12, please act now",
		Body:       "web01: connection refused",
		Time:       time.Date(2026, 12, 28, 1, 0, 0, 0, time.UTC),
		Instance:   "hq",
		DeliveryID: "d-fail-1",
		Lang:       "en",
	}

	if err := LoadError(); err != nil {
		t.Fatalf("LoadError: %v", err)
	}
	all := presets

	// Render every preset that branches on .IsRecovery to ensure valid template execution.
	dummyOpts := func(pr *Preset) map[string]string {
		o := map[string]string{
			"url": "https://example.com/hook", "token": "tok", "user-key": "uk",
			"routing-key": "rk", "api-key": "ak", "key": "k", "channel": "ch",
			"environment": "prod", "topic": "alerts", "host": "https://ntfy.example.com",
		}
		for _, f := range pr.Fields {
			if o[f.Key] == "" {
				o[f.Key] = "val"
			}
		}
		return o
	}

	for id, pr := range all {
		if !strings.Contains(pr.Body, ".IsRecovery") && !strings.Contains(pr.URL, ".IsRecovery") {
			continue
		}
		opts := dummyOpts(pr)
		if pr.Body != "" {
			if pr.ContentType == "form" {
				if _, err := renderTemplateForm(pr.Body, templateDataForm(rec, opts)); err != nil {
					t.Errorf("preset %s failed to render recovery digest form body: %v", id, err)
				}
			} else {
				if _, err := renderTemplateJSON(pr.Body, templateData(rec, opts, true)); err != nil {
					t.Errorf("preset %s failed to render recovery digest JSON body: %v", id, err)
				}
			}
		}
		if pr.URL != "" {
			if _, err := renderTemplate(pr.URL, templateData(rec, opts, false)); err != nil {
				t.Errorf("preset %s failed to render recovery digest URL: %v", id, err)
			}
		}
	}

	checkJSON := func(t *testing.T, presetID string, m *Message) map[string]any {
		t.Helper()
		pr, ok := all[presetID]
		if !ok {
			t.Fatalf("preset %q not found", presetID)
		}
		out, err := renderTemplateJSON(pr.Body, templateData(m, dummyOpts(pr), true))
		if err != nil {
			t.Fatalf("preset %s render: %v", presetID, err)
		}
		var doc map[string]any
		if err := json.Unmarshal([]byte(out), &doc); err != nil {
			t.Fatalf("preset %s invalid JSON %q: %v", presetID, out, err)
		}
		return doc
	}

	// ntfy headers: recovery digest -> default priority & white_check_mark tag
	ntfy := all["ntfy"]
	ntfyPrio, err := renderTemplate(ntfy.Headers["Priority"], templateData(rec, nil, false))
	if err != nil || ntfyPrio != "default" {
		t.Errorf("ntfy recovery digest Priority = %q (err=%v), want default", ntfyPrio, err)
	}
	ntfyTag, err := renderTemplate(ntfy.Headers["Tags"], templateData(rec, nil, false))
	if err != nil || ntfyTag != "white_check_mark" {
		t.Errorf("ntfy recovery digest Tags = %q (err=%v), want white_check_mark", ntfyTag, err)
	}
	ntfyFailPrio, _ := renderTemplate(ntfy.Headers["Priority"], templateData(fail, nil, false))
	if ntfyFailPrio != "high" {
		t.Errorf("ntfy failure digest Priority = %q, want high", ntfyFailPrio)
	}

	// Gotify: priority 4 on recovery digest, 8 on failure digest
	if got := checkJSON(t, "gotify", rec)["priority"]; got != float64(4) {
		t.Errorf("gotify recovery digest priority = %v, want 4", got)
	}
	if got := checkJSON(t, "gotify", fail)["priority"]; got != float64(8) {
		t.Errorf("gotify failure digest priority = %v, want 8", got)
	}

	// Pushover: priority 0 on recovery digest, 1 on failure digest
	if got := checkJSON(t, "pushover", rec)["priority"]; got != float64(0) {
		t.Errorf("pushover recovery digest priority = %v, want 0", got)
	}
	if got := checkJSON(t, "pushover", fail)["priority"]; got != float64(1) {
		t.Errorf("pushover failure digest priority = %v, want 1", got)
	}

	// PagerDuty: resolve (not trigger) on recovery digest, trigger on failure digest
	if got := checkJSON(t, "pagerduty", rec)["event_action"]; got != "resolve" {
		t.Errorf("pagerduty recovery digest event_action = %v, want resolve", got)
	}
	if got := checkJSON(t, "pagerduty", fail)["event_action"]; got != "trigger" {
		t.Errorf("pagerduty failure digest event_action = %v, want trigger", got)
	}

	// Every preset with timeSensitive must set it to false on recovery digest.
	for id, pr := range all {
		if strings.Contains(pr.Body, "timeSensitive") {
			if got := checkJSON(t, id, rec)["timeSensitive"]; got != false {
				t.Errorf("preset %s recovery digest timeSensitive = %v, want false", id, got)
			}
			if got := checkJSON(t, id, fail)["timeSensitive"]; got != true {
				t.Errorf("preset %s failure digest timeSensitive = %v, want true", id, got)
			}
		}
	}

	// Opsgenie / JSM close URL must not have an empty alias on recovery digest.
	for id, pr := range all {
		if strings.Contains(pr.URL, "/close?identifierType=alias") {
			u, err := renderTemplate(pr.URL, templateData(rec, dummyOpts(pr), false))
			if err != nil {
				t.Fatalf("preset %s URL render: %v", id, err)
			}
			if strings.Contains(u, "/unagikuma-/close") || !strings.Contains(u, "unagikuma-d-rec-1/close") {
				t.Errorf("preset %s recovery digest URL = %q, want DeliveryID fallback alias", id, u)
			}
		}
	}
}
