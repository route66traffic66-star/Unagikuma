package backup

import (
	"bytes"
	"sync"
	"testing"
)

// Concurrent derivations are serialized for memory, but each must
// still return the key its own passphrase and salt derive.
func TestDeriveKeyConcurrent(t *testing.T) {
	salt := []byte("0123456789abcdef")
	want := deriveKey("passphrase", salt)
	var wg sync.WaitGroup
	got := make([][]byte, 3)
	for i := range got {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got[i] = deriveKey("passphrase", salt)
		}()
	}
	wg.Wait()
	for i, key := range got {
		if !bytes.Equal(key, want) {
			t.Errorf("derivation %d differs", i)
		}
	}
}
