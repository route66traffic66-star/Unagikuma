package server

import (
	"encoding/json"
	"io/fs"
	"os/exec"
	"strings"
	"testing"

	"github.com/githubflyideas/unagikuma/web"
)

// The console says that an announcement takes Markdown and shows a
// preview; visitors of the public page saw the signs. What the server
// sends first and what the page's script makes of it are the same.
func TestNoticeMarkdown(t *testing.T) {
	texts := []string{
		"## What changes\nThe shop is **closed** from 22:00.\n- see [the plan](https://example.com/plan?a=1&b=2)\n* two\n\n> quoted *words* `x < y`",
		"plain line\nsecond line\n\nthird",
		"##　全角のスペース\n-　項目\n　\n終わり",
		`<script>alert(1)</script> <img src=x onerror=alert(1)> "quoted" & 'single'`,
		"[bad](javascript:alert(1)) [q](https://a.example/\"onmouseover=alert(1)) [e](https://a.example/*b*)",
		"a * b * c ** d\n#nohead\n#### four\n---\n1. one\r\nnext",
		"`code with **stars**` and ***both***",
	}
	want := []string{
		`<h2>What changes</h2><p>The shop is <strong>closed</strong> from 22:00.</p><ul><li>see <a href="https://example.com/plan?a=1&amp;b=2" target="_blank" rel="noopener">the plan</a></li><li>two</li></ul><blockquote>quoted <em>words</em> <code>x &lt; y</code></blockquote>`,
		`<p>plain line</p><p>second line</p><p>third</p>`,
		`<h2>全角のスペース</h2><ul><li>項目</li></ul><p>終わり</p>`,
		`<p>&lt;script&gt;alert(1)&lt;/script&gt; &lt;img src=x onerror=alert(1)&gt; &quot;quoted&quot; &amp; 'single'</p>`,
	}
	got := make([]string, len(texts))
	for i, s := range texts {
		got[i] = noticeHTML(s)
		if i < len(want) && got[i] != want[i] {
			t.Errorf("%q:\n got %s\nwant %s", s, got[i], want[i])
		}
	}
	if s := strings.ToLower(got[4]); strings.Contains(s, `href="javascript`) || strings.Contains(s, `"onmouseover`) {
		t.Errorf("not escaped: %s", got[4])
	}
	if !strings.Contains(got[6], `<code>code with **stars**</code>`) {
		t.Errorf("inline code was re-parsed: %s", got[6])
	}

	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	ui, err := web.FS()
	if err != nil {
		t.Fatal(err)
	}
	src, err := fs.ReadFile(ui, "js/notice-md.js")
	if err != nil {
		t.Fatal(err)
	}
	in, _ := json.Marshal(texts)
	cmd := exec.Command(node, "--input-type=module")
	cmd.Stdin = strings.NewReader(string(src) + "\nconsole.log(JSON.stringify(" + string(in) + ".map(markdownHTML)));\n")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var js []string
	if err := json.Unmarshal(out, &js); err != nil {
		t.Fatal(err)
	}
	for i := range texts {
		if js[i] != got[i] {
			t.Errorf("%q:\n script %s\n server %s", texts[i], js[i], got[i])
		}
	}
}
