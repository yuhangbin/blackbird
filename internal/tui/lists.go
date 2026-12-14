package tui

import (
	"fmt"
	"time"

	"blackbird/internal/georules"
	tea "charm.land/bubbletea/v2"
)

type listState struct {
	updating bool
	next     time.Time
	failed   bool
}

type listsUpdated struct{ err error }

// Rule downloads are independent of subscription jobs and node selection.
// The store publishes a new snapshot itself, even if the user changes pages.
func (m *Model) checkLists(now time.Time, manual bool) tea.Cmd {
	if c := m.remote; c != nil {
		if !manual || m.lists.updating || c.Rules().Updating {
			return nil
		}
		m.lists.updating = true
		return func() tea.Msg { return listsUpdated{c.Refresh()} }
	}
	store := m.store
	if store == nil || m.lists.updating {
		return nil
	}
	if !manual && now.Before(m.lists.next) {
		return nil
	}
	m.lists.updating = true
	ctx := m.ctx
	return func() tea.Msg { return listsUpdated{store.Update(ctx)} }
}

func (m *Model) listSummary(s *screen) {
	lists := m.lists
	var info georules.Info
	if m.remote != nil {
		r := m.remote.Rules()
		info = r.Info
		lists.updating = lists.updating || r.Updating
		lists.failed = lists.failed || r.Failed
	} else {
		info = m.store.Current().Info()
	}
	text := fmt.Sprintf("随后直连   局域网   GeoSite CN %d   GeoIP CN %d", info.Domains, info.Prefixes)
	if s.w < 55 {
		text = fmt.Sprintf("直连  局域网  国内域名 %d  IP %d", info.Domains, info.Prefixes)
	}
	if info.Domains == 0 {
		text = "CN 名单不可用 · 仅自定义和局域网规则生效"
	}
	s.add(blue.Render(text))
	label := info.Source
	if !info.Checked.IsZero() {
		label += " " + info.Checked.Local().Format("01-02 15:04")
	}
	state := dim.Render("每 24h 更新")
	switch {
	case lists.updating:
		state = gold.Render("更新中…")
	case lists.failed:
		state = gold.Render("更新失败 · 保留原版")
	case info.Domains == 0:
		state = danger.Render("按 r 重试")
	}
	s.add(align(dim.Render("规则库 · "+label), state, s.w))
}
