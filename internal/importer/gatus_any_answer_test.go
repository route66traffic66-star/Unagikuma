package importer

import (
	"strings"
	"testing"
)

// Gatus looks at the status only where a condition names it.
func TestGatusAnyAnswer(t *testing.T) {
	for _, c := range []struct{ url, conditions, want string }{
		{"https://a.example", `["[CONNECTED] == true"]`, "100-599"},
		{"https://a.example", `["[BODY] == pat(*ready*)"]`, "100-599"},
		{"https://a.example", `["[CONNECTED] == true", "[STATUS] == 200"]`, "200"},
		{"tcp://a.example:25", `["[CONNECTED] == true"]`, ""},
		{"icmp://a.example", `["[CONNECTED] == true"]`, ""},
	} {
		r, err := Gatus([]byte("endpoints:\n  - name: a\n    url: "+c.url+"\n    conditions: "+c.conditions+"\n"), nil, Options{})
		if err != nil {
			t.Fatal(err)
		}
		rec := recOf(r, "a")
		if rec == nil {
			t.Fatalf("%s %s is not imported: %+v", c.url, c.conditions, r.Items)
		}
		if got := optMap(rec.Opts)["expect"]; got != c.want {
			t.Errorf("%s %s: expect=%s, want %s", c.url, c.conditions, got, c.want)
		}
	}
}

// A list or a mapping in brackets may go on over several lines.
func TestYAMLFlowOverLines(t *testing.T) {
	root, err := boundedYAML([]byte(`a: [
  "one, [two",   # a note ]
  'it''s',

  {k: v,
   n: [1, 2]}
]
b:
  - {name: x,
     url: "https://a.example/#top"}
  - [p, q]
c: text
`))
	if err != nil {
		t.Fatal(err)
	}
	a := root.get("a")
	if len(a.items) != 3 || a.items[0].value != "one, [two" || a.items[1].value != "it's" || len(a.items[2].get("n").items) != 2 {
		t.Errorf("a: %+v", a)
	}
	b := root.get("b")
	if len(b.items) != 2 || b.items[0].get("url").value != "https://a.example/#top" || len(b.items[1].items) != 2 {
		t.Errorf("b: %+v", b)
	}
	if root.get("c").value != "text" {
		t.Errorf("c: %+v", root.get("c"))
	}
	for _, bad := range []string{"a: [1,\n 2\nb: 3\n", "a: {k: [1,\n 2}\n", "a: [\n", "a: [1,\n 2] 3\n"} {
		if _, err := boundedYAML([]byte(bad)); err == nil || !strings.Contains(err.Error(), "line 1") {
			t.Errorf("%q: %v", bad, err)
		}
	}
}
