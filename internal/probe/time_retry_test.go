package probe

import (
	"encoding/binary"
	"sync/atomic"
	"testing"
	"time"
)

// losing drops the first packet of every exchange, as when a device still
// has to be found on the network, and answers the later ones after late.
func losing(late time.Duration, handler func([]byte) []byte) func([]byte) []byte {
	var n atomic.Int32
	return func(req []byte) []byte {
		if n.Add(1)%2 == 1 {
			return nil
		}
		time.Sleep(late)
		return handler(req)
	}
}

// A clock that is right does not look wrong because a packet was lost.
func TestClockIsRightThoughAPacketWasLost(t *testing.T) {
	ntp := losing(0, func(req []byte) []byte {
		resp := make([]byte, 48)
		resp[0], resp[1] = 4<<3|4, 2
		copy(resp[24:32], req[40:48])
		binary.BigEndian.PutUint64(resp[32:], toNTP(time.Now()))
		binary.BigEndian.PutUint64(resp[40:], toNTP(time.Now()))
		return resp
	})
	sp := udpSpec(udpServer(t, ntp), "ntp", map[string]string{"max-offset": "100ms"})
	sp.Timeout = 3 * time.Second
	r := run(t, sp)
	want(t, r, VoteOK, ReasonOK)
	if r.Metrics["ntp.offset_ms"] > 100 || r.Metrics["ntp.delay_ms"] > 100 || r.Latency < time.Second {
		t.Errorf("%v, latency %s", r.Metrics, r.Latency)
	}
	for off, ok := range map[time.Duration]bool{0: true, 9 * time.Second: false, -9 * time.Second: false} {
		sp = udpSpec(udpServer(t, losing(0, func([]byte) []byte {
			return binary.BigEndian.AppendUint32(nil, uint32(toNTP(time.Now().Add(off))>>32))
		})), "time", map[string]string{"max-offset": "1s"})
		sp.Timeout = 8 * time.Second // asks again after four
		if r := run(t, sp); (r.Vote == VoteOK) != ok {
			t.Errorf("%s off: %v %s", off, r.Vote, r.Detail)
		}
	}
}
