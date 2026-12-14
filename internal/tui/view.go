package tui

import (
	"fmt"
	"strings"
	"time"

	"blackbird/internal/core"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

var (
	accent    = lipgloss.NewStyle().Foreground(lipgloss.Color("#53D8C2")).Bold(true)
	dim       = lipgloss.NewStyle().Foreground(lipgloss.Color("#8996AC"))
	danger    = lipgloss.NewStyle().Foreground(lipgloss.Color("#F98983"))
	gold      = lipgloss.NewStyle().Foreground(lipgloss.Color("#F9BD6C"))
	heading   = lipgloss.NewStyle().Bold(true)
	active    = lipgloss.NewStyle().Foreground(lipgloss.Color("#111B28")).Background(lipgloss.Color("#76E0CB")).Bold(true)
	highlight = lipgloss.NewStyle().Foreground(lipgloss.Color("#E1F5FD")).Background(lipgloss.Color("#223648"))
)

func field(s string, width int) string {
	if width <= 0 {
		return ""
	}
	s = ansi.Truncate(s, width, "…")
	return s + strings.Repeat(" ", max(0, width-lipgloss.Width(s)))
}

func Traffic(n uint64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	v := float64(n)
	for _, unit := range []string{"KiB", "MiB", "GiB", "TiB", "PiB", "EiB"} {
		v /= 1024
		if v < 1024 {
			return fmt.Sprintf("%.1f %s", v, unit)
		}
	}
	return ""
}

func speedText(arrow string, rate uint64) string {
	value := Traffic(rate) + "/s"
	if rate > 0 {
		value = accent.Render(value)
	}
	return arrow + " " + value
}

func (r speedMeter) label(width int) string {
	up, down := speedText("↑", r.up), speedText("↓", r.down)
	if width < 30 {
		up = strings.ReplaceAll(up, " ", "")
		down = strings.ReplaceAll(down, " ", "")
	}
	return field(up, min(16, width/2)) + down
}
func uptime(d time.Duration) string {
	n := int(d.Seconds())
	return fmt.Sprintf("%02d:%02d:%02d", n/3600, n/60%60, n%60)
}

var (
	blue     = lipgloss.NewStyle().Foreground(lipgloss.Color("#7EB8FF"))
	capStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("#C3D1DF")).Background(lipgloss.Color("#29374B"))
)

// Render labels and their mouse targets together using terminal cell widths.
type hit struct {
	y, from, to int
	key         string
	row         int
}
type screen struct {
	w     int
	lines []string
	hits  []hit
}

func (s *screen) add(line string) {
	s.lines = append(s.lines, "  "+ansi.Truncate(line, s.w, "…"))
}
func (s *screen) bar() { s.add(dim.Render(strings.Repeat("─", s.w))) }
func (s *screen) hit(x, width int, key string) {
	s.hits = append(s.hits, hit{y: len(s.lines), from: x + 2, to: x + 2 + width, key: key})
}
func (s *screen) row(i int, selected bool, text string) {
	s.hits = append(s.hits, hit{y: len(s.lines), from: 2, to: s.w + 2, row: i})
	if selected {
		s.add(highlight.Render(field("❯ "+ansi.Strip(text), s.w)))
		return
	}
	s.add("  " + text)
}
func (m *Model) click(x, y int) tea.Cmd {
	for _, zone := range m.layout().hits {
		if y != zone.y || x < zone.from || x >= zone.to {
			continue
		}
		m.problem, m.notice = "", ""
		if zone.key != "" {
			return m.key(zone.key)
		}
		pos, n := m.cursor()
		if zone.row < n && m.busy == "" {
			*pos = zone.row
			if m.page == details {
				m.detail.keep = m.detail.items[*pos].ID
			}
		}
		break
	}
	return nil
}
func align(left, right string, w int) string {
	return field(left, w-lipgloss.Width(right)) + right
}

type button struct{ key, label string }

