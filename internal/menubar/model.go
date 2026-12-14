// Package menubar presents the same daemon session as the terminal client.
package menubar

import (
	"fmt"
	"strings"
	"time"

	"blackbird/internal/core"
	"blackbird/internal/daemon"
)

// Only these presentation fields cross into AppKit. In particular, never
// marshal Settings, subscription URLs or credentials into menu items.
type item struct {
	Title    string
	Button   string  `json:",omitempty"`
	Progress float64 `json:",omitempty"`
	Delay    string  `json:",omitempty"`
	Icon     string  `json:",omitempty"`
	Action   string  `json:",omitempty"`
	Detail   string  `json:",omitempty"`
	Checked  bool    `json:",omitempty"`
	Children []item  `json:",omitempty"`
}

type display struct {
	Testing                                                        bool
	State, Title, Subtitle, Upload, Download, Totals, Summary, Tip string
	Items                                                          []item
}

type meter struct {
	last core.Status
}

func (m *meter) sample(s core.Status) (uint64, uint64) {
	prev := m.last
	m.last = s
	elapsed := (s.Uptime - prev.Uptime).Seconds()
	if !s.Listening || !prev.Listening || !s.Started.Equal(prev.Started) || elapsed <= 0 ||
		s.Uploaded < prev.Uploaded || s.Downloaded < prev.Downloaded {
		return 0, 0
	}
	return uint64(float64(s.Uploaded-prev.Uploaded) / elapsed), uint64(float64(s.Downloaded-prev.Downloaded) / elapsed)
}

func size(n uint64) string {
	f := float64(n)
	for _, unit := range []string{"B", "K", "M", "G", "T", "P", "E"} {
		if f < 1024 {
			if f >= 100 || unit == "B" {
				return fmt.Sprintf("%.0f%s", f, unit)
			}
			return fmt.Sprintf("%.1f%s", f, unit)
		}
		f /= 1024
	}
	return "—"
}

func duration(d time.Duration) string {
	n := int(d.Seconds())
	return fmt.Sprintf("%02d:%02d:%02d", n/3600, n/60%60, n%60)
}

var modes = []struct {
	mode  core.ProxyMode
	label string
}{
	{core.Global, "全局"}, {core.Rules, "规则"}, {core.DirectMode, "直连"},
}

func nodeMenu(cfg core.Settings, tests measurements) []item {
	var groups []item
	for _, sub := range cfg.Subscriptions {
		var nodes []item
		for _, node := range sub.Nodes {
			if !node.Supported() {
				continue
			}
			label := node.Name
			if rate := core.PremiumRate(node.Name); rate != "" {
				label += "   ·   " + rate + " 倍"
			}
			nodes = append(nodes, item{Title: label, Delay: tests.label(node.ID), Detail: node.Protocol, Action: "node:" + node.ID, Checked: node.ID == cfg.Selected})
		}
		if len(nodes) > 0 {
			groups = append(groups, item{Title: sub.Label(), Children: nodes})
		}
	}
	if len(groups) == 1 {
		groups = groups[0].Children
	}
	if len(groups) == 0 {
		return []item{{Title: "请在终端控制台添加兼容节点"}}
	}
	batch := item{Title: "节点延迟", Button: "批量测速", Action: "probe-all", Detail: "仅测速普通节点，保持当前连接"}
	if tests.total > 0 {
		batch.Progress = float64(tests.completed) / float64(tests.total)
		batch.Button = "重新测速"
		state := "已完成"
		if tests.active {
			state = "测速中"
			batch.Button = "停止"
			batch.Action = "probe-stop"
			batch.Detail = "停止测速，保留已测结果"
		} else if tests.completed < tests.total {
			state = "已停止"
		}
		batch.Title = fmt.Sprintf("%s   %d / %d", state, tests.completed, tests.total)
	}
	return append([]item{batch, {}}, groups...)
}

func connections(rows []core.Connection) []item {
	var entries []item
	for _, r := range rows[:min(12, len(rows))] {
		route := r.NodeName
		if r.Action == core.Direct {
			route = "直连"
		}
		entries = append(entries, item{Title: r.Destination + "   ·   " + route, Detail: fmt.Sprintf("%s   %s → %s   ↑ %s  ↓ %s", r.Inbound, r.Client, r.Peer, size(r.Uploaded), size(r.Downloaded)), Action: "copy:" + r.Destination})
	}
	if len(entries) == 0 {
		return []item{{Title: "暂无活跃连接"}}
	}
	if len(rows) > len(entries) {
		entries = append(entries, item{Title: fmt.Sprintf("另有 %d 条，详见终端控制台", len(rows)-len(entries))})
	}
	return entries
}

