package config

import (
	"slices"
	"strings"
	"testing"
)

// Importers before 3.10.2 wrote "this text may not appear" as
// `keyword=X absent=yes`: the text has to be there, and the word yes may
// not. The line is still what the file says, so it is not changed; it is
// named, with the line to write instead.
func TestAnInvertedKeywordOfAnOldImportIsNamed(t *testing.T) {
	for opts, want := range map[string]string{
		`keyword=fatal absent=yes`:          `absent="fatal"`,
		`keyword="out of order" absent=yes`: `absent="out of order"`,
		`keyword-regex="a|b" absent=yes`:    `absent=…`,
		`absent=fatal`:                      "",
		`absent=yes`:                        "",
		`keyword=ok absent=fatal`:           "",
		`keyword=ok`:                        "",
		`assert.1="not-contains fatal"`:     "",
		`keyword=welcome absent=yesterday`:  "",
	} {
		_, cfg, diags := load(t, "$FILE revision=2026010101\na IN HTTP https://h.example/ "+opts+"\nb IN HTTP https://ok.example/\n")
		msg := ""
		for _, d := range diags {
			if d.Code == "inverted_check" {
				msg = d.Msg
			}
			if d.Severity == SevError {
				t.Errorf("%s: %v", opts, d)
			}
		}
		if (msg != "") != (want != "") || !strings.Contains(msg, want) {
			t.Errorf("%s: warning %q, want one with %q", opts, msg, want)
		}
		if got := slices.Equal(cfg.InvertedChecks(), []string{"a"}); got != (want != "") {
			t.Errorf("%s: InvertedChecks = %v", opts, cfg.InvertedChecks())
		}
	}
}
