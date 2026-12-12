package tui

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"time"

	"blackbird/internal/core"
	tea "charm.land/bubbletea/v2"
)

// Only explicit billing marks count, not location numbers like "Hongkong 11".
var multiplier = regexp.MustCompile(`(?i)(?:[x×✕*]\s*([0-9]+(?:\.[0-9]+)?)|([0-9]+(?:\.[0-9]+)?)(?:\s*倍|[x×]))`)

func highCost(name string) bool { return premiumRate(name) != "" }
func premiumRate(name string) string {
	for _, match := range multiplier.FindAllStringSubmatch(name, -1) {
		f, _ := strconv.ParseFloat(match[1]+match[2], 64)
		if f > 1 {
			return match[1] + match[2]
		}
	}
	return ""
}

type probeJob struct {
	running                     map[string]bool
	ctx                         context.Context
	cancel                      context.CancelFunc
	queue                       []core.Node
	next, done, failed, skipped int
	connect                     bool
}
type tested struct {
	job      *probeJob
	id       string
	duration time.Duration
	err      error
}

func (m *Model) cancelProbe() {
	if m.job == nil {
		return
	}
	if m.job.connect {
		m.busy = ""
	}
	m.job.cancel()
	m.job = nil
}

func (m *Model) runNode(key string, confirmed bool) tea.Cmd {
	if key == "s" {
		return m.start()
	}
	if key == "t" && m.job != nil {
		m.cancelProbe()
		m.notice = "已停止测速，已保留完成的结果"
		return nil
	}
	if len(m.compatible) == 0 {
		if len(m.incompatible) > 0 {
			return m.goTo(unsupported)
		}
		return m.openInput(addURL)
	}
	n := m.compatible[m.node]
	if key == "enter" && m.session.Snapshot().Listening && n.ID == m.data.Selected {
		return m.disconnect()
	}
	m.cancelProbe()
	j := &probeJob{running: make(map[string]bool), connect: key == "enter"}
	if key == "t" {
		for _, entry := range m.compatible {
			if highCost(entry.Name) {
				j.skipped++
				continue
			}
			j.queue = append(j.queue, entry)
		}
		if len(j.queue) == 0 {
			m.notice = "已跳过全部高倍率节点"
			return nil
		}
	} else {
		if !confirmed && highCost(n.Name) {
			m.paidAction = key
			m.dialog = confirmCost
			return nil
		}
		j.queue = []core.Node{n}
	}
	if j.connect {
		m.busy = "验证中 · " + n.Name
	}
	j.ctx, j.cancel = context.WithCancel(m.ctx)
	m.job = j
	var cmds []tea.Cmd
	for range min(len(j.queue), 3) {
		cmds = append(cmds, m.nextProbe())
	}
	return tea.Batch(cmds...)
}
func (m *Model) nextProbe() tea.Cmd {
	j := m.job
	if j.next == len(j.queue) {
		return nil
	}
	n := j.queue[j.next]
	j.next++
	j.running[n.ID] = true
	probe := m.probe
	return func() tea.Msg {
		d, err := probe(j.ctx, n)
		return tested{j, n.ID, d, err}
	}
}

func (m *Model) recordDelay(id string, d time.Duration, err error) {
	if err != nil {
		m.delays[id] = "失败"
		return
	}
	m.delays[id] = fmt.Sprintf("%d ms", d.Milliseconds())
}
func (m *Model) probeResult(v tested) tea.Cmd {
	j := m.job
	if j == nil || v.job != j {
		return nil
	}
	m.recordDelay(v.id, v.duration, v.err)
	j.done++
	delete(j.running, v.id)
	if v.err != nil {
		j.failed++
	}
	if !j.connect {
		m.session.RecordProbe(v.id, v.err)
	}
	if j.done < len(j.queue) {
		return m.nextProbe()
	}
	m.cancelProbe()
	if len(j.queue) > 1 || j.skipped > 0 {
		m.notice = fmt.Sprintf("测速完成 · %d 可用 · %d 失败 · 跳过 %d 个高倍率节点", j.done-j.failed, j.failed, j.skipped)
		return nil
	}
	if v.err != nil {
		m.problem = "HTTPS 测试失败 · " + v.err.Error()
		if j.connect && m.session.Snapshot().Listening {
			m.problem = "仍使用原节点 · " + m.problem
		}
		return nil
	}
	if !j.connect {
		m.notice = "HTTPS 204 · " + m.delays[v.id]
		return nil
	}
	next := m.data
	next.Selected = v.id
	if m.session.Snapshot().Listening {
		if m.save(next, "已切换节点 · 新连接生效") {
			m.session.RecordProbe(v.id, nil)
		}
		return nil
	}
	// Bind first. A busy port must not replace the remembered selection.
	if err := m.session.Start(m.listen, next.Config()); err != nil {
		m.problem = err.Error()
		return nil
	}
	if m.data.Selected != v.id && !m.save(next, "") {
		m.session.Stop()
		return nil
	}
	m.session.RecordProbe(v.id, nil)
	m.notice = "已连接 · HTTPS 204 · " + m.delays[v.id]
	if m.data.AutoSystemProxy {
		return m.setSystem(true, true, "", nil, true)
	}
	return nil
}

func (m *Model) start() tea.Cmd {
	m.cancelProbe()
	if err := m.session.Start(m.listen, m.data.Config()); err != nil {
		m.problem = err.Error()
		return nil
	}
	m.notice = "HTTP / SOCKS5 已启动 · 等待代理流量"
	if m.data.Mode == core.DirectMode {
		m.notice = "直连已启动 · 新连接从本机直接访问目标"
	}
	if m.data.AutoSystemProxy {
		return m.changeSystem(true, true, "", nil)
	}
	return nil
}
func (m *Model) disconnect() tea.Cmd {
	m.cancelProbe()
	return m.beforeStop(func() {
		m.session.Stop()
		m.detail.reset()
		m.page = nodes
		m.notice = "已停止代理，连接已关闭"
	})
}