func (s *screen) buttons(buttons []button) {
	var parts []string
	total := 0
	for _, b := range buttons {
		total += lipgloss.Width(b.label)
	}
	gap := min(4, max(1, (s.w-total)/max(1, len(buttons)-1)))
	x := 0
	for i, b := range buttons {
		if i > 0 {
			if i == len(buttons)-1 && i >= 2 {
				gap = max(gap, s.w-x-lipgloss.Width(b.label))
			}
			x += gap
			parts = append(parts, strings.Repeat(" ", gap))
		}
		size := lipgloss.Width(b.label)
		s.hit(x, size, b.key)
		parts = append(parts, b.label)
		x += size
	}
	s.add(strings.Join(parts, ""))
}
func (s *screen) shortcut(key, label string) button {
	display := key
	if key == "enter" {
		display = "Enter"
	}
	if key == "esc" {
		display = "Esc"
	}
	if s.w < 56 {
		if key == "enter" {
			display = "↵"
		}
		return button{key, accent.Render(display) + " " + label}
	}
	return button{key, capStyle.Render(" "+display+" ") + " " + label}
}

func (m *Model) rows() int {
	if m.page == rules {
		return max(1, m.height-13)
	}
	if m.page == details {
		if m.height < 20 {
			return max(1, m.height-14)
		}
		return max(1, m.height-19)
	}
	return max(1, m.height-11)
}
func (m *Model) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	v.WindowTitle = "Blackbird · HTTP / SOCKS5"
	v.MouseMode = tea.MouseModeCellMotion
	return v
}
func (m *Model) render() string { return strings.Join(m.layout().lines, "\n") }

func (m *Model) layout() screen {
	s := screen{w: m.width - 4}
	if m.width < 48 || m.height < 15 {
		s.lines = []string{ansi.Truncate(" Blackbird · 请放大终端至 48 × 15 以上", max(m.width, 1), "…")}
		return s
	}
	m.header(&s)
	if m.dialog != none {
		m.prompt(&s)
		return s
	}
	if m.page == details {
		m.connections(&s)
	} else {
		m.list(&s)
	}
	compact := m.page == details && m.height < 20
	if !compact {
		s.bar()
	}
	m.actions(&s)
	if !compact {
		s.bar()
	}
	m.navigation(&s)
	return s
}

func (m *Model) header(s *screen) {
	st := m.status
	addr, local, remote := m.listen, dim.Render("○ 未连接"), dim.Render("未监听")
	if st.Listening {
		addr = st.Address
		local, remote = gold.Render("◉ 监听中"), gold.Render(st.Remote)
		switch st.Remote {
		case "HTTPS 可用", "已收响应":
			local, remote = accent.Render("● 已连接"), accent.Render(st.Remote)
		case "失败", "测试失败":
			remote = danger.Render(st.Remote)
		}
	}
	name := m.data.Current().Name
	if name == "" {
		name = "未选节点"
	}
	if m.data.Mode == core.DirectMode {
		name = "本机直连"
		if st.Listening {
			local = blue.Render("● 监听中")
			remote = blue.Render(st.Remote)
		}
	}
	if m.job != nil && m.job.connect {
		local = gold.Render("◌ 验证中")
		if !st.Listening {
			name = m.job.queue[0].Name
		}
	}
	brand := ""
	if s.w >= 64 {
		brand = heading.Render("BLACKBIRD") + "  "
	}
	mode := ""
	x := s.w
	for i := len(modes) - 1; i >= 0; i-- {
		option := modes[i]
		style := dim
		if m.data.Mode == option.mode {
			style = active
		}
		label := style.Render(" " + option.label + " ")
		width := lipgloss.Width(label)
		x -= width
		s.hit(x, width, string(option.mode))
		mode = " " + label + mode
		x--
	}
	s.hit(x-3, 3, "m")
	mode = capStyle.Render(" m ") + mode
	s.add(align(brand+local+"  "+heading.Render(name), mode, s.w))
	sys := m.system.status
	label := dim.Render("关闭")
	switch {
	case m.system.changing:
		label = gold.Render("切换")
	case sys.Active && sys.Helper:
		label = accent.Render("开启 · Helper")
	case sys.Active:
		label = accent.Render("开启")
	case sys.Managed:
		label = gold.Render("异常")
	case sys.External:
		label = gold.Render("外部")
	case sys.Detail == "检查中":
		label = dim.Render("检查")
	case sys.Unavailable:
		label = gold.Render("不可用")
	}
	system := capStyle.Render(" p ") + " 系统代理 " + label
	tunnel := dim.Render("TUN")
	if st.TUN != "" {
		tunnel = accent.Render(st.TUN)
	}
	if st.TUNError != "" {
		tunnel = gold.Render("TUN !")
	}
	toggle := capStyle.Render(" v ") + " " + tunnel + "  "
	s.hit(s.w-lipgloss.Width(system+toggle), lipgloss.Width(toggle), "v")
	s.hit(s.w-lipgloss.Width(system), lipgloss.Width(system), "p")
	system = toggle + system
	endpoint := dim.Render(addr) + "  " + remote
	wide := s.w >= 74
	if wide {
		endpoint += "   " + uptime(st.Uptime)
		counts := fmt.Sprintf("   PROXY %d  DIRECT %d", st.Proxied, st.Direct)
		if lipgloss.Width(endpoint+counts+system) < s.w {
			endpoint += dim.Render(counts)
		}
	}
	s.add(align(endpoint, system, s.w))
	auto := "关"
	if m.data.AutoSystemProxy {
		auto = "开"
	}
	pref := capStyle.Render(" P ") + " 自动开启  " + auto + " "
	s.hit(s.w-lipgloss.Width(pref), lipgloss.Width(pref), "P")
	if wide {
		up := speedText("↑", m.speed.up) + dim.Render(" ("+Traffic(st.Uploaded)+")")
		down := speedText("↓", m.speed.down) + dim.Render(" ("+Traffic(st.Downloaded)+")")
		s.add(align(field(up, 28)+down, pref, s.w))
		s.bar()
	} else {
		// On small terminals use the divider for totals, keeping the same
		// number of rows and all navigation controls visible.
		rates := m.speed.label(s.w - lipgloss.Width(pref) - 1)
		s.add(align(rates, pref, s.w))
		totals := fmt.Sprintf("累计 ↑ %s  ↓ %s", Traffic(st.Uploaded), Traffic(st.Downloaded))
		clock := uptime(st.Uptime)
		fill := max(0, s.w-lipgloss.Width(totals)-len(clock)-2)
		s.add(dim.Render(totals + " " + strings.Repeat("─", fill) + " " + clock))
	}
}

