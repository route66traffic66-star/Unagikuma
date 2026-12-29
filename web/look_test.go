package web

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/githubflyideas/unagikuma/internal/i18n"
)

// On a phone an address that names a settings tab opens that tab (the
// registration link in a banner is not dead), an expired session signs
// the page out as signing out does, and the pickers show the fallback
// as picked when a stored style or theme is gone.
func TestPhoneTabExpiryAndPickerFallback(t *testing.T) {
	settings := readUI(t, "js/views/settings.js")
	if !strings.Contains(settings, "const tabs = phone ? [wanted.includes(tab) ? tab : 'general'] : wanted;") {
		t.Error("a phone does not open the settings tab an address names")
	}
	app := readUI(t, "js/app.js")
	for _, want := range []string{
		"onUnauthorized(() => {\n      stopLive();\n      setCSRF('');\n      signedOut();",
		"e.code === 'setup_required' || e.status === 401) {\n        setCSRF('');\n        signedOut();",
	} {
		if !strings.Contains(app, want) {
			t.Errorf("app.js lacks %q", want)
		}
	}
	branding := readUI(t, "js/views/branding.js")
	for _, want := range []string{
		"const kept = brand.styles.some(s => s.id === saved) ? saved : (follow !== undefined ? '' : brand.style);",
		"const shown = prev || cur || { id: BRAND_THEME, mode: '' };",
	} {
		if !strings.Contains(branding, want) {
			t.Errorf("branding.js lacks %q", want)
		}
	}
	styles := readUI(t, "js/styles.js")
	for _, want := range []string{
		"await put('/preferences', { style: id || '' });",
		"await put('/preferences', { skin: applied });",
	} {
		if !strings.Contains(styles, want) {
			t.Errorf("styles.js lacks %q: a preference change must send one key for the server to merge", want)
		}
	}
	// The tab a phone is sent to is named in every language.
	langs := i18n.Langs()
	if len(langs) != 16 {
		t.Fatalf("%d languages, want 16", len(langs))
	}
	for _, lang := range langs {
		b, ok := i18n.Catalog(lang.Code)
		if !ok {
			t.Fatalf("no catalog for %s", lang.Code)
		}
		var cat map[string]string
		if err := json.Unmarshal(b, &cat); err != nil {
			t.Fatal(err)
		}
		if cat["ui.set.tab.registration"] == "" {
			t.Errorf("%s has no registration tab name", lang.Code)
		}
	}
}

