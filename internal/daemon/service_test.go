package daemon

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"blackbird/internal/core"
	"blackbird/internal/systemproxy"
)

// All sockets, forwarding and configuration writes are real. Substitute only
// the OS preferences owner so tests never change the host's network settings.
type preferences struct {
	managed, denied, closed atomic.Bool
	recoveries              atomic.Int32
}

func (p *preferences) Recover() error { p.recoveries.Add(1); return nil }
func (p *preferences) Status() (systemproxy.Status, error) {
	return systemproxy.Status{Active: p.managed.Load(), Managed: p.managed.Load()}, nil
}
func (p *preferences) Enable(_ string, token string) error {
	if token != "confirm" {
		return &systemproxy.Conflict{Description: "existing proxy", Token: "confirm"}
	}
	p.managed.Store(true)
	return nil
}
func (p *preferences) Disable() error {
	if p.managed.Load() && p.denied.Load() {
		return errors.New("restore denied")
	}
	p.managed.Store(false)
	return nil
}
func (p *preferences) Close() error                       { p.closed.Store(true); return p.Disable() }
func (*preferences) OfferHelper() bool                    { return false }
func (*preferences) InstallHelper() (bool, string, error) { return false, "", nil }

func startService(t *testing.T) (string, *preferences, context.CancelFunc) {
	t.Helper()
	dir := t.TempDir()
	file := filepath.Join(dir, "settings.json")
	path, err := SocketPath(file)
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(file, "127.0.0.1:0", dir)
	if err != nil {
		t.Fatal(err)
	}
	sys := new(preferences)
	s.system = sys
	s.next = time.Now().Add(time.Hour)
	ctx, cancel := context.WithCancel(t.Context())
	finished := make(chan error, 1)
	go func() { finished <- s.Serve(ctx, path) }()
	t.Cleanup(func() {
		sys.denied.Store(false)
		cancel()
		select {
		case err := <-finished:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(4 * time.Second):
			t.Error("service did not exit")
		}
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Error("socket not removed")
		}
		os.Remove(path + ".lock")
	})
	return path, sys, cancel
}

func connect(t *testing.T, path string) *Client {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		c, err := Dial(path)
		if err == nil {
			t.Cleanup(func() { c.Close() })
			return c
		}
		if !errors.Is(err, ErrOffline) || time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(time.Millisecond)
	}
}

func directConsole(t *testing.T, path string) *Client {
	t.Helper()
	c := connect(t, path)
	initial, err := c.Attach("")
	if err != nil {
		t.Fatal(err)
	}
	initial.Settings.Mode = core.DirectMode
	if err := c.Save(initial.Settings); err != nil {
		t.Fatal(err)
	}
	if err := c.Start(initial.Settings); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestDetachPreservesTunnelAndCounters(t *testing.T) {
	path, _, _ := startService(t)
	console := directConsole(t, path)
	first := console.Snapshot()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	listener.(*net.TCPListener).SetDeadline(time.Now().Add(4 * time.Second))
	client, err := net.DialTimeout("tcp", first.Address, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	client.SetDeadline(time.Now().Add(4 * time.Second))
	fmt.Fprintf(client, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", listener.Addr(), listener.Addr())
	remote, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer remote.Close()
	remote.SetDeadline(time.Now().Add(4 * time.Second))
	r := bufio.NewReader(client)
	if line, err := r.ReadString('\n'); err != nil || !strings.Contains(line, " 200 ") {
		t.Fatal(line, err)
	}
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if line == "\r\n" {
			break
		}
	}
	console.Close()
	client.Write([]byte("before"))
	buf := make([]byte, 6)
	if _, err = io.ReadFull(remote, buf); err != nil || string(buf) != "before" {
		t.Fatal(string(buf), err)
	}
	other := connect(t, path)
	initial, err := other.Attach("")
	if err != nil || initial.Settings.Mode != core.DirectMode {
		t.Fatal(err)
	}
	remote.Write([]byte("return"))
	if _, err = io.ReadFull(r, buf); err != nil || string(buf) != "return" {
		t.Fatal(string(buf), err)
	}
	st, err := other.Inspect()
	if err != nil || st.Proxy.Uploaded != 6 || st.Proxy.Downloaded != 6 || !st.Proxy.Started.Equal(first.Started) || st.Proxy.Direct != 1 {
		t.Fatalf("lost session: %+v, %v", st, err)
	}
	active, _ := other.Connections()
	if len(active) != 1 || active[0].Destination != listener.Addr().String() {
		t.Fatal(active)
	}
	if err := other.Stop(); err != nil {
		t.Fatal(err)
	}
	if other.Snapshot().Listening {
		t.Fatal("listener survived disconnect")
	}
	if err := other.Shutdown(); err != nil {
		t.Fatal(err)
	}
}

func TestShutdownRestoresBeforeStopping(t *testing.T) {
	path, sys, _ := startService(t)
	ui := directConsole(t, path)
	addr := ui.Snapshot().Address
	var conflict *systemproxy.Conflict
	if err := ui.Enable(addr, ""); !errors.As(err, &conflict) {
		t.Fatal(err)
	}
	if err := ui.Enable(addr, conflict.Token); err != nil {
		t.Fatal(err)
	}
	ui.Close()
	c := connect(t, path)
	status, err := c.Inspect()
	if err != nil || !status.System.Active || sys.recoveries.Load() != 1 {
		t.Fatal(status, err)
	}
	sys.denied.Store(true)
	if err := c.Shutdown(); err == nil || !strings.Contains(err.Error(), "restore denied") {
		t.Fatal(err)
	}
	if !c.Snapshot().Listening || sys.closed.Load() {
		t.Fatal("restoration failure orphaned the system proxy")
	}
	sys.denied.Store(false)
	if err := c.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if sys.managed.Load() {
		t.Error("still owns system proxy")
	}
	if conn, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
		conn.Close()
		t.Error("listener still active")
	}
}

func TestSingleOwnerAndSignalCleanup(t *testing.T) {
	path, sys, cancel := startService(t)
	c := directConsole(t, path)
	if info, err := os.Lstat(path); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal(info, err)
	}
	if _, _, err := bind(path); !errors.Is(err, ErrRunning) {
		t.Fatal(err)
	}
	second := connect(t, path)
	if _, err := second.Attach(""); err == nil {
		t.Fatal("concurrent editor attached")
	}
	if err := second.Stop(); err == nil {
		t.Fatal("unattached client changed session")
	}
	if err := c.Enable(c.Snapshot().Address, "confirm"); err != nil {
		t.Fatal(err)
	}
	cancel()
	deadline := time.Now().Add(2 * time.Second)
	for !sys.closed.Load() || sys.managed.Load() {
		if time.Now().After(deadline) {
			t.Fatal("signal did not restore")
		}
		time.Sleep(time.Millisecond)
	}
	c.Snapshot()
	select {
	case <-c.Done():
	case <-time.After(time.Second):
		t.Fatal("did not observe EOF")
	}
}

func TestStaleSocketAndPathCollision(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "blackbird-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "service.sock")
	if _, err := Dial(path); !errors.Is(err, ErrOffline) {
		t.Fatal(err)
	}
	l, lock, err := bind(path)
	if err != nil {
		t.Fatal(err)
	}
	l.SetUnlinkOnClose(false)
	l.Close()
	lock.Close()
	if _, err := Dial(path); !errors.Is(err, ErrOffline) {
		t.Fatal(err)
	}
	l, lock, err = bind(path)
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
	lock.Close()
	if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := bind(path); err == nil {
		t.Fatal("overwrote a regular file")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "keep" {
		t.Fatal(err)
	}
}
