package tui

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"blackbird/internal/core"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestSpeedSampling(t *testing.T) {
	m := new(Model)
	st := core.Status{Listening: true, Started: time.Now()}
	m.updateStatus(st, false)
	// A keypress between ticks may update totals, but must not reset the sample.
	st.Uptime, st.Uploaded, st.Downloaded = 250*time.Millisecond, 512, 1024
	m.updateStatus(st, false)
	st.Uptime, st.Uploaded, st.Downloaded = 500*time.Millisecond, 1024, 2048
	m.updateStatus(st, true)
	if m.speed.up != 2048 || m.speed.down != 4096 {
		t.Fatalf("first sample: %+v", m.speed)
	}
	st.Uptime, st.Uploaded, st.Downloaded = 2*time.Second, 4096, 2048
	m.updateStatus(st, true)
	if m.speed.up != 2048 || m.speed.down != 0 {
		t.Fatalf("delayed refresh: %+v", m.speed)
	}
	st.Uptime += time.Second
	m.updateStatus(st, true)
	if m.speed.up != 0 || m.speed.down != 0 {
		t.Fatal("idle speed")
	}
	st.Started = st.Started.Add(4 * time.Second)
	st.Uptime, st.Uploaded, st.Downloaded = time.Second, 128, 256
	m.updateStatus(st, true)
	if m.speed.up != 128 || m.speed.down != 256 {
		t.Fatal("incorrect new session baseline")
	}
	st.Listening = false
	m.updateStatus(st, false)
	if m.speed != (speedMeter{}) {
		t.Fatal("stop retained speed")
	}
}

func TestSpeedWidths(t *testing.T) {
	m, _ := demoConsole(t)
	m.status.Uploaded, m.status.Downloaded = 1<<30-1, 1<<20-1
	m.speed.up, m.speed.down = 1<<20-1, 1<<30-1
	for _, width := range []int{48, 49, 52, 60, 77, 78, 80, 100} {
		m.width = width
		header := strings.SplitN(ansi.Strip(m.View().Content), "\n", 5)
		line := header[2]
		if strings.Count(line, "/s") != 2 || !strings.Contains(line, "自动开启") || strings.Contains(line, "…") {
			t.Errorf("rates clipped at %d: %s", width, line)
		}
		totals := line + header[3]
		for _, n := range []uint64{m.status.Uploaded, m.status.Downloaded} {
			if !strings.Contains(totals, traffic(n)) {
				t.Errorf("missing total at %d: %s", width, totals)
			}
		}
	}
}

// Run bytes in both directions through the real proxy while the details page
// is open. Keep the tunnel alive for one more tick to check idle behavior.
func TestLiveTrafficSpeed(t *testing.T) {
	m, _ := demoConsole(t)
	m.data.Mode = core.Rules
	m.data.Rules = core.RuleSet{{Type: "IP-CIDR", Value: "127.0.0.0/8", Action: core.Direct}}
	keypress(m, 's')
	dst, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()
	client, err := net.DialTimeout("tcp", m.status.Address, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	deadline := time.Now().Add(4 * time.Second)
	client.SetDeadline(deadline)
	dst.(*net.TCPListener).SetDeadline(deadline)
	fmt.Fprintf(client, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", dst.Addr(), dst.Addr())
	reader := bufio.NewReader(client)
	resp, err := http.ReadResponse(reader, &http.Request{Method: "CONNECT"})
	if err != nil || resp.StatusCode != 200 {
		t.Fatal(err)
	}
	peer, err := dst.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	peer.SetDeadline(deadline)
	m.Update(tea.KeyPressMsg{Code: 'i', Text: "i"})
	transfer := func(w io.Writer, r io.Reader, size int) {
		t.Helper()
		payload := bytes.Repeat([]byte("a"), size)
		if _, err := w.Write(payload); err != nil {
			t.Fatal(err)
		}
		if _, err := io.ReadFull(r, make([]byte, size)); err != nil {
			t.Fatal(err)
		}
	}
	transfer(client, peer, 16384)
	transfer(peer, reader, 32768)
	for m.session.Snapshot().Downloaded < 32768 || m.session.Snapshot().Uploaded < 16384 {
		if time.Now().After(deadline) {
			t.Fatal("missing forwarded bytes")
		}
		time.Sleep(time.Millisecond)
	}
	m.Update(tick(time.Now()))
	if len(m.detail.items) != 1 {
		t.Fatal("missing tunnel")
	}
	id := m.detail.items[0].ID
	for _, speed := range []speedMeter{m.speed, m.detail.speeds[id]} {
		if speed.up == 0 || speed.down == 0 {
			t.Fatalf("missing speed: %+v", speed)
		}
	}
	if text := ansi.Strip(m.View().Content); strings.Count(text, "/s") != 4 || !strings.Contains(text, "16.0 KiB") || !strings.Contains(text, "32.0 KiB") {
		t.Fatal(text)
	}
	m.Update(tick(time.Now()))
	for _, speed := range []speedMeter{m.speed, m.detail.speeds[id]} {
		if speed.up != 0 || speed.down != 0 {
			t.Fatal("idle connection still showing speed")
		}
	}
	keypress(m, 's')
	if m.status.Uploaded != 16384 || m.status.Downloaded != 32768 || len(m.detail.speeds) != 0 {
		t.Fatalf("bad stopped state: %+v", m.status)
	}
	keypress(m, 's')
	if m.speed.up != 0 || m.speed.down != 0 || m.status.Uploaded != 0 || m.status.Downloaded != 0 {
		t.Fatal("stale counters after reconnect")
	}
}
