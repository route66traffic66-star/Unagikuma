package probe

import (
	"encoding/binary"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
)

type rr struct {
	typ  uint16
	data []byte
}

func wireName(name string) []byte { b, _ := encodeName(name); return b }

// dnsAnswer replies to req with some records of the name asked for.
func dnsAnswer(req []byte, cut bool, rrs ...rr) []byte {
	resp := append([]byte(nil), req...)
	resp[2] |= 0x80
	if cut {
		resp[2] |= 0x02
	}
	binary.BigEndian.PutUint16(resp[6:], uint16(len(rrs)))
	for _, r := range rrs {
		resp = append(resp, 0xC0, 12)
		resp = binary.BigEndian.AppendUint16(resp, r.typ)
		resp = append(resp, 0, 1, 0, 0, 0, 60)
		resp = binary.BigEndian.AppendUint16(resp, uint16(len(r.data)))
		resp = append(resp, r.data...)
	}
	return resp
}

func TestDNSRecordsAreRead(t *testing.T) {
	srv := append([]byte{0, 10, 0, 20, 0x13, 0xC4}, wireName("sip1.lab.test")...)
	caa := append([]byte{0, 5}, "issueletsencrypt.org"...)
	six := net.ParseIP("2001:db8::1").To16()
	// www is an alias of a: the answer holds both.
	alias := func(req []byte) []byte {
		a := wireName("a.lab.test")
		resp := dnsAnswer(req, false, rr{5, a})
		resp[7] = 2
		resp = append(resp, a...)
		return append(resp, 0, 1, 0, 1, 0, 0, 0, 60, 0, 4, 10, 0, 0, 1)
	}
	for _, c := range []struct {
		reply  func(req []byte) []byte
		opts   map[string]string
		ok     bool
		detail string
	}{
		{func(q []byte) []byte { return dnsAnswer(q, false, rr{33, srv}) }, map[string]string{"qtype": "SRV", "expect": "5060 sip1.lab.test"}, true, "10 20 5060 sip1.lab.test."},
		{func(q []byte) []byte { return dnsAnswer(q, false, rr{33, srv[:5]}) }, map[string]string{"qtype": "SRV"}, true, "00 0a"}, // malformed: as bytes
		{func(q []byte) []byte { return dnsAnswer(q, false, rr{257, caa}) }, map[string]string{"qtype": "CAA", "expect": "letsencrypt.org"}, true, `0 issue "letsencrypt.org"`},
		{func(q []byte) []byte { return dnsAnswer(q, false, rr{257, []byte{0, 9, 'x'}}) }, map[string]string{"qtype": "CAA"}, true, "00 09"},
		{func(q []byte) []byte { return dnsAnswer(q, false, rr{28, six}) }, map[string]string{"qtype": "AAAA", "expect-all": "2001:DB8:0:0::1"}, true, ""},
		{func(q []byte) []byte { return dnsAnswer(q, false, rr{28, six}) }, map[string]string{"qtype": "AAAA", "expect-all": "2001:db8::1, 2001:db8::2"}, false, "expected exactly"},
		{alias, map[string]string{"expect-all": "10.0.0.1"}, true, ""},
		{alias, map[string]string{"expect-all": "a.lab.test, 10.0.0.1"}, true, ""}, // written for the way it was
		{alias, map[string]string{"expect": "a.lab.test"}, true, ""},
		{alias, map[string]string{"expect-all": "10.0.0.2"}, false, "answers 10.0.0.1, expected exactly 10.0.0.2"},
	} {
		c.opts["query"] = "www.lab.test"
		r := run(t, udpSpec(udpServer(t, c.reply), "dns", c.opts))
		if (r.Vote == VoteOK) != c.ok || !strings.Contains(r.Detail, c.detail) {
			t.Errorf("%v: %v %s", c.opts, r.Vote, r.Detail)
		}
	}
}

// An answer too long for a datagram is asked for again over TCP, as every
// resolver does.
func TestDNSLongAnswerOverTCP(t *testing.T) {
	long := rr{16, append([]byte{200}, strings.Repeat("k", 200)...)}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	pc, err := net.ListenPacket("udp", l.Addr().String())
	if err != nil {
		t.Skip("the UDP port is taken")
	}
	t.Cleanup(func() { pc.Close(); l.Close() })
	var partly atomic.Pointer[[]rr]
	partly.Store(&[]rr{})
	go func() {
		buf := make([]byte, 600)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			pc.WriteTo(dnsAnswer(buf[:n], true, *partly.Load()...), from)
		}
	}()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				var n [2]byte
				if _, err := io.ReadFull(c, n[:]); err != nil {
					return
				}
				req := make([]byte, binary.BigEndian.Uint16(n[:]))
				if _, err := io.ReadFull(c, req); err != nil {
					return
				}
				resp := dnsAnswer(req, false, long, long, long, rr{16, []byte("\x06v=spf1")})
				c.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(resp))), resp...))
			}()
		}
	}()
	opts := func() map[string]string {
		return map[string]string{"query": "big.lab.test", "qtype": "TXT", "expect": "v=spf1"}
	}
	r := run(t, udpSpec(l.Addr().String(), "dns", opts()))
	want(t, r, VoteOK, ReasonOK)
	if r.Metrics["dns.answers"] != 4 {
		t.Errorf("%v answers", r.Metrics["dns.answers"])
	}
	// With TCP closed off, what came counts, and the reason says so.
	l.Close()
	r = run(t, udpSpec(pc.LocalAddr().String(), "dns", opts()))
	want(t, r, VoteFail, ReasonAssertFailed)
	if !strings.Contains(r.Detail, "over TCP failed") {
		t.Errorf("detail %q", r.Detail)
	}
	partly.Store(&[]rr{{16, []byte("\x06v=spf1")}})
	r = run(t, udpSpec(pc.LocalAddr().String(), "dns", opts()))
	want(t, r, VoteOK, ReasonOK)
	// The question whether the server is alive needs no whole answer.
	r = run(t, udpSpec(pc.LocalAddr().String(), "dns", nil))
	want(t, r, VoteOK, ReasonOK)
	if strings.Contains(r.Detail, "TCP") {
		t.Errorf("detail %q", r.Detail)
	}
}
