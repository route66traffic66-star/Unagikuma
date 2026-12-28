package server

import (
	"testing"
	"time"

	"github.com/githubflyideas/unagikuma/internal/license"
)

// TestPreferencesValidated: an account's preferences hold its style,
// language and time zone, each a short name, and nothing else.
func TestPreferencesValidated(t *testing.T) {
	e := newEnv(t, testBind, nil)
	e.setup()
	for body, want := range map[string]int{
		`{"style":"classic","lang":"ja","timezone":"Asia/Tokyo"}`: 200,
		`{"style":"retail"}`:                       400,
		`{"style":""}`:                             200,
		`{"evil":"x"}`:                             400,
		`{"style":{"nested":true}}`:                400,
		`{"timezone":"<script>alert(1)</script>"}`: 400,
	} {
		c, _ := e.raw("PUT", "/api/v1/preferences", []byte(body), "application/json")
		if c != want {
			t.Errorf("%s: %d, want %d", body, c, want)
		}
	}
	big := make([]byte, 0, 8<<10)
	big = append(big, `{"style":"`...)
	for len(big) < 8<<10 {
		big = append(big, 'a')
	}
	big = append(big, `"}`...)
	if c, _ := e.raw("PUT", "/api/v1/preferences", big, "application/json"); c != 413 && c != 400 {
		t.Errorf("8 KiB of preferences: %d", c)
	}
}

// A write merges into the kept preferences, and a registered theme or
// style kept while registered is neither erased by an unrelated change
// nor a bar to one while the installation is not registered. A stored
// name that no longer exists is pruned from the answer.
func TestPreferencesMergeAndLockedKept(t *testing.T) {
	e := newEnv(t, testBind, packUI)
	e.setup()
	uid, err := e.app.Store().UserID("admin")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.app.Store().SetPrefs(uid, `{"style":"retail","skin":"forest","lang":"ja"}`); err != nil {
		t.Fatal(err)
	}
	var prefs map[string]any
	if c := e.do("GET", "/api/v1/preferences", nil, &prefs); c != 200 || len(prefs) != 1 || prefs["lang"] != "ja" {
		t.Fatalf("deleted style and theme pruned: %d %v", c, prefs)
	}
	e.installLicense(license.File{MaxUsers: 100})
	if c := e.do("PUT", "/api/v1/preferences", map[string]string{"style": "datacenter", "skin": "ocean"}, nil); c != 200 {
		t.Fatalf("keep registered style and theme: %d", c)
	}
	if _, err := e.app.License().Remove(time.Now()); err != nil {
		t.Fatal(err)
	}
	e.app.LicenseChanged()
	prefs = nil
	_ = e.do("GET", "/api/v1/preferences", nil, &prefs)
	if prefs["style"] != "datacenter" {
		t.Fatalf("kept style in the answer: %v", prefs)
	}
	if _, ok := prefs["skin"]; ok {
		t.Fatalf("locked theme worn unregistered: %v", prefs)
	}
	if c := e.do("PUT", "/api/v1/preferences", map[string]string{"lang": "de"}, nil); c != 200 {
		t.Fatalf("unrelated change: %d", c)
	}
	if c := e.do("PUT", "/api/v1/preferences", map[string]string{"style": "datacenter", "skin": "ocean", "timezone": "Europe/Berlin"}, nil); c != 200 {
		t.Fatalf("repeating the kept locked values: %d", c)
	}
	if c := e.do("PUT", "/api/v1/preferences", map[string]string{"skin": "sandstone"}, nil); c != 402 {
		t.Fatalf("a different locked theme: %d", c)
	}
	if c := e.do("PUT", "/api/v1/preferences", map[string]string{"style": "plain"}, nil); c != 200 {
		t.Fatalf("a free style change: %d", c)
	}
	e.installLicense(license.File{MaxUsers: 100})
	prefs = nil
	_ = e.do("GET", "/api/v1/preferences", nil, &prefs)
	if prefs["skin"] != "ocean" || prefs["style"] != "plain" || prefs["lang"] != "de" || prefs["timezone"] != "Europe/Berlin" {
		t.Fatalf("preferences after registering again: %v", prefs)
	}
	if c := e.do("PUT", "/api/v1/preferences", map[string]string{"skin": ""}, nil); c != 200 {
		t.Fatalf("clear the theme: %d", c)
	}
	prefs = nil
	_ = e.do("GET", "/api/v1/preferences", nil, &prefs)
	if _, ok := prefs["skin"]; ok || prefs["style"] != "plain" {
		t.Fatalf("after clearing one key: %v", prefs)
	}
}
