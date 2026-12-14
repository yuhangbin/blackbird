package tui

import tea "charm.land/bubbletea/v2"

type tunnelChanged struct {
	enable bool
	err    error
}

func (m *Model) changeTunnel(enable bool) tea.Cmd {
	client := m.remote
	m.busy = "正在关闭 TUN"
	if enable {
		m.busy = "正在验证连接并启动 TUN"
	}
	return func() tea.Msg { return tunnelChanged{enable, client.Tunnel(enable)} }
}
