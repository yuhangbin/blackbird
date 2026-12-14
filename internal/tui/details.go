package tui

import (
	"context"
	"fmt"
	"net"
	"os/exec"
	"strings"
	"time"
	"unicode"

	"blackbird/internal/core"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

type processes map[uint64]string
type exitResult struct {
	id  uint64
	ip  string
	err error
}
type detailState struct {
	items      []core.Connection
	speeds     map[uint64]speedMeter
	cursor     int
	keep       uint64
	apps       processes
	lookup     bool
	nextLookup time.Time
	exit       exitResult
	cancelExit context.CancelFunc
}

func (d *detailState) reset() {
	if d.cancelExit != nil {
		d.cancelExit()
	}
	*d = detailState{}
}

func (m *Model) refreshDetails(now time.Time) tea.Cmd {
	d := &m.detail
	active, recent := m.session.Connections()
	// Track only live IDs. Reordering the list must not mix two streams.
	speeds := make(map[uint64]speedMeter, len(active))
	sampled := time.Now()
	for _, c := range active {
		rate := d.speeds[c.ID]
		rate.sample(sampled, c.Uploaded, c.Downloaded)
		speeds[c.ID] = rate
	}
	d.speeds = speeds
	d.items = append(active, recent...)
	d.cursor = 0
	known := make(processes)
	unknown := make(map[string]uint64)
	var listener string
	for i, c := range d.items {
		if c.ID == d.keep {
			d.cursor = i
		}
		if name := d.apps[c.ID]; name != "" {
			known[c.ID] = name
		} else if c.Ended.IsZero() && c.Inbound != "TUN" && c.Inbound != "TUN DNS" {
			listener = c.Listener
			unknown[c.Client+"->"+c.Listener] = c.ID
		}
	}
	d.apps = known
	if len(unknown) == 0 || d.lookup || now.Before(d.nextLookup) {
		return nil
	}
	// One lookup for the listener, never a new process per connection.
	_, port, err := net.SplitHostPort(listener)
	if err != nil {
		return nil
	}
	d.lookup = true
	d.nextLookup = now.Add(2 * time.Second)
	ctx := m.ctx
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		defer cancel()
		out, err := exec.CommandContext(ctx, "lsof", "-nP", "-a", "-iTCP:"+port, "-sTCP:ESTABLISHED", "-Fpcn").Output()
		if err != nil {
			return processes{}
		}
		return clientNames(string(out), unknown)
	}
}

// Match the full client-side socket pair. Never use the proxy's own
// listener-side process or attribute another process to a recycled port.
func clientNames(out string, clients map[string]uint64) processes {
	found := make(processes)
	var name string
	for line := range strings.SplitSeq(out, "\n") {
		if len(line) < 2 {
			continue
		}
		switch line[0] {
		case 'p':
			name = ""
		case 'c':
			name = strings.Map(func(r rune) rune {
				if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
					return -1
				}
				return r
			}, line[1:])
		case 'n':
			if id, ok := clients[line[1:]]; ok && name != "" {
				found[id] = name
			}
		}
	}
	return found
}

func (m *Model) testExit() tea.Cmd {
	d := &m.detail
	if len(d.items) == 0 || d.cancelExit != nil {
		return nil
	}
	c := d.items[d.cursor]
	var n core.Node
	if c.Action == core.Proxy {
		data := m.data
		data.Selected = c.NodeID
		n = data.Current()
		if !n.Supported() {
			m.problem = "原节点已移除，无法探测"
			return nil
		}
	}
	d.keep = c.ID
	d.exit = exitResult{id: c.ID}
	ctx, cancel := context.WithCancel(m.ctx)
	d.cancelExit = cancel
	return func() tea.Msg {
		defer cancel()
		ip, err := m.exitIP(ctx, n, c.Action)
		return exitResult{id: c.ID, ip: ip, err: err}
	}
}

