package tui

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"blackbird/internal/core"
	"blackbird/internal/systemproxy"
	"blackbird/internal/vless"
	tea "charm.land/bubbletea/v2"
)

type testController struct {
	session                   *core.ConnectionSession
	external, managed, denied bool
	attempts                  int
}

func (c *testController) Enable(address, token string) error {
	c.attempts++
	st := c.session.Snapshot()
	if !st.Listening || address != st.Address || (st.Remote != "HTTPS 可用" && st.Remote != "无需节点") {
		return errors.New("wrong listener or probe order")
	}
	if c.external && token != "permission" {
		return &systemproxy.Conflict{Token: "permission", Description: "test proxy"}
	}
	c.managed = true
	return nil
}
func (c *testController) Disable() error {
	if c.denied || !c.session.Snapshot().Listening {
		return errors.New("not restored")
	}
	c.managed = false
	return nil
}
func (c *testController) Status() (systemproxy.Status, error) {
	return systemproxy.Status{Active: c.managed, Managed: c.managed}, nil
}

func withSystem(t *testing.T) (*Model, *testController) {
	t.Helper()
	n := core.Node{ID: "selected", Protocol: "VLESS", VLESS: &vless.Config{}}
	data := core.Settings{Mode: core.Global, Selected: n.ID, Subscriptions: []core.Subscription{{ID: "one", Nodes: []core.Node{n}}}}
	session := new(core.ConnectionSession)
	t.Cleanup(session.Stop)
	c := &testController{session: session}
	m := New(t.Context(), data, session, filepath.Join(t.TempDir(), "settings.json"), "127.0.0.1:0")
	m.SetSystemProxy(c, nil)
	m.probe = func(context.Context, core.Node) (time.Duration, error) { return time.Millisecond, nil }
	return m, c
}

func keypress(m *Model, key rune) {
	_, cmd := m.Update(tea.KeyPressMsg{Code: key, Text: string(key)})
	if cmd != nil {
		m.Update(cmd())
	}
}

func TestSystemToggleAndConflict(t *testing.T) {
	m, c := withSystem(t)
	keypress(m, 'p')
	if m.problem == "" || c.attempts != 0 {
		t.Fatal("system enabled without listener")
	}
	keypress(m, 's')
	if !m.status.Listening || c.attempts != 0 {
		t.Fatal("default should be local only")
	}
	c.external = true
	keypress(m, 'p')
	if c.managed || m.dialog != confirmProxy || !strings.Contains(m.View().Content, "test proxy") {
		t.Fatal("missing confirmation")
	}
	keypress(m, 'n')
	if c.managed || m.dialog != none {
		t.Fatal("conflict override")
	}
	keypress(m, 'p')
	keypress(m, 'y')
	if !c.managed || !m.system.status.Active {
		t.Fatal("manual takeover failed", m.problem)
	}
	keypress(m, 'p')
	if c.managed || !m.status.Listening {
		t.Fatal("toggle changed listener")
	}
	keypress(m, 'P')
	keypress(m, 's')
	settings, err := core.Load(m.path)
	if err != nil || !settings.AutoSystemProxy || m.status.Listening {
		t.Fatal("auto preference lost")
	}
	keypress(m, 's')
	if !m.status.Listening || c.managed || m.dialog != none || !strings.Contains(m.problem, "未自动接管") {
		t.Fatal("automatic takeover of another proxy")
	}
}

func TestStopRestoresBeforeDisconnect(t *testing.T) {
	for _, op := range []string{"stop", "delete", "refresh"} {
		t.Run(op, func(t *testing.T) {
			m, c := withSystem(t)
			m.data.AutoSystemProxy = true
			keypress(m, 's')
			if !c.managed {
				t.Fatal("not managed", m.problem)
			}
			c.denied = true
			keypress(m, 's')
			if !m.status.Listening || !c.managed || m.problem == "" {
				t.Fatal("did not keep listener alive after failed restore")
			}
			c.denied = false
			switch op {
			case "stop":
				keypress(m, 's')
			case "delete":
				keypress(m, '1')
				keypress(m, 'd')
				keypress(m, 'y')
			case "refresh":
				_, cmd := m.Update(fetched{sub: core.Subscription{ID: "one"}})
				if cmd == nil {
					t.Fatal("did not restore")
				}
				m.Update(cmd())
			}
			if m.status.Listening || c.managed {
				t.Fatal("did not restore before stopping", m.problem)
			}
		})
	}
}

func TestFailedProbeKeepsLocalOnly(t *testing.T) {
	m, c := withSystem(t)
	m.data.AutoSystemProxy = true
	m.probe = func(context.Context, core.Node) (time.Duration, error) { return 0, errors.New("unreachable") }
	keypress(m, 's')
	if !m.status.Listening || m.status.Remote != "测试失败" || c.attempts != 0 || m.problem == "" {
		t.Fatal("unsafe activation")
	}
}
