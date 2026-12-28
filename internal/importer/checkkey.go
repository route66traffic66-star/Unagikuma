package importer

import (
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/githubflyideas/unagikuma/internal/config"
)

// checkKey identifies what a monitor checks, to find ones that exist:
// its type, its target, and every option that changes what is asked or
// how the answer is judged. Two monitors that differ in any of those —
// the expected status codes, the JSON value expected, the request body,
// the Host header, a header, the login's presence — are different
// checks and must not be merged into one. What is left out is only
// what does not change the check: its names and grouping, who is
// notified, where it runs, whether it is paused, and its timing
// (interval, retry, timeout, attempts).
//
// Values are written the way the check reads them, so spellings of the
// same check meet: a host name's case and a default port do not
// matter, a URL's path and query do (they are case-sensitive), the
// assertions' order does not, and an option left at its default
// (method=GET, qtype=A, expect=200-399) is the same as leaving it out.
// A secret reference counts by its presence: the value behind an
// existing ${secret:...} cannot be read back to compare.
func checkKey(typ, target string, opts map[string]string) string {
	typ = strings.ToUpper(typ)
	var b strings.Builder
	b.WriteString(typ)
	b.WriteByte(0)
	b.WriteString(canonicalTarget(typ, target, opts))
	for _, kv := range canonicalOpts(typ, opts) {
		b.WriteByte(0)
		b.WriteString(kv)
	}
	return b.String()
}

// notCheckOpts are the options that do not change what is checked.
var notCheckOpts = map[string]bool{
	"title": true, "description": true, "group": true, "tags": true,
	"device": true, "parent": true, "policy": true, "handler": true,
	"disabled": true, "mute": true, "share": true, "authorized": true,
	"nodes": true, "region": true, "scope": true, "on-filtered": true,
	"retry": true, "timeout": true, "attempts": true, "grace": true,
	"system-channel":   true,
	"recover-attempts": true, "degraded": true, "was": true,
	"interval": true,
}

// canonicalOpts writes the check-defining options one way, sorted.
func canonicalOpts(typ string, opts map[string]string) []string {
	var out, asserts []string
	for k, v := range opts {
		k = strings.ToLower(k)
		if notCheckOpts[k] || v == "" && k != "json-expect" {
			continue
		}
		if strings.HasPrefix(k, "assert.") {
			asserts = append(asserts, canonicalAssert(v))
			continue
		}
		switch k {
		case "assert-match":
			if strings.EqualFold(v, "all") {
				continue
			}
			v = strings.ToLower(v)
		case "method":
			v = strings.ToUpper(v)
			if v == "GET" {
				continue
			}
		case "expect":
			if typ == "HTTP" {
				v = canonicalStatusSet(v)
				if v == "200-399" { // the probe's default
					continue
				}
			}
		case "json-path":
			v = canonicalJSONPath(v)
		case "json-expect-num", "expect-num":
			v = canonicalNumExpect(v)
		case "qtype":
			v = strings.ToUpper(v)
			if v == "A" {
				continue
			}
		case "query":
			if typ == "DNS" {
				v = strings.ToLower(v)
			}
		case "oid":
			v = strings.TrimPrefix(v, ".")
		case "host", "header.host":
			v = strings.ToLower(v)
		case "insecure", "no-follow", "tls":
			if !isYes(v) {
				continue
			}
			v = "yes"
		case "cert-days", "cert-critical-days":
			if n, err := strconv.Atoi(v); err == nil {
				if n == 0 {
					continue
				}
				v = strconv.Itoa(n)
			}
		case "proto":
			// Written into the record by the configuration reader for
			// the service types; it only repeats the type.
			if strings.EqualFold(v, typ) {
				continue
			}
		case "template":
			// Likewise injected for the UDP service types.
			if v == map[string]string{"SIP": "sip", "RADIUS": "radius", "STEAM": "a2s"}[typ] {
				continue
			}
		}
		v = maskSecretRefs(v)
		out = append(out, k+"="+strconv.Quote(v))
	}
	if len(asserts) > 0 {
		sort.Strings(asserts)
		out = append(out, "asserts="+strconv.Quote(strings.Join(asserts, "\x00")))
	}
	sort.Strings(out)
	return out
}

// canonicalAssert writes one assertion with its JSON path canonical,
// so the same assertion in another position (or path spelling) meets.
func canonicalAssert(v string) string {
	rest, ok := strings.CutPrefix(v, "json ")
	if !ok {
		return v
	}
	// The path ends at the first blank outside brackets, so a quoted
	// key holding a space stays in the path.
	depth := 0
	var quote byte
	for i := 0; i < len(rest); i++ {
		c := rest[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			if depth > 0 {
				quote = c
			}
		case '[':
			depth++
		case ']':
			if depth > 0 {
				depth--
			}
		case ' ', '\t':
			if depth == 0 {
				return "json " + canonicalJSONPath(rest[:i]) + " " + rest[i+1:]
			}
		}
	}
	return v
}

