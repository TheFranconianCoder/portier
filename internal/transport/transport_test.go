package transport

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProbeCreatesASocket(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "run")
	capability := Probe(dir)
	if !capability.Unix {
		t.Skipf("AF_UNIX unavailable on this host: %s", capability.Reason)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("probe left %d entries in %s", len(entries), dir)
	}
}
