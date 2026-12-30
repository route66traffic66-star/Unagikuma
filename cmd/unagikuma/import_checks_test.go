package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/githubflyideas/unagikuma/internal/app"
	"github.com/githubflyideas/unagikuma/internal/config"
)

// The command line checks an import as the server does when it reads the
// file: a check whose pattern it cannot run is left out alone. It used to be
// written, with "Done", and the server refused the whole file.
func TestImportWritesOnlyWhatTheServerTakes(t *testing.T) {
	const backup = `{"version":"1.23.16","notificationList":[],"monitorList":[
	{"id":1,"name":"shop","type":"http","url":"https://shop.example.com/","interval":60,"retryInterval":60,"timeout":48,"active":true,"accepted_statuscodes":["200-299"]},
	{"id":2,"name":"hourly","type":"http","url":"https://hourly.example.com/","interval":3600,"retryInterval":60,"timeout":2880,"active":true,"accepted_statuscodes":["200-299"]},
	{"id":3,"name":"files","type":"http","url":"ftp://files.example.com/","interval":60,"retryInterval":60,"timeout":48,"active":true,"accepted_statuscodes":["200-299"]},
	{"id":4,"name":"nothing","type":"ping","hostname":"","interval":60,"retryInterval":60,"timeout":48,"active":true},
	{"id":5,"name":"db","type":"port","hostname":"db.example.com","port":0,"interval":60,"retryInterval":60,"timeout":48,"active":true}]}`
	const objects = `define host{
 host_name h
 address 192.0.2.1
 check_command check-host-alive
}
define command{
 command_name check_http
 command_line $USER1$/check_http -H $HOSTADDRESS$ $ARG1$
}
define service{
 host_name h
 service_description twice
 check_command check_http!-u /a -r "(ab)\\1"
}
define service{
 host_name h
 service_description page
 check_command check_http!-u /b
}
`
	for _, c := range []struct{ source, file, text, keeps, leaves string }{
		{"kuma", "backup.json", backup, "shop hourly", "files nothing db"},
		{"nagios", "objects.cfg", objects, "h h-page", "h-twice"},
	} {
		dir := t.TempDir()
		in, data := filepath.Join(dir, c.file), filepath.Join(dir, "data")
		if err := os.WriteFile(in, []byte(c.text), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := runImport([]string{c.source, "--data", data, "--report", filepath.Join(dir, "r"), in}); err != nil {
			t.Fatalf("%s: %v", c.source, err)
		}
		p := filepath.Join(data, "monitors.conf")
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		_, cfg, ds := config.Load(p, raw, app.CheckOptions())
		if config.HasErrors(ds) {
			t.Fatalf("%s: the server refuses the file: %v", c.source, ds)
		}
		for _, n := range strings.Fields(c.keeps) {
			if cfg.FindMonitor(n) == nil {
				t.Errorf("%s: %s is missing\n%s", c.source, n, raw)
			}
		}
		for _, n := range strings.Fields(c.leaves) {
			if cfg.FindMonitor(n) != nil {
				t.Errorf("%s: %s was imported", c.source, n)
			}
		}
	}
}
