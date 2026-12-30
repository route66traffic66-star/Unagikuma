package probe

import (
	"strings"
	"testing"
)

// serveV1 is the agent as version 1 has it: no 64-bit counters, and a
// request that asks for one value it lacks is refused as a whole, with that
// value's place in the list.
func (a *mibAgent) serveV1(t *testing.T) string {
	return udpServer(t, func(req []byte) []byte {
		msg, _, _ := berRead(req)
		parts, err := berChildren(msg.body, 4)
		if err != nil || berInt64(parts[0].body) != 0 {
			return nil
		}
		reply := a.answer(parts[2].tag, parts[2])
		pdu, _, _ := berRead(reply)
		f, _ := berChildren(pdu.body, 4)
		vbs, _ := berChildren(f[3].body, 64)
		for i, vb := range vbs {
			if pair, _ := berChildren(vb.body, 2); pair[1].tag == 0x46 || pair[1].tag&0x80 != 0 {
				asked, _ := berChildren(parts[2].body, 4)
				reply = tlv(snmpResponse, tlv(berInt, f[0].body), berInteger(2), berInteger(int64(i+1)), tlv(berSeq, asked[3].body))
				break
			}
		}
		return tlv(berSeq, tlv(berInt, parts[0].body), tlv(berOctets, parts[1].body), reply)
	})
}

func TestSNMPVersion1Port(t *testing.T) {
	mib := switchMIB()
	mib[oidIfInOctets+".2"], mib[oidIfOutOctets+".2"] = tlv(0x41, []byte{1, 0}), tlv(0x41, []byte{2, 0})
	a := &mibAgent{mib: mib, community: "ro"}
	port := func(extra ...string) map[string]string {
		o := map[string]string{"community": "ro", "version": "1", "port": "Gi0/2"}
		for i := 0; i < len(extra); i += 2 {
			o[extra[i]] = extra[i+1]
		}
		return o
	}
	r := run(t, udpSpec(a.serveV1(t), "snmp", port()))
	want(t, r, VoteOK, ReasonOK)
	if r.Metrics["if.in_octets"] != 256 || r.Metrics["if.out_octets"] != 512 || r.Metrics["if.speed_bps"] != 1e9 {
		t.Errorf("metrics %v", r.Metrics)
	}
	want(t, run(t, udpSpec(a.serveV1(t), "snmp", port("if-index", "2"))), VoteOK, ReasonOK)
	want(t, run(t, udpSpec(a.serveV1(t), "snmp", port("port", "GigabitEthernet0/1"))), VoteFail, ReasonAssertFailed)
	r = run(t, udpSpec(a.serveV1(t), "snmp", port("port", "Te9/9")))
	if r.Vote != VoteFail || !strings.Contains(r.Detail, "no port named") {
		t.Errorf("a port that is not there: %+v", r)
	}
	// A device with nothing but the oldest table.
	a.mu.Lock()
	for oid := range mib {
		if strings.HasPrefix(oid, "1.3.6.1.2.1.31.") || strings.HasPrefix(oid, "1.3.6.1.2.1.99.") || strings.HasPrefix(oid, "1.3.6.1.2.1.47.") {
			delete(mib, oid)
		}
	}
	mib[oidIfSpeed+".2"] = tlv(0x42, []byte{0x05, 0xF5, 0xE1, 0x00})
	a.mu.Unlock()
	r = run(t, udpSpec(a.serveV1(t), "snmp", port("port", "GigabitEthernet0/2")))
	want(t, r, VoteOK, ReasonOK)
	if r.Metrics["if.in_octets"] != 256 || r.Metrics["if.speed_bps"] != 1e8 {
		t.Errorf("metrics %v", r.Metrics)
	}
	// Other refusals stay refusals.
	r = run(t, udpSpec(a.serveV1(t), "snmp", map[string]string{"community": "ro", "version": "1", "oid": "1.3.6.1.4.1.9999.1.0", "expect": "x"}))
	want(t, r, VoteFail, ReasonAssertFailed)
}
