package backup

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// An archive of the whole installation holds this site's own configuration
// and a restore puts it back, keeping the one it replaces; the copy the
// other members of a cluster fetch leaves it out.
func TestBackupKeepsSiteLocalConfiguration(t *testing.T) {
	dir, db := setup(t)
	own := "$FILE revision=1\nrouter IN PING 192.0.2.1\n"
	if err := os.WriteFile(filepath.Join(dir, siteEntry), []byte(own), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, pass := range []string{"", "a long passphrase"} {
		arch := write(t, dir, db, Options{SiteLocal: true, Passphrase: pass})
		dst := t.TempDir()
		if err := os.WriteFile(filepath.Join(dst, siteEntry), []byte("$FILE revision=1\nold IN PING 192.0.2.2\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := StageChecked(bytes.NewReader(arch), dst, pass, time.Now(), nil); err != nil {
			t.Fatal(err)
		}
		_, st, before, err := ApplyPending(dst, filepath.Join(dst, configEntry), time.Now(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(filepath.Join(dst, siteEntry)); string(b) != own || !contains(st.Manifest.Files, siteEntry) {
			t.Fatalf("restored: %q, listed as %v", b, st.Manifest.Files)
		}
		if b, _ := os.ReadFile(filepath.Join(before, siteEntry)); !bytes.Contains(b, []byte("old IN PING")) {
			t.Fatalf("the replaced one is not kept: %q", b)
		}
	}
	dst := t.TempDir()
	m, err := Restore(bytes.NewReader(write(t, dir, db, Options{Passphrase: "a long passphrase"})), dst, filepath.Join(dst, configEntry), "a long passphrase", false)
	if err != nil || contains(m.Files, siteEntry) || exists(filepath.Join(dst, siteEntry)) {
		t.Fatalf("the copy for other members holds this site's own configuration: %v %v", m.Files, err)
	}
}
