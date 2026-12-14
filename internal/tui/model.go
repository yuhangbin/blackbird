package tui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"blackbird/internal/core"
	"blackbird/internal/daemon"
	"blackbird/internal/georules"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
)

var modes = [...]struct {
	mode  core.ProxyMode
	label string
}{
	{core.Global, "全局"},
	{core.Rules, "规则"},
	{core.DirectMode, "直连"},
}

type page int

const (
	nodes page = iota
	subscriptions
	rules
	details
	unsupported
)

type dialog int

const (
	none dialog = iota
	addURL
	addRule
	editRule
	confirmDelete
	confirmProxy
	confirmHelper
	confirmTunnel
	confirmCost
)

type session interface {
	Start(core.Settings) error
	Save(core.Settings) error
	Stop() error
	Snapshot() core.Status
	Connections() ([]core.Connection, []core.Connection)
	RecordProbe(string, error)
}

type Model struct {
	ctx                               context.Context
	path, listen                      string
	session                           session
	remote                            *daemon.Client
	store                             *georules.Store
	shutdown                          bool
	exitIP                            func(context.Context, core.Node, core.Action) (string, error)
	data                              core.Settings
	status                            core.Status
	speed                             speedMeter
	system                            systemState
	lists                             listState
	page                              page
	sub, subCursor, node, other, rule int
	compatible, incompatible          []core.Node
	detail                            detailState
	probe                             func(context.Context, core.Node) (time.Duration, error)
	job                               *probeJob
	paidAction                        string
	width, height                     int
	dialog                            dialog
	input                             textinput.Model
	busy, notice, problem             string
	delays                            map[string]string
}

func New(ctx context.Context, s core.Settings, session *core.ConnectionSession, path, listen string) *Model {
	local := &core.Controller{ConnectionSession: session, Settings: s, Path: path, Listen: listen}
	m := newModel(ctx, s, local, listen)
	m.path = path
	m.store = session.RuleStore()
	if m.store != nil {
		m.lists.next = m.store.NextCheck()
	}
	return m
}

// NewConsole attaches an ephemeral view to a persistent session. It does not
// open listeners, recover system settings or reset the server's counters.
func NewConsole(ctx context.Context, c *daemon.Client, initial daemon.Initial) *Model {
	m := newModel(ctx, initial.Settings, c, initial.Listen)
	m.remote = c
	m.probe = c.Probe
	m.exitIP = c.ExitIP
	var recovery error
	if initial.Recovery != "" {
		recovery = errors.New(initial.Recovery)
	}
	m.SetSystemProxy(c, recovery)
	for id, d := range initial.Latency {
		if d < 0 {
			m.delays[id] = "失败"
		} else {
			m.recordDelay(id, d, nil)
		}
	}
	return m
}

func (m *Model) ShutdownRequested() bool { return m.shutdown }

func newModel(ctx context.Context, s core.Settings, session session, listen string) *Model {
	m := &Model{ctx: ctx, data: s, listen: listen, session: session, width: 90, height: 24, delays: map[string]string{}, probe: core.Probe, exitIP: core.ExitIP, status: session.Snapshot()}
	for i, sub := range s.Subscriptions {
		for _, n := range sub.Nodes {
			if n.ID == s.Selected {
				m.sub = i
			}
		}
	}
	m.indexNodes()
	if st := m.status; st.Listening {
		m.speed.sample(st.Started.Add(st.Uptime), st.Uploaded, st.Downloaded)
	}
	return m
}
func (m *Model) indexNodes() {
	m.compatible, m.incompatible = nil, nil
	m.node, m.other, m.subCursor = 0, 0, m.sub
	for _, n := range m.subscription().Nodes {
		if n.Supported() {
			if n.ID == m.data.Selected {
				m.node = len(m.compatible)
			}
			m.compatible = append(m.compatible, n)
		} else {
			m.incompatible = append(m.incompatible, n)
		}
	}
}
func (m *Model) subscription() core.Subscription {
	if len(m.data.Subscriptions) == 0 {
		return core.Subscription{}
	}
	return m.data.Subscriptions[m.sub]
}
func (m *Model) cursor() (*int, int) {
	switch m.page {
	case nodes:
		return &m.node, len(m.compatible)
	case subscriptions:
		return &m.subCursor, len(m.data.Subscriptions)
	case details:
		return &m.detail.cursor, len(m.detail.items)
	case unsupported:
		return &m.other, len(m.incompatible)
	default:
		return &m.rule, len(m.data.Rules)
	}
}

