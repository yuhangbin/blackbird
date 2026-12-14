package core

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"
)

func TestTunnelRulePriority(t *testing.T) {
	rules := RuleSet{{Type: "DOMAIN-SUFFIX", Value: "example.com", Action: Direct}, {Type: "IP-CIDR", Value: "192.0.2.0/24", Action: Proxy}}
	for _, tc := range []struct {
		mode ProxyMode
		name string
		want Action
	}{
		{Rules, "www.example.com", Direct}, {Rules, "", Proxy}, {Rules, "example.com.invalid", Proxy},
		{Global, "example.com", Proxy}, {DirectMode, "", Direct},
	} {
		got, _ := rules.matchTarget(tc.mode, "192.0.2.1", tc.name, nil)
		if got != tc.want {
			t.Errorf("%v: got %v", tc, got)
		}
	}
	rules[0], rules[1] = rules[1], rules[0]
	if a, _ := rules.matchTarget(Rules, "192.0.2.1", "example.com", nil); a != Proxy {
		t.Fatal("domain overrode earlier CIDR")
	}
}

func TestTunnelPeekPreservesStream(t *testing.T) {
	// Capture a real TLS ClientHello without requiring an external network.
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	b.SetDeadline(time.Now().Add(2 * time.Second))
	go tls.Client(a, &tls.Config{ServerName: "www.example.com"}).HandshakeContext(t.Context())
	data := make([]byte, 16389)
	n, err := b.Read(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		port uint16
		data []byte
		want string
	}{
		{443, data[:n], "www.example.com"}, {443, data[:n-1], ""},
		{80, []byte("GET / HTTP/1.1\r\nHost: Example.com:80\r\n\r\npayload"), "example.com"},
		{443, []byte("not TLS"), ""}, {80, bytes.Repeat([]byte("a"), 20000), ""},
	} {
		r := bufio.NewReaderSize(bytes.NewReader(tc.data), 16389)
		if got := domainHint(r, tc.port); got != tc.want {
			t.Errorf("want %q, got %q", tc.want, got)
		}
		raw, err := io.ReadAll(r)
		if err != nil || !bytes.Equal(raw, tc.data) {
			t.Fatal("inspection changed the bytestream")
		}
	}
}

func TestTunnelDirectAndFailClosed(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	dst := ln.Addr().(*net.TCPAddr).AddrPort()
	s := NewConnectionSession(nil)
	if err = s.Start("127.0.0.1:0", ConnectionConfig{Mode: DirectMode}); err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	s.SetTunnel("utun-demo", 0, "")
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	done := make(chan struct{})
	go func() { s.TunnelTCP(ctx, b, dst); close(done) }()
	ln.(*net.TCPListener).SetDeadline(time.Now().Add(time.Second))
	remote, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer remote.Close()
	remote.Write([]byte("hello"))
	buf := make([]byte, 5)
	a.SetDeadline(time.Now().Add(time.Second))
	if _, err = io.ReadFull(a, buf); err != nil || string(buf) != "hello" {
		t.Fatalf("DIRECT: %v", err)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("cancel did not close stream")
	}
	_, recent := s.Connections()
	if len(recent) != 1 || recent[0].Inbound != "TUN" || recent[0].Listener != "utun-demo" || recent[0].Downloaded != 5 {
		t.Fatal(recent)
	}
	// A node with invalid credentials must fail without dialing dst.
	s.mu.Lock()
	s.config = ConnectionConfig{Mode: Global}
	s.mu.Unlock()
	s.TunnelTCP(t.Context(), b, dst)
	ln.(*net.TCPListener).SetDeadline(time.Now().Add(80 * time.Millisecond))
	if c, err := ln.Accept(); err == nil {
		c.Close()
		t.Fatal("proxy failure leaked a direct connection")
	}
	if st := s.Snapshot(); st.Direct != 1 || st.Proxied != 1 || st.Remote != "失败" {
		t.Fatalf("%+v", st)
	}
	if _, err := s.TunnelDNS(t.Context(), "", netip.MustParseAddrPort("192.0.2.1:53"), []byte{0}); err == nil {
		t.Fatal("malformed DNS accepted")
	}
}
