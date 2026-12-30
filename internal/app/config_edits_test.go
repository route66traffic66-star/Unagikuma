package app

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/githubflyideas/unagikuma/internal/config"
)

// Changes of different records at the same moment all go in: the fourth to
// lose the race for the file used to be refused.
func TestEditsAtOnceAllGoIn(t *testing.T) {
	a, _, _, _ := newApp(t, testConfig)
	t.Cleanup(func() { a.store.Close() })
	const n = 20
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range n {
		wg.Go(func() {
			_, errs[i] = a.EditConfig("admin", "", func(f *config.File) error {
				return f.UpsertRecord(config.RecordSpec{Name: fmt.Sprintf("m%d", i), Type: "PING", Target: "192.0.2.1"})
			})
		})
	}
	wg.Wait()
	for i := range n {
		if errs[i] != nil || a.Config().Config.FindMonitor(fmt.Sprintf("m%d", i)) == nil {
			t.Errorf("m%d: %v", i, errs[i])
		}
	}
}

// A change from the web UI does not overwrite an edit made by hand: one
// that runs is taken first, one that does not is said, and stays.
func TestEditKeepsHandEdit(t *testing.T) {
	a, _, _, _ := newApp(t, testConfig)
	t.Cleanup(func() { a.store.Close() })
	path := a.ConfigPath()
	add := func(name string) error {
		_, err := a.EditConfig("admin", "", func(f *config.File) error {
			return f.UpsertRecord(config.RecordSpec{Name: name, Type: "PING", Target: "192.0.2.1"})
		})
		return err
	}
	onDisk := func() string { b, _ := os.ReadFile(path); return string(b) }
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	good := onDisk()
	for what, text := range map[string]string{
		"revision not raised": good + "hand IN PING 192.0.2.2\n",
		"with an error":       good + "hand IN HTTP\n",
	} {
		write(text)
		if err := add("web-one"); !errors.Is(err, ErrHandEdited) {
			t.Errorf("%s: saved over it: %v", what, err)
		}
		if onDisk() != text {
			t.Errorf("%s: the file changed:\n%s", what, onDisk())
		}
		if b := a.Banner(); b == nil {
			t.Errorf("%s: no banner", what)
		}
		// Undone: the banner goes, and saving works again.
		write(good)
		a.cfg.check()
		if b := a.Banner(); b != nil {
			t.Errorf("%s: undone, still %s", what, b.Code)
		}
	}

	// Raised, and saved before anybody looked at the file.
	f, _ := config.Parse(path, []byte(good+"hand IN PING 192.0.2.2\n"))
	if err := f.SetSerial(a.Config().Serial + 1); err != nil {
		t.Fatal(err)
	}
	write(string(f.Bytes()))
	if err := add("web-two"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"hand ", "web-two "} {
		if !strings.Contains(onDisk(), want) || a.Config().Config.FindMonitor(strings.TrimSpace(want)) == nil {
			t.Errorf("%s is missing:\n%s", want, onDisk())
		}
	}

	// A whole version replaces the file whatever it holds: the way out.
	now := a.Config().Serial
	write(onDisk() + "broken IN HTTP\n")
	if _, err := a.Rollback(now, "admin", nil); err != nil || strings.Contains(onDisk(), "broken") {
		t.Errorf("restore of the running version: %v\n%s", err, onDisk())
	}
	if err := add("web-three"); err != nil {
		t.Error(err)
	}
}
