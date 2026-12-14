//go:build darwin && cgo

package systemproxy

import (
	"golang.org/x/sys/unix"
	"os"
	"testing"
)

func TestTunnelLeaseIdentity(t *testing.T) {
	s := NewHelperServer(t.TempDir())
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	defer r.Close()
	s.tunnel, s.tunOwner = r, 7
	if s.TunnelFD(6) != -1 {
		t.Fatal("wrong XPC client received a descriptor")
	}
	if _, err := call(&localLink{s, 6}, request{Op: "tun-activate"}); err == nil {
		t.Fatal("non-owner activated a tunnel")
	}
	s.Disconnect(6)
	fd := s.TunnelFD(7)
	if fd < 0 {
		t.Fatal("owner did not receive the handle")
	}
	defer unix.Close(fd)
	s.Disconnect(7)
	if s.tunnel != nil || s.TunnelFD(7) != -1 {
		t.Fatal("tunnel lease survived disconnect")
	}
	if _, err := w.Write([]byte{42}); err != nil {
		t.Fatal(err)
	}
	var got [1]byte
	if _, err := unix.Read(fd, got[:]); err != nil || got[0] != 42 {
		t.Fatal("invalid transferred descriptor", err)
	}
}
