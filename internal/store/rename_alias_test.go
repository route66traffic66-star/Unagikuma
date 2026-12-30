package store

import (
	"testing"
	"time"
)

// A new monitor under a name another one had before its rename has a
// history of its own: its rounds used to be written into the other's.
func TestNewMonitorUnderRenamedName(t *testing.T) {
	s, _, _ := open(t)
	if err := s.SyncMonitors([]MonitorDef{{"web", "h1"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.RenameMonitor("web", "web-old"); err != nil {
		t.Fatal(err)
	}
	if err := s.SyncMonitors([]MonitorDef{{"web-old", "h1"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.SyncMonitors([]MonitorDef{{"web-old", "h1"}, {"web", "h2"}}); err != nil {
		t.Fatal(err)
	}
	if s.MonitorID("web") == s.MonitorID("web-old") {
		t.Fatal("both names give one id")
	}
	at := t0
	for range 5 {
		s.Verdict(verdict("web", at, "critical", true, 10))
		s.Verdict(verdict("web-old", at, "ok", true, 10))
		at = at.Add(time.Minute)
	}
	s.Flush()
	for name, want := range map[string]float64{"web": 0, "web-old": 1} {
		if u, _ := s.UptimeOf(name, t0, at); u.Ratio == nil || *u.Ratio != want {
			t.Errorf("%s: %+v, want %v", name, u, want)
		}
	}
}

// The name of a deleted push monitor can be taken by renaming another.
func TestRenameOntoDeletedPushMonitor(t *testing.T) {
	s, _, _ := open(t)
	if err := s.SyncMonitors([]MonitorDef{{"a", "h1"}, {"b", "h2"}}); err != nil {
		t.Fatal(err)
	}
	ta, _ := s.PushToken("a")
	if _, err := s.PushToken("b"); err != nil {
		t.Fatal(err)
	}
	if err := s.SyncMonitors([]MonitorDef{{"a", "h1"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.RenameMonitor("a", "b"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.PushToken("b"); err != nil || got != ta {
		t.Fatalf("token %q %v, want %q", got, err, ta)
	}
	if m, err := s.MonitorByPushToken(ta); err != nil || m != "b" {
		t.Fatalf("the address belongs to %q %v", m, err)
	}
}
