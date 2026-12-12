package core

import (
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func unavailable(t *testing.T) Node {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	nodes, err := ParseNodes("id", []byte(nodeURI(t, addr)))
	if err != nil {
		t.Fatal(err)
	}
	return nodes[0]
}

func TestRealSOCKSAndFailClosed(t *testing.T) {
	data := strings.Repeat("payload", 32000)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(w, r.Body)
	}))
	defer srv.Close()
	var s ConnectionSession
	cfg := ConnectionConfig{Node: unavailable(t), Mode: Global, Rules: RuleSet{{"IP-CIDR", "127.0.0.0/8", Direct}}}
	if s.Start("0.0.0.0:0", cfg) == nil {
		t.Fatal("public binding accepted")
	}
	if err := s.Start("127.0.0.1:0", cfg); err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	state := s.Snapshot()
	if !state.Listening || state.Remote != "未验证" {
		t.Fatal("premature verification")
	}
	proxy, _ := url.Parse("socks5h://" + state.Address)
	client := http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true}}
	send := func(wantOK bool) {
		t.Helper()
		r, err := client.Post(srv.URL, "application/octet-stream", strings.NewReader(data))
		if err != nil {
			if wantOK {
				t.Fatal(err)
			}
			return
		}
		defer r.Body.Close()
		if !wantOK {
			t.Fatal("unreachable proxy silently fell back to direct")
		}
		b, err := io.ReadAll(r.Body)
		if err != nil || string(b) != data {
			t.Fatal("relay payload mismatch")
		}
	}
	send(false)
	if st := s.Snapshot(); st.Remote != "失败" || st.Direct != 0 || st.LastError == "" {
		t.Fatalf("bad failure state %+v", st)
	}
	cfg.Mode = Rules
	s.Update(cfg)
	send(true)
	if st := s.Snapshot(); st.Uploaded < uint64(len(data)) || st.Downloaded < uint64(len(data)) || st.Remote != "失败" {
		t.Fatalf("direct request affected proxy verification %+v", st)
	}
	// Override the built-in loopback bypass to exercise fail-closed routing.
	cfg.Rules = RuleSet{{"IP-CIDR", "127.0.0.0/8", Proxy}}
	cfg.Node = unavailable(t)
	s.Update(cfg)
	if s.Snapshot().Remote != "未验证" {
		t.Fatal("switch did not reset remote")
	}
	send(false)
	c, err := net.Dial("tcp", state.Address)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Write([]byte{5})
	s.Stop()
	c.SetReadDeadline(time.Now().Add(time.Second))
	if _, err = c.Read(make([]byte, 1)); err == nil {
		t.Fatal("stop left socket open")
	}
	if st := s.Snapshot(); st.Listening || st.Active != 0 || st.Direct != 1 || st.Proxied != 2 {
		t.Fatalf("stop: %+v", st)
	}
	if err := s.Start(state.Address, cfg); err != nil {
		t.Fatal(err)
	}
	if s.Snapshot().Uploaded != 0 {
		t.Fatal("counters not reset")
	}
}

func TestSOCKSRequests(t *testing.T) {
	for _, tt := range []struct {
		packet []byte
		want   string
		code   byte
	}{
		{[]byte{5, 1, 0, 3, 3, 'a', '.', 'b'}, "a.b:443", 0},
		{append([]byte{5, 1, 0, 4}, net.IPv6loopback...), "[::1]:443", 0},
		{[]byte{5, 3, 0, 1}, "", 7},
		{[]byte{5, 1, 0, 9}, "", 8},
	} {
		client, server := net.Pipe()
		client.SetDeadline(time.Now().Add(time.Second))
		done := make(chan error, 1)
		go func() {
			defer server.Close()
			_, addr, err := negotiate(server)
			if addr != tt.want || (err != nil) != (tt.code != 0) {
				t.Errorf("addr=%q err=%v", addr, err)
			}
			if err == nil {
				err = reply(server, 0)
			}
			done <- err
		}()
		client.Write([]byte{5, 1, 0})
		var method [2]byte
		if _, err := io.ReadFull(client, method[:]); err != nil || !bytes.Equal(method[:], []byte{5, 0}) {
			t.Fatal("bad method")
		}
		packet := tt.packet
		if tt.code == 0 {
			packet = binary.BigEndian.AppendUint16(packet, 443)
		}
		for _, b := range packet {
			client.Write([]byte{b})
		}
		var result [10]byte
		if _, err := io.ReadFull(client, result[:]); err != nil || result[1] != tt.code {
			t.Fatal("bad CONNECT response")
		}
		client.Close()
		<-done
	}
}

func TestMieruAuthFailureNeverDialsDestination(t *testing.T) {
	// The selected peer accepts TCP but closes before authenticating. Both
	// supported handshake timings must leave the destination untouched.
	peer, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	destination, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer destination.Close()
	go func() {
		for {
			c, err := peer.Accept()
			if err != nil {
				return
			}
			c.SetDeadline(time.Now().Add(time.Second))
			io.ReadFull(c, make([]byte, 72))
			c.Close()
		}
	}()
	for _, mode := range []string{"HANDSHAKE_STANDARD", "HANDSHAKE_NO_WAIT"} {
		t.Run(mode, func(t *testing.T) {
			_, port, _ := net.SplitHostPort(peer.Addr().String())
			uri := "mierus://user:pass@127.0.0.1?port=" + port + "&protocol=TCP&handshake-mode=" + mode
			nodes, err := ParseNodes("test", []byte(uri))
			if err != nil || len(nodes) != 1 || !nodes[0].Supported() {
				t.Fatal("missing Mieru test node")
			}
			var session ConnectionSession
			if err := session.Start("127.0.0.1:0", ConnectionConfig{Mode: Global, Node: nodes[0]}); err != nil {
				t.Fatal(err)
			}
			defer session.Stop()
			proxy, _ := url.Parse("socks5h://" + session.Snapshot().Address)
			client := http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true}}
			resp, err := client.Get("http://" + destination.Addr().String())
			if err == nil {
				resp.Body.Close()
				t.Fatal("unauthenticated peer accepted")
			}
			if st := session.Snapshot(); st.Direct != 0 || st.Proxied != 1 || st.Remote == "已收响应" {
				t.Fatalf("unexpected status %+v", st)
			}
		})
	}
	destination.(*net.TCPListener).SetDeadline(time.Now().Add(100 * time.Millisecond))
	c, err := destination.Accept()
	if err == nil {
		c.Close()
		t.Fatal("Mieru failure caused a direct connection")
	}
	if e, ok := err.(net.Error); !ok || !e.Timeout() {
		t.Fatalf("unexpected listener error %v", err)
	}
}
