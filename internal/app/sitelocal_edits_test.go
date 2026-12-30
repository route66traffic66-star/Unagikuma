package app

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/githubflyideas/unagikuma/internal/config"
)

// Edits of this site's own configuration at the same moment all stay: each
// used to read the file before the others had written it.
func TestSiteLocalEditsAtOnce(t *testing.T) {
	a, _, _, _ := newApp(t, testConfig)
	t.Cleanup(func() { a.store.Close() })
	const n = 12
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range n {
		wg.Go(func() {
			errs[i] = a.EditSiteLocalRecord("admin", &config.RecordSpec{Name: fmt.Sprintf("own%d", i), Type: "PING", Target: "192.0.2.1"}, "")
		})
	}
	wg.Wait()
	text := a.SiteLocal()
	for i := range n {
		if errs[i] != nil {
			t.Errorf("own%d: %v", i, errs[i])
		} else if !strings.Contains(text, fmt.Sprintf("own%d ", i)) {
			t.Errorf("own%d was saved and is not there", i)
		}
	}
}