func (m *Model) list(s *screen) {
	pos, count := m.cursor()
	title, cols, empty := "", "", ""
	w := s.w - 2
	switch m.page {
	case nodes:
		title = fmt.Sprintf("节点  %d 个兼容", count)
		if sub := m.subscription(); sub.ID != "" {
			title += "  ·  " + sub.Label()
		}
		cols = nodeFields(w, "节点名称", "协议", "状态", "延迟")
		empty = "按 a 添加订阅，输入时将隐藏 URL"
		if len(m.incompatible) > 0 {
			empty = "无兼容节点 · 按 u 查看不支持的节点"
		}
		if m.data.Mode == core.DirectMode {
			empty = "直连无需订阅 · 按 Enter 启动或停止监听"
		}
	case unsupported:
		title = "暂不支持的节点"
		cols = field("节点名称", w/2) + field("协议", 14) + "原因"
	case subscriptions:
		title = "订阅管理"
		cols = field("订阅来源", w-24) + field("节点数", 9) + "最后更新"
		empty = "按 a 添加订阅"
	case rules:
		title = "自定义规则优先  ·  默认 PROXY"
		cols = field("类型", 15) + field("匹配值", w-22) + "动作"
		empty = "按 a 添加自定义规则"
	}
	index := fmt.Sprintf("%d / %d", min(*pos+1, count), count)
	s.add(align(heading.Render(title), dim.Render(index), s.w))
	s.add(dim.Render("  " + cols))
	rows := m.rows()
	first := min(max(0, *pos-rows/2), max(0, count-rows))
	for j := first; j < first+rows; j++ {
		if count == 0 && j == 0 {
			s.add(gold.Render("  " + empty))
			continue
		}
		if j >= count {
			s.add("")
			continue
		}
		var text string
		switch m.page {
		case nodes:
			text = m.nodeRow(m.compatible[j], w)
		case unsupported:
			n := m.incompatible[j]
			text = field(n.Name, w/2) + field(n.Protocol, 14) + n.Reason
		case subscriptions:
			sub := m.data.Subscriptions[j]
			text = field(sub.Label(), w-24) + field(fmt.Sprint(len(sub.Nodes)), 9) + sub.Updated.Local().Format("01-02 15:04")
		case rules:
			r := m.data.Rules[j]
			text = field(r.Type, 15) + field(r.Value, w-22) + routeLabel(r.Action)
		}
		s.row(j, j == *pos, text)
	}
	if m.page == rules {
		m.listSummary(s)
	}
	m.info(s)
}
func nodeFields(w int, name, proto, status, delay string) string {
	if w < 51 {
		return field(name, w-24) + field(strings.TrimSuffix(proto, " TCP"), 7) + field(status, 8) + align("", delay, 9)
	}
	return field(name, w-31) + field(proto, 12) + field(status, 9) + align("", delay, 10)
}
func (m *Model) nodeRow(n core.Node, w int) string {
	state, d := dim.Render("未测"), m.delays[n.ID]
	switch {
	case d == "失败":
		state, d = danger.Render("失败"), "—"
	case d != "":
		state = accent.Render("可用")
	default:
		d = "—"
	}
	if n.ID == m.data.Selected {
		state = dim.Render("○ 已选")
		if m.data.Mode == core.DirectMode {
			state = dim.Render("○ 保留")
		} else if m.status.Listening {
			state = accent.Render("● 当前")
		}
		if m.delays[n.ID] == "失败" {
			d = danger.Render("失败")
		}
	}
	if m.job != nil && m.job.running[n.ID] {
		state = gold.Render("测试中")
		d = "…"
	}
	name := n.Name
	if rate := core.PremiumRate(name); rate != "" {
		space := w - 31
		if w < 51 {
			space = w - 24
		}
		if lipgloss.Width(name) > space {
			name = ansi.Truncate(name, max(1, space-lipgloss.Width(rate)-2), "…") + " ×" + rate
		}
		name = gold.Render(name)
	}
	return nodeFields(w, name, n.Protocol, state, d)
}
func (m *Model) info(s *screen) {
	switch {
	case m.problem != "":
		s.add(danger.Render(m.problem))
	case m.busy != "":
		s.add(gold.Render("… " + m.busy))
	case m.status.TUNError != "":
		s.add(danger.Render("TUN · " + m.status.TUNError))
	case m.job != nil && m.page == nodes:
		j := m.job
		s.add(gold.Render(fmt.Sprintf("测速 %d / %d · 失败 %d · 跳过 %d 个高倍率节点", j.done, len(j.queue), j.failed, j.skipped)))
	case m.notice != "":
		s.add(accent.Render(m.notice))
	case m.page == unsupported && len(m.incompatible) > 0:
		s.add(gold.Render(m.incompatible[m.other].Reason))
	case m.page == rules:
		if m.data.Mode == core.Rules {
			s.add(dim.Render("规则已生效 · IP 规则仅匹配 IP 目标"))
		} else if m.data.Mode == core.DirectMode {
			s.add(blue.Render("当前为直连模式 · 不匹配分流规则"))
		} else {
			s.add(gold.Render("当前为全局模式 · 按 m 启用分流规则"))
		}
	case m.page == nodes:
		var b []button
		if len(m.incompatible) > 0 {
			b = append(b, s.shortcut("u", fmt.Sprintf("暂不支持 · %d", len(m.incompatible))))
		}
		if len(m.data.Subscriptions) > 1 {
			b = append(b, s.shortcut("h", "上个订阅"), s.shortcut("l", "下个订阅"))
		}
		if len(b) > 0 {
			s.buttons(b)
		} else {
			s.add(dim.Render("HTTP / CONNECT / SOCKS5  ·  TCP"))
		}
	default:
		s.add(dim.Render("配置仅保存在本机"))
	}
}

