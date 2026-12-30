package store

import (
	"testing"
	"time"
)

// Which maintenance windows are open is known after a restart; when none
// is, that is known as well.
func TestOpenWindowsAreKept(t *testing.T) {
	s, c, dir := open(t)
	if w, err := s.OpenWindows(); err != nil || len(w) != 0 {
		t.Fatalf("a new database: %v, %v", w, err)
	}
	end := c.now().Add(time.Hour)
	s.Windows(map[string]time.Time{"work": end})
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir, Options{Now: c.now})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if w, err := s.OpenWindows(); err != nil || len(w) != 1 || !w["work"].Equal(end) {
		t.Fatalf("after a restart: %v, %v", w, err)
	}
	s.Windows(nil)
	if w, err := s.OpenWindows(); err != nil || len(w) != 0 {
		t.Fatalf("closed again: %v, %v", w, err)
	}
}