func routeLabel(action core.Action) string {
	if action == core.Direct {
		return blue.Render(string(action))
	}
	return accent.Render(string(action))
}
func reason(c core.Connection) string {
	switch {
	case c.Mode == core.Global:
		return "全局模式"
	case c.Mode == core.DirectMode:
		return "直连模式"
	case c.Rule.Type != "":
		return c.Rule.Type + " · " + c.Rule.Value
	default:
		return "未匹配 · 默认代理"
	}
}
func (m *Model) connections(s *screen) {
	d := &m.detail
	count := len(d.items)
	var proxied, direct int
	for _, c := range d.items {
		if !c.Ended.IsZero() {
			break
		}
		if c.Action == core.Proxy {
			proxied++
		} else {
			direct++
		}
	}
	index := fmt.Sprintf("%d / %d", min(count, d.cursor+1), count)
	s.add(align(fmt.Sprintf("连接详情  %s  %s  %s", accent.Render(fmt.Sprintf("%d 代理", proxied)), blue.Render(fmt.Sprintf("%d 直连", direct)), dim.Render(fmt.Sprintf("%d 最近", count-proxied-direct))), index, s.w))
	compact := m.height < 20
	if count == 0 {
		s.add("")
		if !m.status.Listening {
			s.add(dim.Render("尚未启动 · 按 Esc 返回节点列表连接"))
		} else {
			s.add(dim.Render("等待应用通过 " + m.status.Address + " 访问网络"))
		}
		s.add("")
		s.add("系统代理  " + m.system.status.Detail)
		if m.status.LastError != "" {
			s.add(danger.Render("最近错误 · " + m.status.LastError))
		}
		for len(s.lines) < m.height-5 {
			s.add("")
		}
		m.info(s)
		return
	}
	w := s.w - 2
	cols := func(client, dest, inbound, status, action string) string {
		if w < 58 {
			return field(client, 9) + field(dest, w-23) + field(status, 8) + action
		}
		return field(client, 15) + field(dest, w-41) + field(inbound, 10) + field(status, 10) + action
	}
	if !compact {
		s.add(dim.Render("  " + cols("应用 / 端口", "目标地址", "入口", "状态", "分流")))
	}
	n := m.rows()
	first := min(max(0, d.cursor-n/2), max(0, count-n))
	for i := first; i < first+n; i++ {
		if i >= count {
			s.add("")
			continue
		}
		c := d.items[i]
		app := d.apps[c.ID]
		if app == "" {
			_, port, _ := net.SplitHostPort(c.Client)
			app = ":" + port
		}
		status := "活跃"
		switch {
		case c.DialFailed:
			status = danger.Render("失败")
		case !c.Ended.IsZero():
			status = dim.Render("已结束")
		case c.Peer == "":
			status = gold.Render("拨号中")
		}
		s.row(i, d.cursor == i, cols(app, c.Destination, c.Inbound, status, routeLabel(c.Action)))
	}
	c := d.items[d.cursor]
	if !compact {
		s.bar()
	}
	stats := "↑ " + Traffic(c.Uploaded) + "  ↓ " + Traffic(c.Downloaded)
	s.add(align(routeLabel(c.Action)+"  "+reason(c), stats, s.w))
	hop := func(mark, label, desc, addr string) {
		if addr == "" {
			addr = "—"
		}
		title := dim.Render(mark+" ") + field(label, 10)
		s.add(align(title+desc, addr, s.w))
	}
	hop("●", "客户端", d.apps[c.ID], c.Client)
	hop("│", "本地入口", c.Inbound, c.Listener)
	hop("│", "本机出站", "TCP", c.Local)
	if c.Action == core.Proxy {
		hop("│", "代理节点", c.NodeName+" · "+c.Protocol, c.Peer)
	} else {
		hop("│", "直连对端", "DIRECT", c.Peer)
	}
	hop("╰", "目标服务", "", c.Destination)
	info := "独立出口探测 · 按 e"
	if c.Ended.IsZero() {
		info = "本连接速率"
	}
	if d.exit.id == c.ID {
		switch {
		case d.cancelExit != nil:
			info = "正在探测出口…"
		case d.exit.err != nil:
			info = "出口探测失败 · " + d.exit.err.Error()
		default:
			info = "独立探测出口 · " + d.exit.ip
		}
	}
	if m.problem != "" {
		info = m.problem
	} else if m.busy != "" {
		info = m.busy
	}
	duration := time.Since(c.Started)
	if !c.Ended.IsZero() {
		duration = c.Ended.Sub(c.Started)
	}
	when := c.Started.Format("15:04:05") + " · " + duration.Round(time.Millisecond).String()
	right := dim.Render(when)
	if c.Ended.IsZero() {
		right = d.speeds[c.ID].label(32)
	}
	if lipgloss.Width(info)+lipgloss.Width(right)+2 > s.w {
		right = ""
	}
	s.add(align(dim.Render(info), right, s.w))
	if !compact {
		switch {
		case m.notice != "":
			s.add(accent.Render(m.notice))
		case m.status.LastError != "":
			s.add(danger.Render("最近错误 · " + m.status.LastError))
		default:
			system := "系统代理 · " + m.system.status.Detail
			if c.Ended.IsZero() && lipgloss.Width(system)+lipgloss.Width(when)+2 <= s.w {
				system = align(system, when, s.w)
			}
			s.add(dim.Render(system))
		}
	}
}
