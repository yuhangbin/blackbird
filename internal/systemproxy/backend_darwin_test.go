//go:build darwin && cgo

package systemproxy

import "testing"

// Read only. Tests that exercise writes always inject an isolated backend.
func TestNativeReadOnly(t *testing.T) {
	sys := native{}
	s, err := sys.read("")
	if err != nil {
		t.Skipf("no primary service available: %v", err)
	}
	if !s.Primary || s.ID == "" {
		t.Fatal("invalid primary service")
	}
	if _, err = sys.read(s.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = New(t.TempDir()).Status(); err != nil {
		t.Fatal(err)
	}
}
