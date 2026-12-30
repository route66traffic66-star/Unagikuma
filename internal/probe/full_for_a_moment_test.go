package probe

import (
	"bufio"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Only a password that was refused keeps a check from signing in again: a
// database with no free connection, and a mail server that is busy, are
// asked in the next round.
func TestABusyServerIsAskedAgain(t *testing.T) {
	newGuard(t)
	var busy atomic.Bool
	refuse := func(code uint16, text string) []byte {
		return append(binary.LittleEndian.AppendUint16([]byte{0xff}, code), "#08004"+text...)
	}
	normal := fakeMySQL("mysql_native_password", "mon", "pw", false)
	for _, c := range []struct {
		code    uint16
		atLogin bool // the answer to the login, else in place of the greeting
		reason  string
		held    bool
	}{
		{1040, false, ReasonAssertFailed, false}, // Too many connections
		{1040, true, ReasonAssertFailed, false},  // MySQL 8 says so after the login
		{1129, false, ReasonAuthError, false},    // Host is blocked
		{1130, false, ReasonAuthError, false},    // Host is not allowed
		{1044, true, ReasonAuthError, false},     // Access denied to the database
		{1049, true, ReasonAssertFailed, false},  // Unknown database
		{1045, true, ReasonAuthError, true},
		{3118, true, ReasonAuthError, true}, // Account is locked
	} {
		addr := serve(t, func(conn net.Conn) {
			switch {
			case !busy.Load():
				normal(conn)
			case c.atLogin:
				p, server := net.Pipe()
				go func() { normal(server); server.Close() }()
				h := make([]byte, 4)
				io.ReadFull(p, h)
				g := make([]byte, int(h[0]))
				io.ReadFull(p, g)
				p.Close()
				myPacket(conn, 0, g)
				myRead(bufio.NewReader(conn))
				myPacket(conn, 2, refuse(c.code, "no"))
			default:
				myPacket(conn, 0, refuse(c.code, "no"))
			}
		})
		spec := Spec{Name: "m", Type: "TCP", Target: addr, Timeout: 5 * time.Second, Opts: map[string]string{"proto": "mysql", "user": "mon", "password": "pw"}}
		busy.Store(true)
		if r := Run(context.Background(), spec); r.Vote != VoteFail || r.Reason != c.reason {
			t.Errorf("%d: %+v", c.code, r)
		}
		busy.Store(false)
		if r := Run(context.Background(), spec); (r.Vote == VoteOK) == c.held {
			t.Errorf("%d: the next round says %v %s", c.code, r.Vote, r.Detail)
		}
	}

	answer := &atomic.Value{}
	addr := serve(t, func(conn net.Conn) {
		io.WriteString(conn, "220 mail ready\r\n")
		br := bufio.NewReader(conn)
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				return
			}
			switch {
			case strings.HasPrefix(line, "EHLO"):
				io.WriteString(conn, "250-mail\r\n250 AUTH PLAIN\r\n")
			case strings.HasPrefix(line, "AUTH"):
				io.WriteString(conn, answer.Load().(string)+"\r\n")
			default:
				return
			}
		}
	})
	for text, held := range map[string]bool{"454 4.7.0 Temporary authentication failure": false, "421 4.7.0 Too many connections": false, "535 5.7.8 wrong password": true} {
		answer.Store(text)
		spec := mailSpec(addr, "pw-"+text[:3])
		if r := Run(context.Background(), spec); r.Vote != VoteFail || !strings.Contains(r.Detail, text[4:]) {
			t.Errorf("%s: %+v", text, r)
		}
		answer.Store("235 welcome")
		if r := Run(context.Background(), spec); (r.Vote == VoteOK) == held {
			t.Errorf("%s: the next round says %v %s", text, r.Vote, r.Detail)
		}
	}
}

// A reply that has no body may still say how one would be packed.
func TestNoBodyIsNotUndecodable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Encoding", r.URL.Query().Get("as"))
		switch r.URL.Path {
		case "/204":
			w.WriteHeader(204)
		case "/length":
			w.Header().Set("Content-Length", "0")
		case "/chunked":
			w.(http.Flusher).Flush()
		case "/broken":
			io.WriteString(w, "this is not packed at all")
		}
	}))
	defer srv.Close()
	for _, as := range []string{"gzip", "deflate"} {
		for path, method := range map[string]string{"/head": "HEAD", "/204": "GET", "/length": "GET", "/chunked": "GET", "/broken": "GET"} {
			o := map[string]string{"method": method, "header.accept-encoding": as}
			r := run(t, Spec{Type: "HTTP", Target: srv.URL + path + "?as=" + as, Opts: o})
			if (r.Vote == VoteOK) != (path != "/broken") {
				t.Errorf("%s %s as %s: %v %s", method, path, as, r.Vote, r.Detail)
			}
		}
	}
	// A text that must be there is still missed.
	r := run(t, Spec{Type: "HTTP", Target: srv.URL + "/length?as=gzip", Opts: map[string]string{"keyword": "ready"}})
	want(t, r, VoteFail, ReasonAssertFailed)
}

// A paused container is running for Docker, but it answers nobody.
func TestDockerPaused(t *testing.T) {
	sock, set := dockerSocket(t)
	set("web", fmt.Sprintf(`{"State":{"Status":"paused","Running":true,"Paused":true,"StartedAt":%q}}`, ago(time.Hour)))
	r := run(t, Spec{Type: "DOCKER", Target: "web", Opts: map[string]string{"socket": sock}})
	want(t, r, VoteFail, ReasonAssertFailed)
	if !strings.Contains(r.Detail, "paused") {
		t.Errorf("detail %q", r.Detail)
	}
}
