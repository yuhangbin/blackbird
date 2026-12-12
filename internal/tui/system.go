package tui

import (
	"errors"
	"fmt"
	"time"

	"blackbird/internal/core"
	"blackbird/internal/systemproxy"
	tea "charm.land/bubbletea/v2"
)

type systemController interface {
	Enable(address, token string) error
	Disable() error
	Status() (systemproxy.Status, error)
}

type helperInstaller interface {
	OfferHelper() bool
	InstallHelper() (bool, string, error)
}

type helperRegistered struct {
	ready   bool
	message string
	err     error
}

type systemState struct {
	controller                systemController
	status                    systemproxy.Status
	conflict                  *systemproxy.Conflict
	checking, changing        bool
	cleanupAttempted          bool
	revision                  uint64
	nextCheck                 time.Time
	offeredHelper, helperAuto bool
}

func (m *Model) SetSystemProxy(p systemController, recoveryErr error) {
	m.system = systemState{controller: p, status: systemproxy.Status{Detail: "检查中"}}
	if recoveryErr != nil {
		m.problem = "系统代理恢复失败 · " + recoveryErr.Error()
	}
}

type systemChecked struct {
	revision uint64
	status   systemproxy.Status
}

func (m *Model) checkSystem(now time.Time) tea.Cmd {
	s := &m.system
	if s.controller == nil || s.checking || s.changing || now.Before(s.nextCheck) {
		return nil
	}
	s.checking = true
	s.nextCheck = now.Add(2 * time.Second)
	controller, rev := s.controller, s.revision
	return func() tea.Msg { st, _ := controller.Status(); return systemChecked{rev, st} }
}

type systemChanged struct {
	status systemproxy.Status
	err    error
	auto   bool
	after  func()
	test   *tested
}

// Only run after on the Bubble Tea loop. The worker never mutates the model.
func (m *Model) changeSystem(enable, auto bool, token string, after func()) tea.Cmd {
	return m.setSystem(enable, auto, token, after, false)
}

func (m *Model) setSystem(enable, auto bool, token string, after func(), verified bool) tea.Cmd {
	controller := m.system.controller
	if controller == nil {
		m.problem = systemproxy.ErrUnsupported.Error()
		return nil
	}
	st := m.session.Snapshot()
	if enable && !st.Listening {
		m.problem = "请先在节点列表按 Enter 连接"
		return nil
	}
	if enable && token == "" && !m.system.offeredHelper {
		if h, ok := controller.(helperInstaller); ok && h.OfferHelper() {
			m.system.offeredHelper = true
			m.system.helperAuto = auto
			m.dialog = confirmHelper
			return nil
		}
	}
	m.system.revision++
	m.system.changing = true
	m.busy = "恢复原系统代理"
	needsProbe := m.data.Mode != core.DirectMode && token == "" && !verified
	if enable {
		m.system.cleanupAttempted = false
		m.busy = "正在设置系统代理"
		if needsProbe {
			m.busy = "验证节点 HTTPS 并设置系统代理"
		}
	}
	ctx, session, node, probe := m.ctx, m.session, m.data.Current(), m.probe
	return func() tea.Msg {
		result := systemChanged{auto: auto, after: after}
		if enable {
			if needsProbe {
				d, err := probe(ctx, node)
				result.test = &tested{id: node.ID, duration: d, err: err}
				session.RecordProbe(node.ID, err)
				if err != nil {
					result.err = fmt.Errorf("节点验证失败，系统代理未修改 · %w", err)
				}
			}
			if result.err == nil && ctx.Err() == nil {
				if !session.Snapshot().Listening {
					result.err = errors.New("本地监听已关闭")
				} else {
					result.err = controller.Enable(st.Address, token)
				}
			}
		} else {
			result.err = controller.Disable()
		}
		result.status, _ = controller.Status()
		return result
	}
}

func (m *Model) helperChoice(key string) tea.Cmd {
	m.dialog = none
	switch key {
	case "y":
		h := m.system.controller.(helperInstaller)
		m.busy = "等待 macOS 批准 Helper"
		return func() tea.Msg {
			ready, msg, err := h.InstallHelper()
			return helperRegistered{ready, msg, err}
		}
	case "n":
		return m.changeSystem(true, m.system.helperAuto, "", nil)
	}
	return nil
}

func (m *Model) systemResult(r systemChanged) {
	if r.test != nil {
		m.recordDelay(r.test.id, r.test.duration, r.test.err)
	}
	m.system.changing = false
	m.system.status = r.status
	m.busy = ""
	var conflict *systemproxy.Conflict
	switch {
	case errors.As(r.err, &conflict):
		if r.auto {
			m.problem = "已有代理，未自动接管 · 按 p 手动确认"
		} else {
			m.system.conflict = conflict
			m.dialog = confirmProxy
		}
	case r.err != nil:
		m.problem = r.err.Error()
	case r.after != nil:
		r.after()
	case r.status.Active && r.status.Helper:
		m.notice = "系统代理已开启 · 使用 macOS Helper"
	case r.status.Active:
		m.notice = "系统代理已开启"
	case r.status.Managed:
		m.problem = "系统代理配置已变化 · 按 p 释放"
	case !m.session.Snapshot().Listening:
		m.notice = "已释放系统代理"
	default:
		m.notice = "已释放系统代理 · 本地代理仍在运行"
	}
}

// Restore first. On failure keep the listener and current selection alive,
// including when deleting a subscription or losing the node on refresh.
func (m *Model) beforeStop(after func()) tea.Cmd {
	if m.system.status.Managed {
		return m.changeSystem(false, false, "", after)
	}
	after()
	return nil
}
