package server

import (
	"fmt"
	"testing"
)

// q= takes a value with a space in double quotes, as the monitor list
// writes it.
func TestQueryQuotedValue(t *testing.T) {
	for in, want := range map[string]string{
		`group:"Web servers" nginx`: `[{group web servers false} { nginx false}]`,
		`-group:"web servers"`:      `[{group web servers true}]`,
		`"web shop"`:                `[{ web shop false}]`,
		`5" disk`:                   `[{ 5" false} { disk false}]`,
		`""`:                        `[]`,
	} {
		if got := fmt.Sprint(parseQuery(in)); got != want {
			t.Errorf("%q: %s, want %s", in, got, want)
		}
	}
	q := parseQuery(`group:"web servers"`)
	if !q.match(rowJSON{Group: "Web servers"}) || q.match(rowJSON{Group: "Mail"}) {
		t.Error("the quoted group does not match its monitors")
	}
}