func (m *Model) actions(s *screen) {
	nav := []button{s.shortcut("k", "↑"), s.shortcut("j", "↓")}
	back := s.shortcut("esc", "返回")
	switch m.page {
	case nodes:
		if m.data.Mode == core.DirectMode {
			label := "启动直连"
			if m.status.Listening {
				label = "停止直连"
			}
			if len(m.compatible) == 0 {
				nav = nil
			}
			nav = append(nav, s.shortcut("enter", label))
			if len(m.compatible) > 0 {
				test := "测节点"
				if m.job != nil {
					test = "停止测速"
				}
				nav = append(nav, s.shortcut("t", test))
			} else {
				nav = append(nav, s.shortcut("a", "添加订阅"))
			}
			break
		}
		if len(m.compatible) == 0 {
			nav = []button{s.shortcut("a", "添加订阅")}
			if len(m.incompatible) > 0 {
				nav = append(nav, s.shortcut("u", "暂不支持"))
			}
			break
		}
		name := "连接"
		if m.status.Listening {
			name = "切换"
			if m.compatible[m.node].ID == m.data.Selected {
				name = "断开"
			}
		}
		if m.job != nil && m.job.connect {
			nav = []button{s.shortcut("esc", "取消验证")}
			break
		}
		nav = append(nav, s.shortcut("enter", name))
		if name == "切换" {
			nav = append(nav, s.shortcut("s", "断开"))
		}
		label := "测延迟"
		if m.job != nil {
			label = "停止"
		}
		nav = append(nav, s.shortcut("t", label))
		if s.w >= 68 && m.job == nil {
			nav = append(nav, s.shortcut("T", "测单个"))
		}
	case subscriptions:
		nav = []button{s.shortcut("a", "添加"), s.shortcut("r", "刷新"), s.shortcut("d", "删除"), s.shortcut("enter", "节点"), back}
	case rules:
		nav = []button{s.shortcut("a", "添加"), s.shortcut("enter", "编辑"), s.shortcut("d", "删除"), s.shortcut("r", "更新库"), back}
		if s.w >= 72 {
			nav = append(nav[:4], s.shortcut("J", "下移"), s.shortcut("K", "上移"), back)
		}
	case unsupported:
		nav = append(nav, back)
	case details:
		nav = append(nav, back)
		if len(m.detail.items) > 0 {
			nav = append(nav, s.shortcut("e", "测出口"))
		}
		if m.status.Listening {
			nav = append(nav, s.shortcut("s", "断开"))
		}
	}
	s.buttons(nav)
}
func (m *Model) navigation(s *screen) {
	var b []button
	quit := "退出"
	if s.w >= 64 {
		quit = "完全退出"
	}
	for i, a := range []button{{"1", "订阅管理"}, {"2", "分流规则"}, {"i", "连接详情"}, {"q", "后台"}, {"Q", quit}} {
		if i == 2 && s.w >= 52 {
			a.label += fmt.Sprintf(" %d", m.status.Active)
		}
		style := capStyle
		if m.page == page(i+1) && i < 3 {
			style = active
		}
		key := " " + a.key + " "
		if s.w < 64 {
			key = a.key
		}
		space := " "
		if s.w < 48 {
			space = ""
		}
		b = append(b, button{a.key, style.Render(key) + space + a.label})
	}
	s.buttons(b)
}

