package notify

import "testing"

// A ServerChan key names the host its message goes to (<uid>.max.ft07.com,
// <uid>.push.ft07.com): a uid that is more than letters and digits could
// name any host, this machine included.
func TestServerChanKeyCannotChooseTheHost(t *testing.T) {
	f := funcs["serverchanURL"].(func(string) (string, error))
	for _, bad := range []string{
		"scx-evil.example.com#@x-rest", "scx-127.0.0.1:8080/internal?-rest", "scx-a.b-rest", "scx-a@b-rest", "scx--rest",
		"sctp1.evil.example.com#t-rest",
	} {
		if u, err := f(bad); err == nil {
			t.Errorf("%q goes to %q", bad, u)
		}
	}
	for key, want := range map[string]string{
		"scx-12345-abcdef": "https://12345.max.ft07.com/scx-12345-abcdef.send",
		"sctp123tabcdef":   "https://123.push.ft07.com/send/sctp123tabcdef.send",
		"SCTabc":           "https://sctapi.ftqq.com/SCTabc.send",
	} {
		if u, err := f(key); err != nil || u != want {
			t.Errorf("%q: %q %v, want %q", key, u, err, want)
		}
	}
}
