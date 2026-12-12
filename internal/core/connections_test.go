package core

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestConnectionSnapshots(t *testing.T) {
	s, addr := localMixed(t)
	dest, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer dest.Close()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(4 * time.Second))
	fmt.Fprintf(c, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", dest.Addr(), dest.Addr())
	reader := bufio.NewReader(c)
	if res, err := http.ReadResponse(reader, &http.Request{Method: "CONNECT"}); err != nil || res.StatusCode != 200 {
		t.Fatal(err)
	}
	dest.(*net.TCPListener).SetDeadline(time.Now().Add(time.Second))
	peer, err := dest.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	peer.SetDeadline(time.Now().Add(3 * time.Second))
	live, recent := s.Connections()
	if len(live) != 1 || len(recent) != 0 {
		t.Fatalf("live=%v recent=%v", live, recent)
	}
	link := live[0]
	if link.Client != c.LocalAddr().String() || link.Listener != addr || link.Local != peer.RemoteAddr().String() ||
		link.Peer != dest.Addr().String() || link.Destination != link.Peer || link.Inbound != "CONNECT" || link.Action != Direct ||
		link.Mode != Rules || link.Rule.String() != "IP-CIDR,127.0.0.0/8,DIRECT" || link.NodeID != "" {
		t.Fatalf("route: %+v", link)
	}

	cfg := ConnectionConfig{Node: unavailable(t), Mode: Global}
	s.Update(cfg)
	io.WriteString(c, "payload")
	if _, err = io.ReadFull(peer, make([]byte, 7)); err != nil {
		t.Fatal(err)
	}
	io.WriteString(peer, "response")
	if _, err = io.ReadFull(reader, make([]byte, 8)); err != nil {
		t.Fatal(err)
	}
	live[0].Client = "changed"
	live, _ = s.Connections()
	if len(live) != 1 || live[0].ID != link.ID || live[0].Client != link.Client || live[0].Mode != Rules ||
		live[0].Uploaded != 7 || live[0].Downloaded != 8 || live[0].Action != Direct {
		t.Fatalf("changed stream: %+v", live)
	}

	for range RecentLimit + 3 {
		if _, err = s.open(t.Context(), link.Client, "SOCKS5", "example.org", "example.org:443"); err == nil {
			t.Fatal("bad node accepted")
		}
	}
	live, recent = s.Connections()
	if len(live) != 1 || len(recent) != RecentLimit || !recent[0].DialFailed || recent[0].NodeID != cfg.Node.ID ||
		recent[0].Action != Proxy || recent[0].ID <= recent[1].ID || recent[0].Ended.IsZero() || s.Snapshot().Active != 1 {
		t.Fatal("failed dials not released or history unbounded")
	}
	s.Stop()
	live, recent = s.Connections()
	if len(live)+len(recent) != 0 {
		t.Fatal("connection metadata retained after stop")
	}
}

func TestLeavingDirectDoesNotFallBack(t *testing.T) {
	origin, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer origin.Close()
	var s ConnectionSession
	cfg := ConnectionConfig{Mode: DirectMode, Node: unavailable(t)}
	if err = s.Start("127.0.0.1:0", cfg); err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	dial := func() (*outbound, error) {
		return s.open(t.Context(), "127.0.0.1:10000", "CONNECT", "127.0.0.1", origin.Addr().String())
	}
	direct, err := dial()
	if err != nil {
		t.Fatal(err)
	}
	defer direct.Close()
	cfg.Mode = Global
	s.Update(cfg)
	if c, err := dial(); err == nil {
		c.Close()
		t.Fatal("unreachable global node fell back to direct")
	}
	live, recent := s.Connections()
	if len(live) != 1 || live[0].Mode != DirectMode || live[0].NodeID != "" || live[0].Action != Direct ||
		len(recent) != 1 || recent[0].Mode != Global || recent[0].Action != Proxy || !recent[0].DialFailed {
		t.Fatal("mode change misreported an existing or new route")
	}
}

func TestProbeRejectsImplicitDirect(t *testing.T) {
	for _, action := range []Action{Proxy, ""} {
		if _, err := ExitIP(t.Context(), Node{}, action); err == nil || strings.Contains(err.Error(), "https://") {
			t.Errorf("expected refusal before making a request, got %v", err)
		}
	}
}