func present(st daemon.Status, cfg core.Settings, rows []core.Connection, m *meter, tests measurements) display {
	p := st.Proxy
	up, down := m.sample(p)
	d := display{State: "idle", Title: "未连接", Upload: size(up) + "/s", Download: size(down) + "/s"}
	d.Totals = fmt.Sprintf("↑ %s   ↓ %s", size(p.Uploaded), size(p.Downloaded))
	d.Summary = fmt.Sprintf("%d 活跃   ·   %d 代理   ·   %d 直连", p.Active, p.Proxied, p.Direct)
	mode, node := st.Mode, st.Node
	if st.PID == 0 {
		mode, node = cfg.Mode, cfg.Current().Name
		d.Title = "后台未运行"
	}
	if node == "" {
		node = "未选择节点"
	}
	if mode == core.DirectMode {
		node = "本机直连"
	}
	var modeItems []item
	for _, opt := range modes {
		if opt.mode == mode {
			d.Subtitle = opt.label + "   ·   " + node
		}
		modeItems = append(modeItems, item{Title: opt.label, Action: "mode:" + string(opt.mode), Checked: mode == opt.mode})
	}
	connect := item{Title: "连接", Icon: "power", Action: "connect"}
	if p.Listening {
		connect.Title, connect.Action = "断开连接", "disconnect"
		switch {
		case mode == core.DirectMode:
			d.State, d.Title = "ok", "直连已启动"
		case p.Remote == "HTTPS 可用" || p.Remote == "已收响应":
			d.State, d.Title = "ok", "已连接"
		case strings.Contains(p.Remote, "失败"):
			d.State, d.Title = "error", "节点连接失败"
		default:
			d.State, d.Title = "pending", "已监听 · 节点未验证"
		}
		d.Title += "   " + duration(p.Uptime)
	}
	d.Tip = fmt.Sprintf("Blackbird · %s\n%s\n↑ %s    ↓ %s\n%s", d.Title, d.Subtitle, d.Upload, d.Download, d.Summary)
	if d.State == "error" && p.LastError != "" {
		d.Tip += "\n" + p.LastError
	}
	if tests.active {
		d.Testing = true
		d.Summary = fmt.Sprintf("测速中   %d / %d   ·   %d 活跃连接", tests.completed, tests.total, p.Active)
	}
	d.Items = []item{connect, {Title: "代理模式", Icon: "arrow.triangle.branch", Children: modeItems},
		{Title: "选择节点", Icon: "globe", Children: nodeMenu(cfg, tests)}, {}}
	sys := item{Title: "系统代理", Icon: "network", Detail: st.System.Detail, Checked: st.System.Active}
	if st.System.Managed {
		sys.Action = "system-off"
		if !st.System.Active {
			sys.Title = "释放系统代理"
		}
	} else if p.Listening {
		sys.Action = "system-on"
	}
	d.Items = append(d.Items, sys)
	if st.SupportsTunnel || p.TUN != "" {
		tun := item{Title: "TUN 模式", Icon: "point.3.connected.trianglepath.dotted", Detail: p.TUNError}
		if p.TUN != "" {
			tun.Title += "   ·   " + p.TUN
			tun.Checked = true
			tun.Action = "tun-off"
		} else if p.Listening {
			tun.Action = "tun-on"
		}
		d.Items = append(d.Items, tun)
	}
	d.Items = append(d.Items, item{}, item{Title: fmt.Sprintf("活跃连接   %d", p.Active), Icon: "waveform.path.ecg", Children: connections(rows)})
	if p.Listening {
		d.Items = append(d.Items, item{Title: "复制终端代理命令", Icon: "doc.on.doc", Action: "copy:" + fmt.Sprintf("export http_proxy=http://%[1]s https_proxy=http://%[1]s all_proxy=socks5h://%[1]s", p.Address), Detail: p.Address})
	}
	d.Items = append(d.Items, item{Title: "打开终端控制台", Icon: "terminal", Action: "console"},
		item{Title: "辅助服务", Icon: "lock.shield", Children: []item{
			{Title: "检查状态", Action: "helper-status"},
			{Title: "安装或授权…", Action: "helper-install"},
			{Title: "卸载…", Action: "helper-uninstall"},
		}}, item{},
		item{Title: "关于 Blackbird", Icon: "info.circle", Action: "about"},
		item{Title: "仅退出状态栏", Action: "hide"})
	if st.PID != 0 {
		d.Items = append(d.Items, item{Title: "完全退出 Blackbird", Action: "quit"})
	}
	return d
}
