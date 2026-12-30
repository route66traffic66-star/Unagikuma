package web

import (
	"io/fs"
	"os/exec"
	"strings"
	"testing"
)

// runHelpers runs a check in Node with some functions of a view.
func runHelpers(t *testing.T, file, from, to, script string) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	ui, err := FS()
	if err != nil {
		t.Fatal(err)
	}
	b, err := fs.ReadFile(ui, file)
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	i := strings.Index(src, from)
	if i < 0 {
		t.Fatalf("%q is not in %s", from, file)
	}
	j := strings.Index(src[i:], to)
	if j < 0 {
		t.Fatalf("%q is not in %s", to, file)
	}
	cmd := exec.Command(node, "--input-type=module")
	cmd.Stdin = strings.NewReader("import assert from 'node:assert';\n" + src[i:i+j] + "\n" + script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// A group whose name has a space can be chosen in the monitor list and
// left again: its second word used to stay behind as a search of its own.
func TestSearchTermWithSpace(t *testing.T) {
	runHelpers(t, "js/views/monitors.js", "function splitStatus(", "// MonitorTabs", `
let q = withTerm('nginx', 'group', 'web servers');
assert.strictEqual(q, 'nginx group:"web servers"');
assert.strictEqual(searchTerm(q, 'group'), 'web servers');
assert.deepStrictEqual(searchTerms(q).map(bareTerm), ['nginx', 'group:web servers']);
q = withTerm(q, 'tag', 'db');
assert.strictEqual(withTerm(q, 'group', 'mail'), 'nginx tag:db group:mail');
assert.strictEqual(withTerm(q, 'group', ''), 'nginx tag:db');
assert.deepStrictEqual(splitStatus('status:critical ' + q), { status: 'critical', rest: q });
assert.deepStrictEqual(splitStatus('  a   b '), { status: '', rest: 'a b' });
assert.strictEqual(searchTerm('-group:x group:', 'group'), '');
assert.deepStrictEqual(searchTerms('5" disk'), ['5"', 'disk']);
`)
}

// The problems list goes on after its first 200 rows, and a machine two
// pages name is there once.
func TestProblemsGoOn(t *testing.T) {
	runHelpers(t, "js/views/problems.js", "export async function olderToo(", "export function Problems(", `
const pages = { 0: { items: [5, 4], machines: [{ id: 'a' }], next_cursor: 4 }, 4: { items: [3, 2], machines: [{ id: 'a' }, { id: 'b' }], next_cursor: 2 }, 2: { items: [1], machines: [], next_cursor: null } };
const asked = [];
const page = async (before) => { asked.push(before); return pages[before]; };
assert.deepStrictEqual(await olderToo(page, 1), pages[0]);
assert.deepStrictEqual(await olderToo(page, 2), { items: [5, 4, 3, 2], machines: [{ id: 'a' }, { id: 'b' }], next_cursor: 2 });
asked.length = 0;
assert.deepStrictEqual((await olderToo(page, 9)).items, [5, 4, 3, 2, 1]);
assert.deepStrictEqual(asked, [0, 4, 2]);
`)
}
