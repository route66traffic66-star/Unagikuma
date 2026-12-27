package server

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/githubflyideas/unagikuma/internal/i18n"
	"github.com/githubflyideas/unagikuma/internal/license"
)

// What the README, the manual and the registration page say is free is what
// the server grants without a licence: the numbers, and not the name and
// logo, which it refuses (TestBranding).
func TestTheFreeListIsWhatIsFree(t *testing.T) {
	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, free, _ := strings.Cut(string(readme), "**Free, supported by sponsorship.**")
	free, registered, ok := strings.Cut(free, "Ask the author for a registration code")
	registered, _, _ = strings.Cut(registered, "\n")
	if !ok || strings.Contains(free, "logo") || !strings.Contains(registered, "logo") {
		t.Errorf("README: free %q, registered %q", free, registered)
	}
	for _, want := range []string{fmt.Sprintf("%d administrator accounts", license.FreeUsers), fmt.Sprintf("%d monitors", license.FreeSingle),
		fmt.Sprintf("plus %d in each site", license.FreeSite), fmt.Sprintf("%d nodes in a cluster", license.FreeNodes)} {
		if !strings.Contains(free, want) {
			t.Errorf("README: %q is not in %q", want, free)
		}
	}
	for _, lang := range []string{"en", "zh"} {
		note := i18n.T(lang, "ui.reg.free_note")
		first, rest, _ := strings.Cut(strings.ReplaceAll(note, "。", ". "), ". ")
		if logo := map[string]string{"en": "logo", "zh": "标志"}[lang]; strings.Contains(first, logo) || !strings.Contains(rest, logo) {
			t.Errorf("%s registration page: %q", lang, note)
		}
	}
	manual, err := os.ReadFile("../../docs/manual.md")
	if err != nil {
		t.Fatal(err)
	}
	if want := map[int]string{3: "A fourth node is refused"}[license.FreeNodes]; want == "" || !strings.Contains(string(manual), want) {
		t.Errorf("the manual does not say which node is the first one refused (%d are free)", license.FreeNodes)
	}
}
