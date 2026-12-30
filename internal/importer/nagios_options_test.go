package importer

import (
	"bytes"
	"mime/multipart"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const nagiosHost = `define host{
 host_name h
 address 192.0.2.7
 check_command check-host-alive
 check_interval 300
 retry_interval 30
 max_check_attempts 3
 notification_interval 3600
}
define command{
 command_name check-host-alive
 command_line $USER1$/check_ping -H $HOSTADDRESS$ -w 3000.0,80% -c 5000.0,100% -p 5
}
define contact{
 contact_name me
 email me@example.com
}
`

func nagiosService(call string) string {
	return nagiosHost + "define command{\n command_name x\n command_line $USER1$/" + call + "\n}\ndefine service{\n host_name h\n service_description svc\n check_command x\n check_interval 300\n contacts me\n notification_interval 3600\n}\n"
}

// The options of a plugin call are carried where the check here has them,
// and named in the report where it does not.
func TestNagiosPluginOptions(t *testing.T) {
	for _, c := range []struct{ call, want, says string }{
		{"check_ping -H $HOSTADDRESS$ -w 100.0,20% -c 500.0,60% -p 5", `PING 192.0.2.7 count=5 value=loss warn=">=20%" crit=">=60%" rtt=100ms echo-timeout=500ms`, ""},
		{"check_ping -H $HOSTADDRESS$ -w 3000.0,100% -c 5000.0,100% -p 1", `PING 192.0.2.7 count=1 value=loss crit=">=100%" rtt=3s echo-timeout=5s`, ""},
		{"check_icmp -H $HOSTADDRESS$ -w 50ms,20% -c 0.2s,60% -n 30", `PING 192.0.2.7 count=20 value=loss warn=">=20%" crit=">=60%" rtt=50ms echo-timeout=200ms`, ""},
		{"check_ping -H $HOSTADDRESS$ -w 10,20% -c 20,60%", `PING 192.0.2.7 value=loss warn=">=20%" crit=">=60%" rtt=10ms`, "critical round trip of 20ms"},
		{"check_ping -H $HOSTADDRESS$ -w 100 -c 500", ``, ""}, // the plugin refuses it, and it is the host's own ping
		{"check_ntp_time -H $HOSTADDRESS$ -w 0.05 -c 0.2", `NTP 192.0.2.7 max-offset=200ms`, "-w"},
		{"check_ntp_time -H $HOSTADDRESS$ -p 1123", `NTP 192.0.2.7:1123 max-offset=2m`, ""},
		{"check_ntp_peer -H $HOSTADDRESS$ -c 1 -C 6", `NTP 192.0.2.7 max-offset=1s max-stratum=5`, ""},
		{"check_time -H $HOSTADDRESS$ -p 37 -c 3", `NTP 192.0.2.7 max-offset=3s`, "-p"},
		{"check_snmp -H $HOSTADDRESS$ -p 1161 -P 2c -o sysUpTime.0 -C public", `SNMP 192.0.2.7:1161 community=*`, ""},
		{"check_snmp -H $HOSTADDRESS$ -o sysUpTime.0 -C public", `SNMP 192.0.2.7 version=1 community=*`, ""},
		{"check_snmp -H $HOSTADDRESS$ -P 3 -L authPriv -U ops -a SHA -A authpass1 -x AES -X privpass1 -o sysUpTime.0", `SNMP 192.0.2.7 version=3 user=ops auth=sha auth-pass=* priv=aes priv-pass=*`, ""},
		{"check_dig -H $HOSTADDRESS$ -p 5353 -l example.com -T MX -w 1 -c 2", `DNS 192.0.2.7:5353 query=example.com qtype=MX degraded=1s timeout=2s`, ""},
		{"check_dns -H example.com -s $HOSTADDRESS$ -A -a 192.0.2.1", `DNS 192.0.2.7 query=example.com expect=192.0.2.1 aa=yes`, ""},
		{"check_smtp -H $HOSTADDRESS$ -p 587 -S -D 21,7 -F mail.example.com", `TCP 192.0.2.7:587 timeout=10s`, "-D -F -S"},
		{"check_imap -H $HOSTADDRESS$ -S -e OK", `TCP 192.0.2.7:143 timeout=10s`, "-S -e"},
		{"check_mysql -H $HOSTADDRESS$ -u u -p p -S", `MYSQL 192.0.2.7:3306 user=u password=*`, "-S"},
		{`check_http -H $HOSTADDRESS$ -r '\<OK\>'`, `HTTP http://192.0.2.7/ keyword-regex="\\bOK\\b" no-follow=yes expect=200-399 timeout=10s`, ""},
		{`check_http -H $HOSTADDRESS$ -l --invert-regex -r '\<down\>|a\\b'`, `HTTP http://192.0.2.7/ no-follow=yes expect=200-399 timeout=10s`, "--invert-regex"},
		{"check_http -H $HOSTADDRESS$ -4 -N -s ready", `HTTP http://192.0.2.7/ keyword=ready no-follow=yes expect=200-399 timeout=10s`, "-N"},
		{"check_http -H $HOSTADDRESS$ -e 'HTTP/1.1 2,HTTP/1.1 30,404'", `HTTP http://192.0.2.7/ expect=200-299,300-309,404 no-follow=yes timeout=10s`, ""},
		{"check_http -H $HOSTADDRESS$ -e 'HTTP/1.'", `HTTP http://192.0.2.7/ expect=100-599 no-follow=yes timeout=10s`, ""},
		{"check_http -H $HOSTADDRESS$ -e 'Unauthorized'", `HTTP http://192.0.2.7/ no-follow=yes expect=200-399 timeout=10s`, "Unauthorized"},
	} {
		r, err := Nagios([]byte(nagiosService(c.call)), nil, Options{})
		if err != nil {
			t.Fatal(err)
		}
		rec := recOf(r, "h-svc")
		if (rec == nil) != (c.want == "") {
			t.Errorf("%s\n: %+v", c.call, rec)
			continue
		}
		if rec == nil {
			continue
		}
		var out []string
		for _, f := range strings.Fields(strings.TrimPrefix(rec.Render(), "h-svc 5h IN ")) {
			switch k, _, _ := strings.Cut(f, "="); k {
			case "device", "group", "parent", "disabled", "policy", "retry", "attempts":
			default:
				if i := strings.Index(f, "${secret:"); i > 0 {
					f = f[:i] + "*"
				}
				out = append(out, f)
			}
		}
		if got := strings.Replace(strings.Join(out, " "), `title="h / svc" `, "", 1); got != c.want {
			t.Errorf("%s\n gives %s\n want  %s", c.call, got, c.want)
		}
		it := itemNamed(r, "h / svc")
		if c.says == "" && it.Status != StatusImported || c.says != "" && !strings.Contains(it.Why, c.says) {
			t.Errorf("%s: the report says %q, want %q", c.call, it.Why, c.says)
		}
	}
}

// interval_length= stands in the main file. With one second, an interval of
// 300 is five minutes, not five hours.
func TestNagiosIntervalLength(t *testing.T) {
	dir := t.TempDir()
	objects := nagiosService("check_http -H $HOSTADDRESS$")
	main := "# seconds\ncfg_file=objects.cfg\ninterval_length = 1\n"
	for name, text := range map[string]string{"nagios.cfg": main, "objects.cfg": objects} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	in, err := ReadNagiosFiles([]string{filepath.Join(dir, "nagios.cfg")})
	if err != nil {
		t.Fatal(err)
	}
	files, err := NagiosInput(in, nil, Options{})
	if err != nil {
		t.Fatal(err)
	}
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	for name, text := range map[string]string{"nagios.cfg": main, "objects.cfg": objects} {
		p, _ := w.CreateFormFile("files", name)
		_, _ = p.Write([]byte(text))
	}
	w.Close()
	upload, err := NagiosUpload(body.Bytes(), w.FormDataContentType(), nil, Options{})
	if err != nil {
		t.Fatal(err)
	}
	plain, err := Nagios([]byte(objects), nil, Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		r                       *Result
		interval, retry, repeat string
	}{{files, "5m", "30s", "1h"}, {upload, "5m", "30s", "1h"}, {plain, "5h", "30m", "2d"}} {
		h, svc := recOf(c.r, "h"), recOf(c.r, "h-svc")
		if h == nil || svc == nil || h.Interval != c.interval || svc.Interval != c.interval || optMap(h.Opts)["retry"] != c.retry {
			t.Errorf("want every %s: %+v %+v", c.interval, h, svc)
			continue
		}
		pol := recOf(c.r, optMap(svc.Opts)["policy"])
		if pol == nil || c.interval == "5m" && optMap(pol.Opts)["repeat"] != c.repeat {
			t.Errorf("want repeat=%s: %+v", c.repeat, pol)
		}
	}
}
