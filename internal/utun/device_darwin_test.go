package utun

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"blackbird/internal/tun"
	"golang.org/x/sys/unix"
)

// Opt-in kernel check. No default routes, DNS or external connections.
// The only test destination is one documentation-only IPv4 address.
func TestScopedDevice(t *testing.T) {
	if os.Getenv("BLACKBIRD_TEST_UTUN") != "1" {
		t.Skip("explicit local administrator test only")
	}
	file, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	name := file.Name()
	if err = unix.SetNonblock(int(file.Fd()), true); err != nil {
		t.Fatal(err)
	}
	fd, err := unix.FcntlInt(file.Fd(), unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	engine, err := tun.Start(os.NewFile(uintptr(fd), name), localEndpoint{})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	const target = "192.0.2.123"
	for _, args := range [][]string{
		{"/sbin/ifconfig", name, "inet", "198.18.0.1", "198.18.0.2", "netmask", "255.255.255.252", "mtu", "1500", "up"},
		{"/sbin/route", "-n", "add", "-inet", "-host", target, "-interface", name},
		{"/sbin/route", "-n", "get", target},
	} {
		out, err := exec.CommandContext(t.Context(), args[0], args[1:]...).CombinedOutput()
		if err != nil || strings.Contains(string(out), "File exists") || args[2] == "get" && !strings.Contains(string(out), "interface: "+name+"\n") {
			t.Fatalf("%s: %s %v", args[0], out, err)
		}
	}
	file.Close()
	c, err := net.DialTimeout("tcp4", target+":8080", 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err = c.Write([]byte("test")); err != nil {
		t.Fatal(err)
	}
	var b [4]byte
	if _, err = io.ReadFull(c, b[:]); err != nil || string(b[:]) != "test" {
		t.Fatal("utun round trip", err)
	}
	c.Close()
	engine.Close()
	for i := 0; i < 50; i++ {
		if _, err := net.InterfaceByName(name); err != nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("utun interface remained after close")
}

type localEndpoint struct{}

func (localEndpoint) TunnelTCP(_ context.Context, c net.Conn, dst netip.AddrPort) {
	if dst.String() == "192.0.2.123:8080" {
		io.Copy(c, c)
	}
}
func (localEndpoint) TunnelDNS(context.Context, string, netip.AddrPort, []byte) ([]byte, error) {
	return nil, errors.New("unexpected DNS in isolated test")
}