// What fails comes first on a phone even when a gateway is pending or
// the sites disagree about it, a cached removed style (retail) is
// pruned instead of worn or listed, and signing out leaves no account
// look behind.
func TestFailingFirstAndCachedLookPruned(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	// Copy ui/ to a temp dir so package.json can mark the scripts as ESM
	// without embedding it in the binary.
	tmp := t.TempDir()
	if err := os.CopyFS(tmp, os.DirFS("ui")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "package.json"), []byte(`{"type":"module"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	script := `
const store = () => { const m = new Map(); return {
  getItem: (k) => m.has(k) ? m.get(k) : null,
  setItem: (k, v) => m.set(k, String(v)),
  removeItem: (k) => m.delete(k), _m: m }; };
globalThis.localStorage = store();
globalThis.sessionStorage = store();
const el = () => ({ dataset: {}, style: { setProperty() {}, removeProperty() {} },
  setAttribute(k, v) { this[k] = v; }, getAttribute(k) { return this[k] || null; }, remove() {} });
globalThis.document = { documentElement: el(), getElementById: () => null,
  createElement: el, head: { appendChild() {} }, querySelector: () => null };
const assert = (ok, msg) => { if (!ok) throw new Error(msg); };
const { pathToFileURL } = await import('node:url');
const url = (p) => pathToFileURL(p).href;
const mon = await import(url(process.argv[1]));
const names = (rows) => mon.failingFirst(rows).map(r => r.name).join(',');
const row = (name, status, obs) => ({ name, status, observations: obs });
assert(names([row('gw1','ok'), row('gw2','pending'), row('web','critical'), row('db','ok')]) === 'web,gw1,gw2,db', 'pending gateway blocks');
assert(names([row('gw1','degraded'), row('gw2','ok'), row('web','critical')]) === 'gw1,web,gw2', 'ok gateway block');
const disagree = { rows: [{ status: 'up' }, { status: 'down' }] };
assert(names([row('gw1','ok',disagree), row('gw2','ok'), row('web','unknown')]) === 'gw1,web,gw2', 'disagreeing gateway blocks');
assert(names([row('a','ok'), row('b','paused')]) === 'a,b', 'nothing failing keeps the order');

const st = await import(url(process.argv[2]));
localStorage.setItem('unagikuma.style', 'retail');
localStorage.setItem('unagikuma.chrome', 'top');
st.applyCachedStyle();
assert(localStorage.getItem('unagikuma.style') === '', 'cached retail not pruned');
assert(localStorage.getItem('unagikuma.chrome') === '', 'cached retail chrome not pruned');
assert(!st.brand.styles.some(s => s.id === 'retail'), 'retail listed');
sessionStorage.setItem('unagikuma.preview.style', 'retail');
assert(st.previewStyle() === '', 'previewed retail not pruned');
st.setPreviewTheme('forest.dark');
assert(st.previewTheme() === '', 'previewed removed theme not pruned');
localStorage.setItem('unagikuma.theme.install', 'forest.dark');
localStorage.setItem('unagikuma.skin', 'forest');
st.applyCachedSkin();
assert(localStorage.getItem('unagikuma.theme.install') === '', 'cached removed install theme not pruned');
assert(localStorage.getItem('unagikuma.skin') === '', 'cached removed skin not pruned');
localStorage.setItem('unagikuma.style', 'noc');
st.applyCachedStyle();
globalThis.fetch = async () => ({ ok: true, status: 200,
  headers: { get: () => 'application/json' },
  json: async () => ({ name: 'Unagikuma', style: 'classic', theme: '', themes_allowed: false, rev: 'x',
    styles: [{ id: 'classic', allowed: true }, { id: 'noc', allowed: false }] }) });
await st.loadBrand();
assert(localStorage.getItem('unagikuma.style') === 'classic', 'locked cached style kept: ' + localStorage.getItem('unagikuma.style'));
assert(document.documentElement.dataset.style === 'classic', 'locked cached style worn');
st.applySkin('ocean');
st.setPreviewStyle('noc');
st.signedOut();
assert(st.previewStyle() === '' && st.currentSkin() === '', 'signed out look kept');
assert(localStorage.getItem('unagikuma.skin') === '', 'signed out skin cache kept');
assert(document.documentElement.dataset.style === 'classic', 'signed out style kept');
// Previewing a locked style does not keep it in the cache a later tab
// would wear before the server answers.
localStorage.setItem('unagikuma.style', 'noc');
sessionStorage.setItem('unagikuma.preview.style', 'noc');
await st.loadBrand();
assert(localStorage.getItem('unagikuma.style') === '', 'previewed locked style kept in cache: ' + localStorage.getItem('unagikuma.style'));
assert(st.previewStyle() === 'noc' && document.documentElement.dataset.style === 'noc', 'locked style preview stopped');
st.setPreviewStyle('');
// A brand answer that says registered themes may not be kept here
// takes a locked account theme off, cache included.
st.applySkin('ocean');
await st.loadBrand();
assert(st.currentSkin() === '', 'locked skin kept after brand load: ' + st.currentSkin());
assert(localStorage.getItem('unagikuma.skin') === '', 'locked skin cache kept after brand load');
// A refused preference write leaves the theme that was kept, not the
// one that was refused, worn or cached.
st.applySkin('country');
globalThis.fetch = async () => ({ ok: false, status: 402,
  headers: { get: () => 'application/json' },
  json: async () => ({ code: 'registration_required', message: 'no' }) });
let refused = false;
try { await st.setMySkin('ocean'); } catch { refused = true; }
assert(refused, 'refused skin write did not fail');
assert(st.currentSkin() === 'country', 'refused skin worn: ' + st.currentSkin());
assert(localStorage.getItem('unagikuma.skin') === 'country', 'refused skin cached');
// Preferences that cannot be read wear the installation look, as a
// style that cannot be read already does.
globalThis.fetch = async () => ({ ok: false, status: 500,
  headers: { get: () => 'application/json' },
  json: async () => ({ code: 'internal', message: 'no' }) });
await st.loadMyStyle();
assert(st.currentSkin() === '' && localStorage.getItem('unagikuma.skin') === '', 'unreadable preferences kept the skin');
console.log('ok');
`
	cmd := exec.Command(node, "--input-type=module", "-e", script,
		filepath.Join(tmp, "js", "views", "monitors.js"), filepath.Join(tmp, "js", "styles.js"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	if strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("node said %q", out)
	}
}