func isYes(v string) bool {
	switch strings.ToLower(v) {
	case "yes", "true", "1", "on":
		return true
	}
	return false
}

// maskSecretRefs hides a secret reference's name, keeping the text
// around it ("Bearer ${secret:x}" is still a bearer header): the
// name a re-import would give the same secret may differ, and the
// value behind an existing reference cannot be read back.
func maskSecretRefs(v string) string {
	for {
		i := strings.Index(v, "${secret:")
		if i < 0 {
			return v
		}
		j := strings.IndexByte(v[i:], '}')
		if j < 0 {
			return v
		}
		v = v[:i] + "*secret*" + v[i+j+1:]
	}
}

// canonicalStatusSet writes a status-code set ("404,200-299,201") as
// merged ranges in order, so the same set spelled two ways meets.
func canonicalStatusSet(v string) string {
	var set [600]bool
	for _, part := range strings.Split(v, ",") {
		lo, hi, isRange := strings.Cut(strings.TrimSpace(part), "-")
		a, err1 := strconv.Atoi(lo)
		b := a
		var err2 error
		if isRange {
			b, err2 = strconv.Atoi(hi)
		}
		if err1 != nil || err2 != nil || a < 100 || b > 599 || a > b {
			return v // not a set this can read: keep it as written
		}
		for c := a; c <= b; c++ {
			set[c] = true
		}
	}
	var parts []string
	for c := 100; c < 600; {
		if !set[c] {
			c++
			continue
		}
		lo := c
		for c < 600 && set[c] {
			c++
		}
		if c-1 == lo {
			parts = append(parts, strconv.Itoa(lo))
		} else {
			parts = append(parts, strconv.Itoa(lo)+"-"+strconv.Itoa(c-1))
		}
	}
	return strings.Join(parts, ",")
}

// canonicalNumExpect writes "> 5.0" and ">5" one way.
func canonicalNumExpect(v string) string {
	s := strings.TrimSpace(v)
	for _, op := range []string{">=", "<=", "!=", "==", ">", "<", "="} {
		if rest, ok := strings.CutPrefix(s, op); ok {
			if f, err := strconv.ParseFloat(strings.TrimSpace(rest), 64); err == nil {
				if op == "=" {
					op = "=="
				}
				return op + strconv.FormatFloat(f, 'f', -1, 64)
			}
			return v
		}
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return "==" + strconv.FormatFloat(f, 'f', -1, 64)
	}
	return v
}

var udpPorts = map[string]string{"DNS": "53", "NTP": "123", "SNMP": "161", "SYSLOG": "514", "SIP": "5060", "RADIUS": "1812", "STEAM": "27015"}

// canonicalTarget writes a target the way the check reads it: scheme
// and host in lower case, a default port left out, and everything
// case-sensitive (a URL's path and query, a command, a container or
// service name) exactly as written.
func canonicalTarget(typ, target string, opts map[string]string) string {
	switch typ {
	case "EXEC", "DOCKER", "SERVICE", "PUSH", "MANUAL":
		return target
	case "HTTP":
		if u, err := url.Parse(target); err == nil && u.Host != "" {
			scheme := strings.ToLower(u.Scheme)
			host := strings.ToLower(u.Hostname())
			if p := canonicalPort(u.Port()); p != "" && p != map[string]string{"http": "80", "https": "443", "ws": "80", "wss": "443"}[scheme] {
				host = net.JoinHostPort(host, p)
			} else if strings.Contains(host, ":") {
				host = "[" + host + "]"
			}
			path := u.EscapedPath()
			if path == "/" {
				path = ""
			}
			out := scheme + "://" + host + path
			if u.User != nil {
				out = scheme + "://" + u.User.String() + "@" + host + path
			}
			if u.RawQuery != "" {
				out += "?" + u.RawQuery
			}
			if u.Fragment != "" {
				out += "#" + u.EscapedFragment()
			}
			return out
		}
		return target
	}
	// A host, or host:port: the host's case and a default port do not
	// tell two checks apart.
	tls := isYes(opts["tls"])
	if host, port, err := net.SplitHostPort(target); err == nil {
		host, port = strings.ToLower(host), canonicalPort(port)
		if port == "" || port == config.DefaultPort(typ, tls) || port == udpPorts[typ] {
			return host
		}
		return net.JoinHostPort(host, port)
	}
	host := strings.ToLower(target)
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") && strings.Contains(host, ":") {
		host = host[1 : len(host)-1] // a bracketed IPv6 host, no port
	}
	return host
}

// canonicalPort writes a port without leading zeros ("0443" is 443).
func canonicalPort(p string) string {
	if n, err := strconv.Atoi(p); err == nil {
		return strconv.Itoa(n)
	}
	return p
}
