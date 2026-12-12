package tui

import (
	"fmt"
	"time"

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
	store := m.session.RuleStore()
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
	info := m.session.RuleStore().Current().Info()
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
	case m.lists.updating:
		state = gold.Render("更新中…")
	case m.lists.failed:
		state = gold.Render("更新失败 · 保留原版")
	case info.Domains == 0:
		state = danger.Render("按 r 重试")
	}
	s.add(align(dim.Render("规则库 · "+label), state, s.w))
}
