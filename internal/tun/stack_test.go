package tun

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"testing"
	"time"

	"blackbird/internal/core"
	"blackbird/internal/egress"
	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv6"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
)

// A second complete TCP/IP stack acts as the application host. Datagrams
// in both directions cross the actual utun framing boundary.
type host struct {
	ctx    context.Context
	cancel context.CancelFunc
	stack  *stack.Stack
	link   *channel.Endpoint
}

func newHost(t *testing.T) *host {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	h := &host{ctx: ctx, cancel: cancel, link: channel.New(512, mtu, ""), stack: stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol, ipv6.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol},
	})}
	if err := h.stack.CreateNIC(nic, h.link); err != nil {
		t.Fatal(err)
	}
	for _, ip := range []string{"198.18.0.1", "fd7a:bb1d:7e01::1"} {
		addr, proto := address(netip.MustParseAddrPort(net.JoinHostPort(ip, "0")))
		if err := h.stack.AddProtocolAddress(nic, tcpip.ProtocolAddress{Protocol: proto, AddressWithPrefix: addr.Addr.WithPrefix()}, stack.AddressProperties{}); err != nil {
			t.Fatal(err)
		}
	}
	h.stack.SetRouteTable([]tcpip.Route{{Destination: header.IPv4EmptySubnet, NIC: nic}, {Destination: header.IPv6EmptySubnet, NIC: nic}})
	t.Cleanup(func() { h.cancel(); h.stack.Destroy(); h.link.Close() })
	return h
}
func (h *host) Close() error { h.cancel(); return nil }
func (h *host) Read(b []byte) (int, error) {
	p := h.link.ReadContext(h.ctx)
	if p == nil {
		return 0, io.EOF
	}
	defer p.DecRef()
	family := uint32(2)
	if p.NetworkProtocolNumber == ipv6.ProtocolNumber {
		family = 30
	}
	binary.BigEndian.PutUint32(b, family)
	n := 4
	for _, part := range p.AsSlices() {
		n += copy(b[n:], part)
	}
	return n, nil
}
func (h *host) Write(b []byte) (int, error) {
	family := binary.BigEndian.Uint32(b)
	proto := tcpip.NetworkProtocolNumber(ipv4.ProtocolNumber)
	if family == 30 {
		proto = ipv6.ProtocolNumber
	} else if family != 2 {
		return 0, io.ErrUnexpectedEOF
	}
	p := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(b[4:])})
	defer p.DecRef()
	h.link.InjectInbound(proto, p)
	return len(b), nil
}
func address(ap netip.AddrPort) (tcpip.FullAddress, tcpip.NetworkProtocolNumber) {
	proto := tcpip.NetworkProtocolNumber(ipv4.ProtocolNumber)
	if ap.Addr().Is6() {
		proto = ipv6.ProtocolNumber
	}
	return tcpip.FullAddress{NIC: nic, Addr: tcpip.AddrFromSlice(ap.Addr().AsSlice()), Port: ap.Port()}, proto
}
func (h *host) dial(ctx context.Context, ap netip.AddrPort) (net.Conn, error) {
	a, p := address(ap)
	return gonet.DialContextTCP(ctx, h.stack, a, p)
}

type echo struct{}

func (echo) TunnelTCP(_ context.Context, c net.Conn, dst netip.AddrPort) {
	io.WriteString(c, dst.String()+"\n")
	io.Copy(c, c)
}
func (echo) TunnelDNS(_ context.Context, _ string, _ netip.AddrPort, b []byte) ([]byte, error) {
	return append([]byte("dns:"), b...), nil
}

func TestTUNPackets(t *testing.T) {
	h := newHost(t)
	engine, err := Start(h, echo{})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for _, dest := range []string{"192.0.2.5:443", "[2001:db8::5]:443"} {
		ap := netip.MustParseAddrPort(dest)
		c, err := h.dial(ctx, ap)
		if err != nil {
			t.Fatal(err)
		}
		c.SetDeadline(time.Now().Add(4 * time.Second))
		body := bytes.Repeat([]byte("packet-stream"), 4000)
		if _, err = c.Write(body); err != nil {
			t.Fatal(err)
		}
		want := append([]byte(dest+"\n"), body...)
		got := make([]byte, len(want))
		if _, err = io.ReadFull(c, got); err != nil || !bytes.Equal(got, want) {
			t.Fatalf("TCP %s: %v", dest, err)
		}
		c.Close()
	}
	for _, port := range []uint16{53, 443} {
		a, p := address(netip.MustParseAddrPort("192.0.2.5:53"))
		a.Port = port
		c, err := gonet.DialUDP(h.stack, nil, &a, p)
		if err != nil {
			t.Fatal(err)
		}
		c.SetDeadline(time.Now().Add(500 * time.Millisecond))
		if _, err = c.Write([]byte("test")); err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, 128)
		n, err := c.Read(buf)
		if port == 53 && (err != nil || string(buf[:n]) != "dns:test") {
			t.Fatalf("DNS: %v %q", err, buf[:n])
		}
		if port == 443 && (n != 0 || engine.Blocked() == 0) {
			t.Fatal("UDP was not rejected")
		}
		c.Close()
	}
	if engine.Err() != nil {
		t.Fatal(engine.Err())
	}
	h.Close()
	select {
	case <-engine.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("packet pump did not stop")
	}
}

// Uses the selected real node from a private local config. No OS routing
// changes, synthetic HTTP responses or custom certificates.
func TestLiveTunnelHTTPS(t *testing.T) {
	file := os.Getenv("BLACKBIRD_TUN_LIVE_CONFIG")
	if file == "" {
		t.Skip("requires a private config with a selected test node")
	}
	settings, err := core.Load(file)
	if err != nil || !settings.Current().Supported() {
		t.Fatal("test configuration unavailable")
	}
	if err = egress.Refresh(); err != nil {
		t.Fatal(err)
	}
	defer egress.Reset()
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	const target = "checkip.amazonaws.com"
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip4", target)
	if err != nil || len(ips) == 0 {
		t.Fatal("resolve", err)
	}
	dst := netip.AddrPortFrom(ips[0].Unmap(), 443)
	settings.Mode = core.Rules
	settings.Rules = core.RuleSet{{Type: "DOMAIN", Value: target, Action: core.Proxy}}
	session := core.NewConnectionSession(nil)
	if err = session.Start("127.0.0.1:0", settings.Config()); err != nil {
		t.Fatal(err)
	}
	defer session.Stop()
	h := newHost(t)
	e, err := Start(h, session)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	transport := &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return h.dial(ctx, dst) }}
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://"+target+"/", nil)
	res, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatalf("tunnel HTTPS failed (%s): %v", settings.Current().Protocol, err)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, 128))
	res.Body.Close()
	if err != nil || res.StatusCode != 200 || net.ParseIP(string(bytes.TrimSpace(body))) == nil {
		t.Fatal("no exit IP in HTTPS response")
	}
	active, recent := session.Connections()
	flows := append(active, recent...)
	if len(flows) != 1 || flows[0].Inbound != "TUN" || flows[0].Action != core.Proxy || flows[0].Rule.Type != "DOMAIN" || flows[0].Downloaded == 0 {
		t.Fatal("unexpected route or counters")
	}
	t.Log("verified HTTPS, exit IP, DOMAIN rule and TUN counters via", settings.Current().Protocol)
}
