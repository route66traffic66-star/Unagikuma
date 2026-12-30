package server

import "testing"

// Without a public address the confirmation mail held a link nobody could
// open. Visitors are not offered the subscription until there is one, and
// the address is not taken from the request.
func TestSubscribeNeedsPublicAddress(t *testing.T) {
	e := newEnv(t, testBind+`mailer IN CHANNEL email host=127.0.0.1 port=1 tls=none from=a@example.com to=b@example.com
pub IN STATUSPAGE "Shop" select="group:public" subscribe=mailer
own IN STATUSPAGE "Own name" select="group:public" subscribe=mailer domain=status.example.com
`, nil)
	e.setup()
	offered := func(page string) bool {
		t.Helper()
		var p struct{ Subscribe bool }
		if code := e.do("GET", "/api/v1/status/"+page, nil, &p); code != 200 {
			t.Fatalf("%s: %d", page, code)
		}
		return p.Subscribe
	}
	ask := func(page string) int {
		return e.do("POST", "/api/v1/status/"+page+"/subscribe", map[string]any{"email": "ann@example.com"}, nil)
	}
	if offered("pub") || ask("pub") != 404 {
		t.Error("offered without an address")
	}
	if !offered("own") || ask("own") != 200 {
		t.Error("a page with its own name does not take subscriptions")
	}
	if code := e.do("PUT", "/api/v1/settings", map[string]any{"base_url": "https://monitor.example.com"}, nil); code != 200 {
		t.Fatalf("settings: %d", code)
	}
	if code := ask("pub"); code != 200 {
		t.Errorf("with a public address: %d", code)
	}
}