func (m *Model) prompt(s *screen) {
	s.add("")
	switch m.dialog {
	case confirmTunnel:
		s.add(heading.Render("启用 macOS TUN？"))
		s.add("接管 IPv4 / IPv6 公网路由，保留更具体路由。")
		s.add("转发 TCP 和 DNS，拒绝其他接管的 UDP。")
		s.add("y 开启    其他键取消    v 可关闭")
	case confirmHelper:
		s.add(heading.Render("启用 Blackbird 系统代理辅助服务？"))
		s.add("首次需在 macOS 中批准后台服务。")
		s.add("此后由 Helper 设置与恢复系统代理。")
		s.add("y 注册    n 单次授权    Esc 取消")
	case confirmProxy:
		s.add(gold.Render("检测到已有代理 · " + m.system.conflict.Description))
		s.add("接管当前网络服务的 HTTP / HTTPS / SOCKS？")
		s.add("请先关闭其他客户端的系统代理，避免冲突")
		s.add("y 确认接管    其他键取消")
	case confirmDelete:
		target := "订阅及其所有节点"
		if m.page == rules {
			target = "这条规则"
		}
		s.add(gold.Render("删除" + target + "？"))
		s.add("y 确认删除    其他键取消")
	case confirmCost:
		name := m.data.Current().Name
		if m.paidAction != "s" {
			name = m.compatible[m.node].Name
		}
		s.add(gold.Render("高倍率节点 · " + name))
		s.add("继续将产生计费流量")
		s.add("Enter 确认    Esc 取消")
	default:
		label := "DOMAIN / DOMAIN-SUFFIX / IP-CIDR,匹配值,DIRECT / PROXY"
		if m.dialog == addURL {
			label = "添加订阅 · 完整 URL 将保存在本地配置文件"
		}
		s.add(accent.Render(label))
		s.add(m.input.View())
		s.add(danger.Render(m.problem))
		s.add(dim.Render("Enter 保存    Esc 取消"))
	}
}
