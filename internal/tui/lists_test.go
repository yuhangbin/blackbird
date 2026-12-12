package tui

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"blackbird/internal/core"
	"blackbird/internal/georules"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

func TestListStatusAndRefresh(t *testing.T) {
	dir := t.TempDir()
	s := core.NewConnectionSession(georules.Open(filepath.Join(dir, "rules")))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	m := New(ctx, core.Settings{Mode: core.Rules}, s, filepath.Join(dir, "settings.json"), "127.0.0.1:0")
	m.key("2")
	for _, size := range [][2]int{{48, 15}, {60, 16}, {78, 17}, {105, 29}} {
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		v := m.View().Content
		if lipgloss.Width(v) > size[0] || lipgloss.Height(v) > size[1] || !strings.Contains(v, "内置") || !strings.Contains(v, "更新库") {
			t.Errorf("bad rule layout %v: %s", size, v)
		}
	}
	if !strings.Contains(m.View().Content, "GeoSite CN") || !strings.Contains(m.View().Content, "GeoIP CN") {
		t.Fatal("missing CN categories")
	}
	now := time.Now()
	cmd := m.checkLists(now, false)
	if cmd == nil || m.key("r") != nil || m.busy != "" {
		t.Fatal("refresh should run once without blocking")
	}
	cancel()
	m.Update(cmd())
	if !strings.Contains(m.View().Content, "保留原版") || m.checkLists(now.Add(time.Hour), false) != nil {
		t.Fatal("missing retry guard")
	}
	if m.key("r") == nil {
		t.Fatal("manual refresh ignored")
	}
	m.Update(listsUpdated{})
	if m.checkLists(now.Add(23*time.Hour), false) != nil || m.checkLists(now.Add(25*time.Hour), false) == nil {
		t.Fatal("automatic interval")
	}
}
