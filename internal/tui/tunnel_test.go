package tui

import (
	"strings"
	"testing"

	"blackbird/internal/daemon"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestTunnelConfirmationAndDisplay(t *testing.T) {
	m, _ := demoConsole(t)
	m.remote = new(daemon.Client)
	if cmd := m.key("v"); cmd != nil || m.dialog != none || !strings.Contains(m.problem, "先连接") {
		t.Fatal("tunnel must require a running listener")
	}
	// Local session provides the live status. Never send a privileged RPC.
	if err := m.session.Start(m.data); err != nil {
		t.Fatal(err)
	}
	if cmd := m.key("v"); cmd != nil || m.dialog != confirmTunnel {
		t.Fatal("expected confirmation before enabling")
	}
	for _, w := range []int{48, 80, 120} {
		m.width, m.height = w, 18
		v := m.View().Content
		if lipgloss.Width(v) > w || !strings.Contains(ansi.Strip(v), "UDP") {
			t.Fatalf("warning missing at %d: %s", w, v)
		}
	}
	keypress(m, 'n')
	if m.dialog != none || !m.status.Listening {
		t.Fatal("cancel stopped the listener")
	}
	m.status.TUN = "utun25"
	text := ansi.Strip(m.View().Content)
	if !strings.Contains(text, "utun25") || !strings.Contains(text, "系统代理") {
		t.Fatal("missing independent status fields")
	}
}
