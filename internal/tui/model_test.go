package tui

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"blackbird/internal/core"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

func TestRefreshFailureAndPrivateInput(t *testing.T) {
	file := filepath.Join(t.TempDir(), "config.json")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintln(w, "hy2://test@example.org:443#Test")
	}))
	defer server.Close()
	m := New(t.Context(), core.Settings{Mode: core.Global}, new(core.ConnectionSession), file, core.DefaultListen)
	m.key("a")
	m.input.SetValue(server.URL + "/feed?token=private")
	if strings.Contains(m.View().Content, "private") {
		t.Fatal("URL visible in input")
	}
	m.Update(m.submit()())
	if len(m.data.Subscriptions) != 1 || len(m.subscription().Nodes) != 1 {
		t.Fatal("fetch failed")
	}
	m.key("enter")
	if m.data.Selected != "" {
		t.Fatal("unsupported node selected")
	}
	before, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	server.Close()
	m.Update(m.key("r")())
	after, err := os.ReadFile(file)
	if err != nil || !bytes.Equal(before, after) || len(m.subscription().Nodes) != 1 || m.problem == "" {
		t.Fatal("refresh damaged the configuration")
	}
	if strings.Contains(m.View().Content, "private") {
		t.Fatal("URL visible in error")
	}
	m.key("1")
	m.key("d")
	m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	if len(m.data.Subscriptions) != 0 {
		t.Fatal("delete failed")
	}
}

func TestRulesAndLayout(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	m := New(t.Context(), core.Settings{Mode: core.Global}, new(core.ConnectionSession), path, core.DefaultListen)
	m.key("2")
	for _, r := range []string{"DOMAIN,example.org,DIRECT", "DOMAIN-SUFFIX,example.org,PROXY"} {
		m.key("a")
		m.input.SetValue(r)
		m.submit()
	}
	m.key("K")
	m.key("m")
	got, err := core.Load(path)
	if err != nil || got.Mode != core.Rules || len(got.Rules) != 2 || got.Rules[0].Action != core.Proxy {
		t.Fatal("rule persistence")
	}
	for _, w := range []int{48, 64, 80, 120} {
		m.Update(tea.WindowSizeMsg{Width: w, Height: 18})
		view := m.View()
		if !view.AltScreen || lipgloss.Height(view.Content) > 18 || lipgloss.Width(view.Content) > w {
			t.Errorf("overflow at %d", w)
		}
	}
}
