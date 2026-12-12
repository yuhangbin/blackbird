package tui

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"blackbird/internal/core"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestDirectWithoutSubscription(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	s := new(core.ConnectionSession)
	defer s.Stop()
	m := New(t.Context(), core.Settings{Mode: core.Global}, s, path, "127.0.0.1:0")
	keypress(m, 'm')
	keypress(m, 'm')
	settings, err := core.Load(path)
	if err != nil || settings.Mode != core.DirectMode || settings.Selected != "" {
		t.Fatalf("persisted mode: %v %v", settings.Mode, err)
	}
	for _, width := range []int{48, 80, 120} {
		m.Update(tea.WindowSizeMsg{Width: width, Height: 15})
		v := ansi.Strip(m.View().Content)
		for _, want := range []string{"全局", "规则", "直连", "启动直连", "系统代理"} {
			if !strings.Contains(v, want) {
				t.Fatalf("missing %s in %s", want, v)
			}
		}
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.status.Listening || m.dialog != none || m.job != nil {
		t.Fatal("direct start depended on a node")
	}
	keypress(m, 'P')
	if !m.status.Listening {
		t.Fatal("preferences stopped the listener")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.status.Listening {
		t.Fatal("Enter did not stop direct listener")
	}
	if got := reason(core.Connection{Mode: core.DirectMode, Action: core.Direct}); got != "直连模式" {
		t.Fatal(got)
	}
}

func TestDirectSystemProxyLifecycle(t *testing.T) {
	m, c := demoConsole(t)
	m.probe = func(context.Context, core.Node) (time.Duration, error) {
		t.Fatal("direct mode probed a remote node")
		return 0, nil
	}
	m.data.AutoSystemProxy = true
	m.setMode(core.DirectMode)
	keypress(m, 's')
	if !m.status.Listening || !c.managed {
		t.Fatal("direct auto start failed", m.problem)
	}
	addr := m.status.Address
	keypress(m, 'p')
	if c.managed || !m.status.Listening {
		t.Fatal("could not release system proxy")
	}
	keypress(m, 'p')
	if !c.managed {
		t.Fatal("could not re-enable system proxy")
	}
	keypress(m, '1')
	keypress(m, 'd')
	keypress(m, 'y')
	if !m.status.Listening || m.status.Address != addr || !c.managed || len(m.data.Subscriptions) != 0 {
		t.Fatal("deleting an unused subscription disrupted direct mode")
	}
	c.denied = true
	keypress(m, 'm')
	if !c.managed || !m.status.Listening || m.data.Mode != core.DirectMode || m.problem == "" {
		t.Fatal("failed restore changed the running mode")
	}
	c.denied = false
	keypress(m, 'm')
	if c.managed || m.status.Listening || m.data.Mode != core.Global {
		t.Fatal("direct listener left running with no selected node")
	}
}

func TestDirectKeepsSelection(t *testing.T) {
	m, _ := demoConsole(t)
	keypress(m, 's')
	addr := m.status.Address
	m.session.RecordProbe(m.data.Selected, nil)
	keypress(m, 'm')
	keypress(m, 'm')
	m.session.RecordProbe(m.data.Selected, nil)
	if m.session.Snapshot().Remote != "无需节点" || m.data.Selected != "selected" || m.status.Address != addr || !m.status.Listening {
		t.Fatal("entering direct lost the selection or leaked probe status")
	}
	keypress(m, 'm')
	if m.data.Mode != core.Global || m.data.Selected != "selected" || m.status.Remote != "未验证" || !m.status.Listening || m.status.Address != addr {
		t.Fatal("switch back did not retain listener and node")
	}
}
