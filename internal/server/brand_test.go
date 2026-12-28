package server

import (
	"bytes"
	"github.com/githubflyideas/unagikuma/internal/license"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

func pngOf(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(1, 1, color.RGBA{200, 10, 10, 255})
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// raw sends a body as it is and returns the status and reply.
func (e *env) raw(method, path string, body []byte, ctype string) (int, []byte) {
	e.t.Helper()
	req, _ := http.NewRequest(method, e.ts.URL+path, bytes.NewReader(body))
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	if e.csrf != "" {
		req.Header.Set("X-Unagikuma-CSRF", e.csrf)
	}
	resp, err := e.c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, data
}

var brandUI = fstest.MapFS{
	"index.html":                {Data: []byte("<html></html>")},
	"logo.png":                  {Data: []byte("product logo")},
	"favicon.png":               {Data: []byte("product icon")},
	"styles/plain/theme.json":   {Data: []byte(`{"id": "plain", "order": 1, "chrome": "top", "names": {"en": "Plain"}}`)},
	"styles/plain/style.css":    {Data: []byte(":root[data-style=plain] {}")},
	"styles/harbour/theme.json": {Data: []byte(`{"id": "harbour", "order": 2}`)},
	"styles/harbour/style.css":  {Data: []byte(":root[data-style=harbour] {}")},
}

// Branding is registered-only (the Buy me a coffee page): an
// unregistered installation is refused the name and images, and the
// product's own show. The fixture's styles are free.
func TestBranding(t *testing.T) {
	e := newEnv(t, testBind, brandUI)
	e.setup()

	var pub struct {
		Name   string
		Style  string
		Styles []struct{ ID string }
	}
	if c := e.do("GET", "/api/v1/brand", nil, &pub); c != 200 || pub.Name != "Unagikuma" || pub.Style != "classic" || len(pub.Styles) != 3 {
		t.Fatalf("public: %d %+v", c, pub)
	}

	// Unregistered: branding is refused and nothing shows.
	if c := e.do("PUT", "/api/v1/branding", map[string]string{"name": "Harbour Ops"}, nil); c != 402 {
		t.Fatalf("name unregistered: %d", c)
	}
	var bg struct {
		Name    string
		Logo    bool
		Allowed bool
		Style   string
	}
	if c := e.do("GET", "/api/v1/branding", nil, &bg); c != 200 || bg.Name != "" || bg.Allowed {
		t.Fatalf("branding unregistered: %d %+v", c, bg)
	}
	logo := pngOf(t, 64, 64)
	if c, b := e.raw("PUT", "/api/v1/branding/logo", logo, "image/png"); c != 402 {
		t.Fatalf("logo unregistered: %d %s", c, b)
	}
	if c, b := e.raw("GET", "/logo.png", nil, ""); c != 200 || string(b) != "product logo" {
		t.Fatalf("logo shown unregistered: %d %q", c, b)
	}
	_ = e.do("GET", "/api/v1/brand", nil, &pub)
	if pub.Name != "Unagikuma" {
		t.Fatalf("name shown unregistered: %q", pub.Name)
	}
	// Clearing stays possible unregistered.
	if c := e.do("PUT", "/api/v1/branding", map[string]string{"name": ""}, nil); c != 200 {
		t.Fatalf("clear name: %d", c)
	}
	if c, _ := e.raw("DELETE", "/api/v1/branding/logo", nil, ""); c != 204 {
		t.Fatalf("remove unregistered: %d", c)
	}
	for _, id := range []string{"plain", "harbour"} {
		if c, _ := e.raw("GET", "/styles/"+id+"/style.css", nil, ""); c != 200 {
			t.Fatalf("style %s unregistered: %d", id, c)
		}
	}
	if c := e.do("PUT", "/api/v1/branding", map[string]string{"style": "harbour"}, nil); c != 200 {
		t.Fatalf("style as default, unregistered: %d", c)
	}
	if c := e.do("PUT", "/api/v1/branding", map[string]string{"style": "nope"}, nil); c != 400 {
		t.Fatalf("unknown style: %d", c)
	}

	e.register()
	// Registered: branding still works.
	if c := e.do("GET", "/api/v1/branding", nil, &bg); c != 200 || bg.Name != "" || bg.Logo || !bg.Allowed {
		t.Fatalf("registered, before any write: %d %+v", c, bg)
	}
	if c, b := e.raw("GET", "/logo.png", nil, ""); c != 200 || string(b) != "product logo" {
		t.Fatalf("logo after registering, before any write: %d %q", c, b)
	}

	// Registered: the writes go through and show.
	if c := e.do("PUT", "/api/v1/branding", map[string]string{"name": "Harbour Ops"}, nil); c != 200 {
		t.Fatalf("name: %d", c)
	}
	if c := e.do("PUT", "/api/v1/branding", map[string]string{"name": "<b>x</b>"}, nil); c != 400 {
		t.Fatalf("markup in the name: %d", c)
	}
	if c, b := e.raw("PUT", "/api/v1/branding/logo", logo, "image/png"); c != 200 {
		t.Fatalf("logo: %d %s", c, b)
	}
	if c, _ := e.raw("PUT", "/api/v1/branding/logo", []byte(`<svg onload="alert(1)"/>`), "image/svg+xml"); c != 400 {
		t.Fatalf("svg: %d", c)
	}
	if c, _ := e.raw("PUT", "/api/v1/branding/icon", pngOf(t, 4, 4), "image/png"); c != 400 {
		t.Fatalf("tiny icon: %d", c)
	}
	if c, b := e.raw("GET", "/logo.png", nil, ""); c != 200 || !bytes.Equal(b, logo) {
		t.Fatalf("logo after registering: %d", c)
	}
	if c, b := e.raw("GET", "/api/v1/branding/logo/preview", nil, ""); c != 200 || !bytes.Equal(b, logo) {
		t.Fatalf("preview: %d", c)
	}
	_ = e.do("GET", "/api/v1/brand", nil, &pub)
	if pub.Name != "Harbour Ops" {
		t.Fatalf("after registering: %+v", pub)
	}
	if c := e.do("PUT", "/api/v1/branding", map[string]string{"style": "harbour"}, nil); c != 200 {
		t.Fatalf("default style: %d", c)
	}
	if c, _ := e.raw("GET", "/styles/harbour/style.css", nil, ""); c != 200 {
		t.Fatalf("registered style: %d", c)
	}
	if name := e.app.BrandName(); name != "Harbour Ops" {
		t.Fatalf("notification name: %q", name)
	}
	if c, _ := e.raw("DELETE", "/api/v1/branding/logo", nil, ""); c != 204 {
		t.Fatalf("remove: %d", c)
	}
	if _, b := e.raw("GET", "/logo.png", nil, ""); !strings.Contains(string(b), "product logo") {
		t.Fatalf("logo after removing: %q", b)
	}
}

var finalUI = fstest.MapFS{
	"index.html":                   {Data: []byte("<html></html>")},
	"logo.png":                     {Data: []byte("product logo")},
	"favicon.png":                  {Data: []byte("product icon")},
	"status.html":                  {Data: []byte("<!doctype html>\n<html lang=\"en\">\n<head><title>Status</title>\n<link rel=\"stylesheet\" href=\"/app.css\">\n</head>\n<body class=\"public\">\n<div id=\"app\"><div class=\"boot\"></div></div>\n</body>\n</html>")},
	"wall.html":                    {Data: []byte("<html lang=\"en\" data-theme=\"ink\">\n<head>\n<link rel=\"stylesheet\" href=\"/app.css\">\n</head>\n<body class=\"wallpage\"></body>\n</html>")},
	"styles/datacenter/theme.json": {Data: []byte(`{"id": "datacenter", "registered": true}`)},
	"styles/datacenter/style.css":  {Data: []byte(":root[data-style=datacenter] {}")},
}

// A stored style that is not shipped any more — an installation or an
// account still set to a style from an older release — falls back to
// classic everywhere: the brand answer, the public status page and the
// styled shells carry no trace of it, its sheet is not served, and
// setting it as the default is the unknown-style error.
func TestDeletedStyleFallsBack(t *testing.T) {
	e := newEnv(t, testBind, finalUI)
	e.setup()

	if err := e.app.Store().SetSetting(styleDefaultKey, "sakura"); err != nil {
		t.Fatal(err)
	}
	var pub struct {
		Style  string
		Styles []struct {
			ID      string
			Allowed bool
		}
	}
	if c := e.do("GET", "/api/v1/brand", nil, &pub); c != 200 || pub.Style != "classic" || len(pub.Styles) != 2 {
		t.Fatalf("public with a deleted default: %d %+v", c, pub)
	}
	for _, st := range pub.Styles {
		if st.ID == "sakura" {
			t.Fatalf("deleted style still listed: %+v", pub.Styles)
		}
	}
	if c, b := e.raw("GET", "/status/main", nil, ""); c != 200 || strings.Contains(string(b), "sakura") {
		t.Fatalf("status page with a deleted default: %d %s", c, b)
	}
	if c, b := e.raw("GET", "/wall", nil, ""); c != 200 || strings.Contains(string(b), "sakura") {
		t.Fatalf("wall with a deleted default: %d %s", c, b)
	}
	var er struct{ Code string }
	if c := e.do("PUT", "/api/v1/branding", map[string]string{"style": "sakura"}, &er); c != 400 || er.Code != CodeInvalid {
		t.Fatalf("deleted style as default: %d %+v", c, er)
	}
	if c, _ := e.raw("GET", "/styles/sakura/style.css", nil, ""); c != 404 {
		t.Fatalf("deleted sheet: %d", c)
	}
	// Writing a deleted style for an account is refused, and a stored
	// choice of one is pruned from the answer, so the console falls
	// back to classic (styles.js currentStyle).
	if c := e.do("PUT", "/api/v1/preferences", map[string]string{"style": "sakura"}, nil); c != 400 {
		t.Fatalf("deleted style for an account: %d", c)
	}
	uid, err := e.app.Store().UserID("admin")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.app.Store().SetPrefs(uid, `{"style":"sakura","lang":"ja"}`); err != nil {
		t.Fatal(err)
	}
	var prefs map[string]any
	if c := e.do("GET", "/api/v1/preferences", nil, &prefs); c != 200 || prefs["lang"] != "ja" {
		t.Fatalf("account choice read back: %d %v", c, prefs)
	}
	if _, ok := prefs["style"]; ok {
		t.Fatalf("deleted style still in the answer: %v", prefs)
	}
}

var packUI = fstest.MapFS{
	"index.html":                   {Data: []byte("<html></html>")},
	"logo.png":                     {Data: []byte("product logo")},
	"favicon.png":                  {Data: []byte("product icon")},
	"wall.html":                    {Data: []byte("<html lang=\"en\" data-theme=\"ink\">\n<head>\n<link rel=\"stylesheet\" href=\"/app.css\">\n</head>\n<body class=\"wallpage\"></body>\n</html>")},
	"styles/plain/theme.json":      {Data: []byte(`{"id": "plain"}`)},
	"styles/plain/style.css":       {Data: []byte(":root[data-style=plain] {}")},
	"styles/datacenter/theme.json": {Data: []byte(`{"id": "datacenter", "registered": true}`)},
	"styles/datacenter/style.css":  {Data: []byte(":root[data-style=datacenter] {}")},
}

// The scenario styles are registered: an unregistered installation can
// look at one (its sheet is served, the console previews it for the
// session) but cannot keep it: not as the default, not for an account, and
// the status pages and shells never wear it. There is no trial. A
// registered installation keeps them. Free styles are unaffected.
func TestRegisteredStyles(t *testing.T) {
	e := newEnv(t, testBind, packUI)
	e.setup()

	var pub map[string]any
	if c := e.do("GET", "/api/v1/brand", nil, &pub); c != 200 {
		t.Fatalf("public: %d", c)
	}
	if _, ok := pub["style_trial"]; ok {
		t.Fatalf("there is no style trial any more: %v", pub)
	}
	allowed := map[string]bool{}
	for _, st := range pub["styles"].([]any) {
		m := st.(map[string]any)
		allowed[m["id"].(string)] = m["allowed"].(bool)
	}
	if !allowed["classic"] || !allowed["plain"] || allowed["datacenter"] {
		t.Fatalf("allowed before registering: %v", allowed)
	}
	// A preview needs the sheet.
	if c, _ := e.raw("GET", "/styles/datacenter/style.css", nil, ""); c != 200 {
		t.Fatalf("registered sheet for a preview: %d", c)
	}
	if c, _ := e.raw("GET", "/styles/plain/style.css", nil, ""); c != 200 {
		t.Fatalf("free sheet unregistered: %d", c)
	}
	// Keeping one is refused, as the default and for an account.
	var er struct{ Code string }
	if c := e.do("PUT", "/api/v1/branding", map[string]string{"style": "datacenter"}, &er); c != 402 || er.Code != CodeRegistration {
		t.Fatalf("registered style as default, unregistered: %d %+v", c, er)
	}
	if c := e.do("PUT", "/api/v1/preferences", map[string]string{"style": "datacenter"}, &er); c != 402 || er.Code != CodeRegistration {
		t.Fatalf("registered style for an account, unregistered: %d %+v", c, er)
	}
	if c := e.do("PUT", "/api/v1/preferences", map[string]string{"style": "plain"}, nil); c != 200 {
		t.Fatalf("free style for an account: %d", c)
	}
	if c := e.do("PUT", "/api/v1/branding", map[string]string{"style": "plain"}, nil); c != 200 {
		t.Fatalf("free style as default, unregistered: %d", c)
	}
	if c, b := e.raw("GET", "/wall", nil, ""); c != 200 || !strings.Contains(string(b), `data-style="plain"`) || !strings.Contains(string(b), "styles/plain/style.css") {
		t.Fatalf("wall shell with a free default: %d %s", c, b)
	}
	// A registered choice stored earlier (the installation was registered
	// once) is not worn by the status pages and shells now.
	if err := e.app.Store().SetSetting("ui.style", "datacenter"); err != nil {
		t.Fatal(err)
	}
	_ = e.do("GET", "/api/v1/brand", nil, &pub)
	if pub["style"] != "classic" {
		t.Fatalf("a stored registered default while unregistered: %v", pub["style"])
	}
	if c, b := e.raw("GET", "/wall", nil, ""); c != 200 || strings.Contains(string(b), "datacenter") {
		t.Fatalf("wall shell with a stored registered default: %d %s", c, b)
	}

	e.register()
	_ = e.do("GET", "/api/v1/brand", nil, &pub)
	allowed = map[string]bool{}
	for _, st := range pub["styles"].([]any) {
		m := st.(map[string]any)
		allowed[m["id"].(string)] = m["allowed"].(bool)
	}
	if !allowed["datacenter"] {
		t.Fatalf("allowed after registering: %v", allowed)
	}
	if c, _ := e.raw("GET", "/styles/datacenter/style.css", nil, ""); c != 200 {
		t.Fatalf("registered sheet registered: %d", c)
	}
	if c := e.do("PUT", "/api/v1/branding", map[string]string{"style": "datacenter"}, nil); c != 200 {
		t.Fatalf("registered style as default, registered: %d", c)
	}
	if c, b := e.raw("GET", "/wall", nil, ""); c != 200 || !strings.Contains(string(b), `data-style="datacenter"`) || !strings.Contains(string(b), "styles/datacenter/style.css") {
		t.Fatalf("wall shell with a registered default: %d %s", c, b)
	}
}

// The colour theme is free: an unregistered installation keeps one at
// once, the public brand carries it for the sign-in and status pages, and
// it can be cleared. (The name, logo, icon and footer stay registered-only;
// see TestBranding.)
func TestInstallationTheme(t *testing.T) {
	e := newEnv(t, testBind, packUI)
	e.setup()

	var pub map[string]any
	if c := e.do("GET", "/api/v1/brand", nil, &pub); c != 200 {
		t.Fatalf("public: %d", c)
	}
	if pub["theme"] != "" {
		t.Fatalf("a theme before any was picked: %v", pub["theme"])
	}
	// The colour theme is kept at once, for everyone (the public brand
	// carries it for the sign-in and status pages), and can be cleared.
	// Unregistered, the default green and its light and dark modes are
	// free, as are three of the seven themes; the other four are a
	// registration feature.
	for _, w := range []string{"brand", "brand.dark", "brand.light", "country", "perfume", "passion", "classic", "engineering.dark", "obsidian.light", ""} {
		var got map[string]any
		if c := e.do("PUT", "/api/v1/branding", map[string]string{"theme": w}, &got); c != 200 || got["theme"] != w {
			t.Fatalf("theme %q unregistered: %d %v", w, c, got)
		}
	}
	for _, w := range []string{"ocean", "sakura.dark", "solar.light"} {
		var er struct{ Code string }
		if c := e.do("PUT", "/api/v1/branding", map[string]string{"theme": w}, &er); c != 402 || er.Code != CodeRegistration {
			t.Fatalf("theme %s unregistered: %d %v", w, c, er)
		}
		if c := e.do("PUT", "/api/v1/preferences", map[string]string{"skin": w}, &er); c != 402 || er.Code != CodeRegistration {
			t.Fatalf("account theme %s unregistered: %d %v", w, c, er)
		}
	}
	if c := e.do("PUT", "/api/v1/preferences", map[string]string{"skin": "country"}, nil); c != 200 {
		t.Fatalf("account country palette unregistered: %d", c)
	}
	if c := e.do("PUT", "/api/v1/preferences", map[string]string{"skin": "brand.dark"}, nil); c != 200 {
		t.Fatalf("account default green dark: %d", c)
	}
	_ = e.do("PUT", "/api/v1/branding", map[string]string{"theme": "brand"}, nil)
	_ = e.do("GET", "/api/v1/brand", nil, &pub)
	if pub["theme"] != "brand" {
		t.Fatalf("public theme for the default green: %v", pub["theme"])
	}
	for _, bad := range []string{"Ocean", "ocean.blue", "ocean dark", "../x", "a-very-long-theme-name", "forest", "forest.dark", "matcha", "terminal"} {
		if c := e.do("PUT", "/api/v1/branding", map[string]string{"theme": bad}, nil); c != 400 {
			t.Fatalf("theme %q: %d", bad, c)
		}
	}
	// A removed theme's name is refused for an account too, registered
	// or not: it is not a registration feature, it does not exist.
	if c := e.do("PUT", "/api/v1/preferences", map[string]string{"skin": "forest"}, nil); c != 400 {
		t.Fatalf("account removed theme: %d", c)
	}
	if c := e.do("PUT", "/api/v1/branding", map[string]string{"theme": ""}, nil); c != 200 {
		t.Fatalf("clear the theme: %d", c)
	}
	_ = e.do("GET", "/api/v1/brand", nil, &pub)
	if pub["theme"] != "" {
		t.Fatalf("theme after clearing: %v", pub["theme"])
	}
	// The name is still a registration feature, and a refused name writes
	// no theme either.
	var er struct{ Code string }
	if c := e.do("PUT", "/api/v1/branding", map[string]string{"name": "X", "theme": "ocean"}, &er); c != 402 || er.Code != CodeRegistration {
		t.Fatalf("name unregistered: %d %+v", c, er)
	}
	_ = e.do("GET", "/api/v1/brand", nil, &pub)
	if pub["theme"] != "" {
		t.Fatalf("a refused write kept a theme: %v", pub["theme"])
	}
	e.installLicense(license.File{MaxUsers: 100})
	for _, w := range []string{"ocean", "sakura.dark", "solar.light"} {
		var got map[string]any
		if c := e.do("PUT", "/api/v1/branding", map[string]string{"theme": w}, &got); c != 200 || got["theme"] != w {
			t.Fatalf("theme %s registered: %d %v", w, c, got)
		}
		_ = e.do("GET", "/api/v1/brand", nil, &pub)
		if pub["theme"] != w {
			t.Fatalf("public theme after %s: %v", w, pub["theme"])
		}
	}
	// A theme kept while registered is not worn once the registration is
	// gone: the installation and the account fall back to the default green,
	// and the stored word comes back when the installation is registered again.
	if c := e.do("PUT", "/api/v1/branding", map[string]string{"theme": "ocean.dark"}, nil); c != 200 {
		t.Fatalf("installation theme registered: %d", c)
	}
	if c := e.do("PUT", "/api/v1/preferences", map[string]string{"skin": "sandstone"}, nil); c != 200 {
		t.Fatalf("account theme registered: %d", c)
	}
	if _, err := e.app.License().Remove(time.Now()); err != nil {
		t.Fatal(err)
	}
	e.app.LicenseChanged()
	_ = e.do("GET", "/api/v1/brand", nil, &pub)
	if pub["theme"] != "" || pub["themes_allowed"] != false {
		t.Fatalf("locked installation theme worn unregistered: %v %v", pub["theme"], pub["themes_allowed"])
	}
	var br map[string]any
	_ = e.do("GET", "/api/v1/branding", nil, &br)
	if br["theme"] != "" {
		t.Fatalf("locked installation theme in branding unregistered: %v", br["theme"])
	}
	var prefs map[string]any
	_ = e.do("GET", "/api/v1/preferences", nil, &prefs)
	if v, ok := prefs["skin"]; ok && v != "" {
		t.Fatalf("locked account theme worn unregistered: %v", v)
	}
	e.installLicense(license.File{MaxUsers: 100})
	_ = e.do("GET", "/api/v1/brand", nil, &pub)
	prefs = nil
	_ = e.do("GET", "/api/v1/preferences", nil, &prefs)
	if pub["theme"] != "ocean.dark" || prefs["skin"] != "sandstone" || pub["themes_allowed"] != true {
		t.Fatalf("themes after registering again: %v %v", pub["theme"], prefs["skin"])
	}
}

// A branding write that carries several values checks them all before
// it writes any: a refused name or theme leaves the style and the
// theme as they were.
func TestBrandingPutChecksAllBeforeWriting(t *testing.T) {
	e := newEnv(t, testBind, brandUI)
	e.setup()
	kept := func() (string, string, string) {
		var b struct{ Name, Style, Theme string }
		if c := e.do("GET", "/api/v1/branding", nil, &b); c != 200 {
			t.Fatalf("branding: %d", c)
		}
		return b.Name, b.Style, b.Theme
	}
	if c := e.do("PUT", "/api/v1/branding", map[string]string{"style": "harbour", "theme": "country", "name": "Harbour Ops"}, nil); c != 402 {
		t.Fatalf("locked name with a free style and theme: %d", c)
	}
	if n, st, th := kept(); n != "" || st != "classic" || th != "" {
		t.Fatalf("a refused write kept something: %q %q %q", n, st, th)
	}
	if c := e.do("PUT", "/api/v1/branding", map[string]string{"style": "harbour", "theme": "forest"}, nil); c != 400 {
		t.Fatalf("removed theme with a free style: %d", c)
	}
	if _, st, _ := kept(); st != "classic" {
		t.Fatalf("a refused write kept the style: %q", st)
	}
	e.register()
	if c := e.do("PUT", "/api/v1/branding", map[string]string{"style": "harbour", "theme": "ocean", "name": "<b>x</b>"}, nil); c != 400 {
		t.Fatalf("markup name with a style and theme: %d", c)
	}
	if n, st, th := kept(); n != "" || st != "classic" || th != "" {
		t.Fatalf("a refused write kept something registered: %q %q %q", n, st, th)
	}
	if c := e.do("PUT", "/api/v1/branding", map[string]string{"style": "harbour", "theme": "ocean", "name": "Harbour Ops"}, nil); c != 200 {
		t.Fatalf("all three together: %d", c)
	}
	if n, st, th := kept(); n != "Harbour Ops" || st != "harbour" || th != "ocean" {
		t.Fatalf("kept: %q %q %q", n, st, th)
	}
}

// A branding write is one write: two at the same moment leave one of
// them whole, never a mix, and null is not a string the schema allows.
func TestBrandingConcurrentWholeAndNull(t *testing.T) {
	e := newEnv(t, testBind, brandUI)
	e.setup()
	e.register()
	for _, body := range []string{"null", `{"style":null}`, `{"theme":null}`, `{"name":null}`} {
		if c, _ := e.raw("PUT", "/api/v1/branding", []byte(body), "application/json"); c != 400 {
			t.Fatalf("branding %s: %d", body, c)
		}
	}
	bodies := []string{
		`{"style":"plain","theme":"country","name":"Alpha"}`,
		`{"style":"harbour","theme":"brand","name":"Beta"}`,
	}
	for round := 0; round < 50; round++ {
		start := make(chan struct{})
		codes := make(chan int, len(bodies))
		var wg sync.WaitGroup
		for _, body := range bodies {
			wg.Add(1)
			go func(body string) {
				defer wg.Done()
				<-start
				req, _ := http.NewRequest("PUT", e.ts.URL+"/api/v1/branding", bytes.NewReader([]byte(body)))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("X-Unagikuma-CSRF", e.csrf)
				resp, err := e.c.Do(req)
				if err != nil {
					codes <- 0
					return
				}
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				codes <- resp.StatusCode
			}(body)
		}
		close(start)
		wg.Wait()
		close(codes)
		for c := range codes {
			if c != 200 {
				t.Fatalf("round %d: concurrent branding: %d", round, c)
			}
		}
		var b struct{ Name, Style, Theme string }
		if c := e.do("GET", "/api/v1/branding", nil, &b); c != 200 {
			t.Fatalf("round %d: branding: %d", round, c)
		}
		alpha := b.Name == "Alpha" && b.Style == "plain" && b.Theme == "country"
		beta := b.Name == "Beta" && b.Style == "harbour" && b.Theme == "brand"
		if !alpha && !beta {
			t.Fatalf("round %d: a mix of two branding writes was kept: %+v", round, b)
		}
	}
}