type tick time.Time
type fetched struct {
	sub core.Subscription
	err error
}

func (m *Model) Init() tea.Cmd {
	now := time.Now()
	return tea.Batch(refresh(), m.checkSystem(now), m.checkLists(now, false))
}
func refresh() tea.Cmd {
	return tea.Tick(500*time.Millisecond, func(t time.Time) tea.Msg { return tick(t) })
}
func (m *Model) fetch(address string) tea.Cmd {
	m.cancelProbe()
	m.busy = "正在下载订阅"
	ctx := m.ctx
	return func() tea.Msg {
		sub, err := core.Fetch(ctx, address)
		return fetched{sub, err}
	}
}
func (m *Model) save(next core.Settings, notice string) bool {
	if err := m.session.Save(next); err != nil {
		m.problem = "配置保存失败 · " + err.Error()
		return false
	}
	m.data = next
	cfg := next.Config()
	if !cfg.Ready() {
		m.detail.reset()
	}
	m.notice = notice
	if len(next.Subscriptions) == 0 {
		m.sub = 0
		m.node = 0
	} else {
		m.sub = min(m.sub, len(next.Subscriptions)-1)
	}
	m.rule = max(0, min(m.rule, len(next.Rules)-1))
	return true
}
func (m *Model) openInput(d dialog) tea.Cmd {
	m.dialog = d
	m.input = textinput.New()
	m.input.CharLimit = 8192
	m.input.SetWidth(max(12, m.width-10))
	m.input.Prompt = "  › "
	if d == addURL {
		m.input.EchoMode = textinput.EchoPassword
		m.input.Placeholder = "https://…"
	} else {
		m.input.Placeholder = "DOMAIN-SUFFIX,example.org,DIRECT"
		if d == editRule {
			m.input.SetValue(m.data.Rules[m.rule].String())
			m.input.CursorEnd()
		}
	}
	return m.input.Focus()
}
func (m *Model) submit() tea.Cmd {
	value := strings.TrimSpace(m.input.Value())
	if value == "" {
		m.problem = "输入不能为空"
		return nil
	}
	if m.dialog == addURL {
		m.input.Reset()
		m.dialog = none
		return m.fetch(value)
	}
	r, err := core.ParseRule(value)
	if err != nil {
		m.problem = err.Error()
		return nil
	}
	next := m.data
	next.Rules = slices.Clone(next.Rules)
	if m.dialog == addRule {
		next.Rules = append(next.Rules, r)
	} else {
		next.Rules[m.rule] = r
	}
	if m.save(next, "已保存规则") {
		if m.dialog == addRule {
			m.rule = len(next.Rules) - 1
		}
		m.dialog = none
	}
	return nil
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	_, periodic := msg.(tick)
	defer func() { m.updateStatus(m.session.Snapshot(), periodic) }()
	switch v := msg.(type) {
	case tick:
		var inspect tea.Cmd
		if m.page == details {
			inspect = m.refreshDetails(time.Time(v))
		}
		if m.remote == nil && m.system.status.Managed && !m.system.cleanupAttempted && !m.session.Snapshot().Listening && m.busy == "" && m.dialog == none {
			m.system.cleanupAttempted = true
			return m, tea.Batch(refresh(), m.changeSystem(false, false, "", nil))
		}
		return m, tea.Batch(refresh(), m.checkSystem(time.Time(v)), inspect, m.checkLists(time.Time(v), false))
	case listsUpdated:
		m.lists.updating = false
		m.lists.failed = v.err != nil
		m.lists.next = time.Now().Add(georules.RefreshInterval)
		return m, nil
	case processes:
		m.detail.lookup = false
		for id, name := range v {
			if m.detail.apps != nil {
				m.detail.apps[id] = name
			}
		}
		return m, nil
	case exitResult:
		if m.detail.exit.id == v.id {
			m.detail.exit = v
			m.detail.cancelExit = nil
		}
		return m, nil
	case systemChecked:
		m.system.checking = false
		if v.revision == m.system.revision {
			m.system.status = v.status
		}
		return m, nil
	case tunnelChanged:
		m.busy = ""
		if v.err != nil {
			m.problem = v.err.Error()
		} else if v.enable {
			m.notice = "TUN 已开启 · TCP 和 DNS · 其他 UDP 拒绝转发"
		} else {
			m.notice = "TUN 已关闭 · 本地代理仍在运行"
		}
		return m, nil
	case systemChanged:
		m.systemResult(v)
		return m, nil
	case helperRegistered:
		m.busy = ""
		if v.err != nil {
			m.problem = "Helper 注册失败 · " + v.err.Error()
		} else if v.ready {
			return m, m.changeSystem(true, m.system.helperAuto, "", nil)
		} else {
			m.notice = v.message
		}
		return m, nil
	case tea.WindowSizeMsg:
		m.width, m.height = v.Width, v.Height
		if m.dialog == addURL || m.dialog == addRule || m.dialog == editRule {
			m.input.SetWidth(max(12, v.Width-10))
		}
		return m, nil
	case fetched:
		m.busy = ""
		if v.err != nil {
			m.problem = v.err.Error() + " · 已有节点未变"
			return m, nil
		}
		next := m.data.Upsert(v.sub)
		count := 0
		for _, n := range v.sub.Nodes {
			if n.Supported() {
				count++
			}
		}
		note := fmt.Sprintf("已更新 %d 个节点 · %d 个可连接", len(v.sub.Nodes), count)
		stop := !next.Config().Ready()
		if stop && m.data.Selected != "" {
			note += " · 原节点已移除，服务停止"
		}
		apply := func() {
			if m.save(next, note) {
				m.page = nodes
				for i, s := range next.Subscriptions {
					if s.ID == v.sub.ID {
						m.sub = i
					}
				}
				m.indexNodes()
				clear(m.delays)
			}
		}
		if stop {
			return m, m.beforeStop(apply)
		}
		apply()
		return m, nil
	case tested:
		return m, m.probeResult(v)
	case tea.MouseClickMsg:
		if v.Button == tea.MouseLeft && m.dialog == none {
			return m, m.click(v.X, v.Y)
		}
		return m, nil
	case tea.MouseWheelMsg:
		if m.dialog == none {
			switch v.Button {
			case tea.MouseWheelUp:
				return m, m.key("up")
			case tea.MouseWheelDown:
				return m, m.key("down")
			}
		}
		return m, nil
	case tea.KeyPressMsg:
		key := v.String()
		if v.IsRepeat && key != "j" && key != "k" && key != "up" && key != "down" && m.dialog != addURL && m.dialog != editRule && m.dialog != addRule {
			return m, nil
		}
		if key == "ctrl+c" {
			return m, tea.Quit
		}
		m.problem, m.notice = "", ""
		if m.dialog != none {
			if m.dialog == confirmTunnel {
				m.dialog = none
				if key == "y" {
					return m, m.changeTunnel(true)
				}
				return m, nil
			}
			if m.dialog == confirmHelper {
				return m, m.helperChoice(key)
			}
			if m.dialog == confirmCost {
				m.dialog = none
				if key == "enter" || key == "y" {
					return m, m.runNode(m.paidAction, true)
				}
				return m, nil
			}
			if m.dialog == confirmProxy {
				conflict := m.system.conflict
				m.system.conflict = nil
				m.dialog = none
				if key == "y" {
					return m, m.changeSystem(true, false, conflict.Token, nil)
				}
				m.notice = "已保留原系统代理"
				return m, nil
			}
			if key == "esc" {
				m.dialog = none
				m.input.Reset()
				return m, nil
			}
			if m.dialog == confirmDelete {
				m.dialog = none
				if key == "y" {
					return m, m.remove()
				}
				return m, nil
			}
			if key == "enter" {
				return m, m.submit()
			}
		} else {
			return m, m.key(key)
		}
	}
	if m.dialog == addURL || m.dialog == addRule || m.dialog == editRule {
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m *Model) remove() tea.Cmd {
	if m.page == rules {
		next := m.data
		next.Rules = slices.Delete(slices.Clone(next.Rules), m.rule, m.rule+1)
		m.save(next, "已删除规则")
	} else {
		m.cancelProbe()
		previous := m.sub
		next := m.data.Delete(m.subCursor)
		note := "已删除订阅"
		stop := !next.Config().Ready()
		if m.data.Selected != "" && stop {
			note += " · 已停止代理"
		}
		apply := func() {
			if m.save(next, note) {
				if m.subCursor < previous {
					m.sub = previous - 1
				}
				m.indexNodes()
				clear(m.delays)
			}
		}
		if stop {
			return m.beforeStop(apply)
		}
		apply()
	}
	return nil
}

func (m *Model) goTo(p page) tea.Cmd {
	if m.page == p {
		p = nodes
	}
	m.page = p
	switch p {
	case subscriptions:
		m.subCursor = m.sub
	case details:
		m.detail.cursor = 0
		m.detail.keep = 0
		m.detail.speeds = nil
		return m.refreshDetails(time.Now())
	}
	return nil
}

func (m *Model) setMode(mode core.ProxyMode) tea.Cmd {
	if m.data.Mode == mode {
		return nil
	}
	next := m.data
	next.Mode = mode
	if mode == core.DirectMode {
		m.cancelProbe()
	}
	if m.session.Snapshot().Listening && !next.Config().Ready() {
		return m.beforeStop(func() {
			m.save(next, "无已选节点 · 已停止监听，请选择节点后按 Enter")
		})
	}
	note := "模式已切换 · 新连接生效"
	if mode == core.DirectMode {
		note = "直连模式 · 新连接绕过节点和分流规则"
	}
	m.save(next, note)
	return nil
}

func (m *Model) key(k string) tea.Cmd {
	if k == "q" || k == "Q" {
		m.shutdown = k == "Q"
		return tea.Quit
	}
	if m.busy != "" {
		if k == "esc" && m.job != nil && m.job.connect {
			m.cancelProbe()
			m.notice = "已取消验证"
		}
		return nil
	}
	pos, count := m.cursor()
	next := m.data
	if k == "enter" && m.page == nodes && next.Mode == core.DirectMode {
		k = "s"
	}
	switch k {
	case "s", "space", " ":
		if m.session.Snapshot().Listening {
			return m.disconnect()
		}
		if next.Mode == core.DirectMode {
			return m.start()
		}
		if m.data.Selected == "" && m.page == nodes {
			return m.runNode("enter", false)
		}
		if highCost(m.data.Current().Name) {
			m.paidAction = "s"
			m.dialog = confirmCost
			return nil
		}
		return m.start()
	case "v":
		if m.remote == nil {
			m.problem = "TUN 需要连接后台服务"
			return nil
		}
		st := m.session.Snapshot()
		if st.TUN != "" {
			return m.changeTunnel(false)
		}
		if !st.Listening {
			m.problem = "请先连接节点或启动直连监听"
			return nil
		}
		m.cancelProbe()
		m.dialog = confirmTunnel
	case "p":
		m.cancelProbe()
		return m.changeSystem(!m.system.status.Managed, false, "", nil)
	case "P":
		next.AutoSystemProxy = !next.AutoSystemProxy
		m.save(next, "自动开关已保存 · 下次启动本地代理时生效")
	case "esc":
		if m.page == nodes && m.job != nil {
			m.cancelProbe()
			m.notice = "已停止测速"
		} else if m.page == nodes {
			for i, sub := range m.data.Subscriptions {
				for _, n := range sub.Nodes {
					if n.ID == m.data.Selected {
						m.sub = i
						m.indexNodes()
						return nil
					}
				}
			}
		} else {
			return m.goTo(nodes)
		}
	case "tab":
		return m.goTo((m.page + 1) % 4)
	case "shift+tab":
		return m.goTo((m.page + 3) % 4)
	case "1":
		return m.goTo(subscriptions)
	case "2":
		return m.goTo(rules)
	case "i":
		return m.goTo(details)
	case "e":
		if m.page == details {
			return m.testExit()
		}
	case "u":
		if m.page == unsupported {
			return m.goTo(nodes)
		}
		if m.page == nodes && len(m.incompatible) > 0 {
			return m.goTo(unsupported)
		}
	case "m":
		for i, option := range modes {
			if option.mode == next.Mode {
				return m.setMode(modes[(i+1)%len(modes)].mode)
			}
		}
		return m.setMode(core.Global)
	case string(core.Global), string(core.Rules), string(core.DirectMode):
		return m.setMode(core.ProxyMode(k))
	case "j", "down", "k", "up", "home", "end", "pgup", "pgdown":
		switch k {
		case "j", "down":
			*pos++
		case "k", "up":
			*pos--
		case "home":
			*pos = 0
		case "end":
			*pos = count - 1
		case "pgup":
			*pos -= m.rows()
		case "pgdown":
			*pos += m.rows()
		}
		*pos = max(0, min(*pos, count-1))
		if m.page == details && count > 0 {
			m.detail.keep = m.detail.items[*pos].ID
		}
	case "left", "right", "h", "l":
		if m.page == nodes && len(next.Subscriptions) > 1 {
			delta := 1
			if k == "left" || k == "h" {
				delta = -1
			}
			total := len(next.Subscriptions)
			m.sub = (m.sub + delta + total) % total
			m.indexNodes()
		}
	case "a":
		if m.page == rules {
			return m.openInput(addRule)
		}
		if m.page == subscriptions || m.page == nodes {
			return m.openInput(addURL)
		}
	case "r":
		if m.page == rules {
			return m.checkLists(time.Now(), true)
		}
		if count > 0 && m.page == subscriptions {
			return m.fetch(next.Subscriptions[m.subCursor].URL)
		}
		if (m.page == nodes || m.page == unsupported) && len(next.Subscriptions) > 0 {
			return m.fetch(m.subscription().URL)
		}
	case "d":
		if count > 0 && (m.page == rules || m.page == subscriptions) {
			m.dialog = confirmDelete
		}
	case "J", "K":
		if m.page != rules {
			return nil
		}
		j := m.rule + 1
		if k == "K" {
			j = m.rule - 1
		}
		if j >= 0 && j < count {
			next.Rules = slices.Clone(next.Rules)
			next.Rules[j], next.Rules[m.rule] = next.Rules[m.rule], next.Rules[j]
			if m.save(next, "已调整优先级") {
				m.rule = j
			}
		}
	case "enter", "t", "T":
		if m.page == nodes {
			return m.runNode(k, false)
		}
		if count == 0 || k != "enter" {
			return nil
		}
		switch m.page {
		case subscriptions:
			m.sub = m.subCursor
			m.indexNodes()
			m.page = nodes
		case rules:
			return m.openInput(editRule)
		}
	}
	return nil
}
