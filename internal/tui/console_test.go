package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"blackbird/internal/core"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func demoConsole(t *testing.T) (*Model, *testController) {
	t.Helper()
	m, controller := withSystem(t)
	n := m.data.Current()
	n.Name = "普通节点 A"
	next := n
	next.ID, next.Name = "other", "普通节点 B"
	high := n
	high.ID, high.Name = "six", "Hongkong 11 x6倍计费"
	m.data.Subscriptions[0].Nodes = []core.Node{{ID: "unsupported", Name: "game", Protocol: "SS 2022", Reason: "暂不支持连接"}, n, next, high}
	m.indexNodes()
	return m, controller
}

func runCommand(m *Model, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	msg := cmd()
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, part := range batch {
			runCommand(m, part)
		}
		return
	}
	_, next := m.Update(msg)
	runCommand(m, next)
}

func TestConnectSwitchAndStop(t *testing.T) {
	m, c := demoConsole(t)
	m.data.AutoSystemProxy = true
	attempts := 0
	fail := false
	m.probe = func(ctx context.Context, n core.Node) (time.Duration, error) {
		attempts++
		if fail {
			return 0, errors.New("cannot connect")
		}
		return 13 * time.Millisecond, nil
	}
	runCommand(m, m.key("enter"))
	if attempts != 1 || !c.managed || m.status.Remote != "HTTPS 可用" || m.delays["selected"] != "13 ms" {
		t.Fatal("one validated start required")
	}
	listener := m.status.Address
	keypress(m, 'j')
	if m.node != 1 || m.data.Selected != "selected" {
		t.Fatal("moving cursor changed active route")
	}
	fail = true
	runCommand(m, m.key("enter"))
	if !strings.Contains(m.problem, "仍使用原节点") || m.data.Selected != "selected" || m.status.Remote != "HTTPS 可用" || !c.managed {
		t.Fatal("failed switch broke running proxy")
	}
	fail = false
	pending := m.key("enter")
	m.key("esc")
	runCommand(m, pending)
	if m.job != nil || m.data.Selected != "selected" {
		t.Fatal("late result applied after cancellation")
	}
	runCommand(m, m.key("enter"))
	saved, err := core.Load(m.path)
	if err != nil || saved.Selected != "other" || m.status.Address != listener || !m.status.Listening || !c.managed {
		t.Fatal("switch lost session or selection", err)
	}
	runCommand(m, m.key("enter"))
	if m.status.Listening || c.managed {
		t.Fatal("Enter on current node did not restore and stop")
	}
}

func TestBillingAndBatch(t *testing.T) {
	m, _ := demoConsole(t)
	for _, name := range []string{"香港 ×6", "Premium 2.5x", "10倍流量计费", "x 3 计费"} {
		if !highCost(name) {
			t.Errorf("not identified: %s", name)
		}
	}
	for _, name := range []string{"Hongkong 05.1", "新加坡 1倍", "普通节点", "×0.6"} {
		if highCost(name) {
			t.Errorf("ordinary: %s", name)
		}
	}
	runCommand(m, m.key("t"))
	if len(m.delays) != 2 || m.delays["six"] != "" || m.delays["unsupported"] != "" || m.job != nil {
		t.Fatal("batch tested paid or unsupported nodes")
	}
	m.key("end")
	if m.key("enter") != nil || m.dialog != confirmCost {
		t.Fatal("missing high-rate prompt")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	if m.status.Listening || m.job != nil {
		t.Fatal("cancelled high-rate connection")
	}
	m.key("T")
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runCommand(m, cmd)
	if m.delays["six"] == "" || m.status.Listening {
		t.Fatal("confirmed single probe")
	}
}

func TestNavigationAndMouse(t *testing.T) {
	m, _ := demoConsole(t)
	for _, tc := range []struct {
		k rune
		p page
	}{{'1', subscriptions}, {'2', rules}, {'i', details}, {'i', nodes}, {'u', unsupported}, {'u', nodes}} {
		keypress(m, tc.k)
		if m.page != tc.p {
			t.Fatalf("%c opened %d", tc.k, m.page)
		}
	}
	keypress(m, 'j')
	keypress(m, 'k')
	if m.node != 0 {
		t.Fatal("Vim navigation")
	}
	m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	if m.node != 1 {
		t.Fatal("mouse wheel")
	}
	m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: 5, Y: 6})
	if m.node != 0 {
		t.Fatal("click row")
	}
	m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: m.width - 12, Y: 0})
	if m.data.Mode != core.Rules {
		t.Fatal("click mode")
	}
	m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: m.width - 5, Y: 0})
	if m.data.Mode != core.DirectMode {
		t.Fatal("click direct mode")
	}
	m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: m.width - 19, Y: 0})
	if m.data.Mode != core.Global {
		t.Fatal("click global mode")
	}
	_, cmd := m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: 3, Y: m.height - 1})
	runCommand(m, cmd)
	if m.page != subscriptions {
		t.Fatal("click subscriptions")
	}
}

func TestConsoleDimensions(t *testing.T) {
	m, _ := demoConsole(t)
	m.status = core.Status{Listening: true, Remote: "已收响应", Active: 12, Address: "127.0.0.1:1080"}
	m.detail.items = []core.Connection{{ID: 1, Client: "127.0.0.1:1234", Listener: m.status.Address, Inbound: "SOCKS5", Action: core.Proxy, NodeName: "节点", Peer: "203.0.113.3:443", Destination: "example.org:443", Started: time.Now()}}
	for _, p := range []page{nodes, subscriptions, rules, details, unsupported} {
		m.page = p
		for _, h := range []int{15, 18, 19, 20, 24, 36} {
			for _, w := range []int{48, 54, 60, 72, 80, 120} {
				m.width, m.height = w, h
				v := m.View().Content
				if lipgloss.Height(v) > h || lipgloss.Width(v) > w {
					t.Fatalf("overflow on %d at %dx%d\n%s", p, w, h, v)
				}
				text := ansi.Strip(v)
				for _, label := range []string{"系统代理", "订阅管理", "分流规则", "连接详情", "退出"} {
					if !strings.Contains(text, label) {
						t.Fatalf("%s missing in %dx%d\n%s", label, w, h, text)
					}
				}
				if p == details && !strings.Contains(text, "203.0.113.3:443") {
					t.Fatal("missing endpoint")
				}
			}
		}
	}
}

func TestConnectionSelectionAndAttribution(t *testing.T) {
	m, _ := demoConsole(t)
	m.page = details
	m.detail.items = []core.Connection{{ID: 10}, {ID: 11}}
	m.key("j")
	if m.detail.keep != 11 {
		t.Fatal("detail cursor not pinned")
	}
	pair := "127.0.0.1:55123->127.0.0.1:1080"
	out := fmt.Sprintf("p1\ncblackbird\nn127.0.0.1:1080->127.0.0.1:55123\np2\nccurl\nn%s\n", pair)
	got := clientNames(out, map[string]uint64{pair: 10})
	if len(got) != 1 || got[10] != "curl" {
		t.Fatal(got)
	}
}

func TestConsoleExitKeys(t *testing.T) {
	for _, tc := range []struct {
		key      string
		shutdown bool
	}{{"q", false}, {"Q", true}} {
		m, _ := demoConsole(t)
		if cmd := m.key(tc.key); cmd == nil {
			t.Fatal("missing quit command")
		} else if _, ok := cmd().(tea.QuitMsg); !ok {
			t.Fatal(tc.key)
		}
		if m.ShutdownRequested() != tc.shutdown {
			t.Fatalf("%s shutdown=%v", tc.key, m.ShutdownRequested())
		}
	}
}
