package systemproxy

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"time"

	"blackbird/internal/storage"
)

var (
	ErrUnsupported = errors.New("系统代理需要 macOS 和 cgo")
	errApply       = errors.New("系统配置已保存但未能应用")
	errBusy        = errors.New("另一个 Blackbird 实例正在管理系统代理")
)

type Status struct {
	Managed, Active       bool
	Helper                bool
	External, Unavailable bool
	Detail                string
}

type Manager struct {
	mu     sync.Mutex
	sys    backend
	path   string
	lease  *os.File
	saved  *backup
	closed bool
}

func New(dir string) *Manager {
	return &Manager{sys: native{}, path: filepath.Join(dir, "proxy-backup.json")}
}

// A lock on a separate, stable inode survives atomic journal replacement.
// macOS automatically releases it if the process dies.
func (m *Manager) acquire() error {
	if err := os.MkdirAll(filepath.Dir(m.path), 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(m.path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	if err = lock(f); err != nil {
		f.Close()
		return fmt.Errorf("%w · %v", errBusy, err)
	}
	m.lease = f
	return nil
}
func (m *Manager) release() {
	m.lease.Close()
	m.lease = nil
	m.saved = nil
}

func (m *Manager) Status() (Status, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var id string
	if m.saved != nil {
		id = m.saved.ID
	}
	s, err := m.sys.read(id)
	st := Status{Managed: m.saved != nil}
	if err != nil {
		st.Unavailable = true
		st.Detail = err.Error()
		return st, err
	}
	name := clean(s.Name)
	current := describe(s.Effective, s.Config)
	if !st.Managed {
		if current != "" {
			st.External = true
			st.Detail = "外部 · " + current + " · " + name
		} else {
			st.Detail = "关闭 · " + name
		}
		return st, nil
	}
	desired, _ := m.saved.desired()
	switch {
	case !s.Primary:
		st.Detail = "网络已切换 · p 恢复 " + name
	case matches(s.Config, desired) && matches(s.Effective, desired):
		st.Active = true
		st.Detail = "Blackbird · " + name + " · " + m.saved.Address
	default:
		st.Detail = "配置已变化 · p 释放"
		if current != "" {
			st.Detail += " · " + current
		}
	}
	return st, nil
}

func (m *Manager) Enable(address, token string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return os.ErrClosed
	}
	if m.saved != nil {
		return errors.New("请先恢复原系统代理")
	}
	if err := m.acquire(); err != nil {
		return err
	}
	defer func() {
		if m.saved == nil {
			m.release()
		}
	}()
	if _, err := os.Stat(m.path); err == nil {
		return errors.New("存在待恢复的系统代理备份，请运行 restore-proxy")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	s, err := m.sys.read("")
	if err != nil {
		return err
	}
	if !s.Primary {
		return errors.New("未找到主网络服务")
	}
	b := backup{ID: s.ID, Address: address, Before: s.Config}
	desired, err := b.desired()
	if err != nil {
		return err
	}
	if desc := describe(s.Effective, s.Config); token != s.token() {
		if desc != "" {
			return &Conflict{Token: s.token(), Description: desc + " · " + clean(s.Name)}
		}
		if token != "" {
			return errors.New("系统配置已变化，请重新按 p")
		}
	}
	if err = storage.SaveJSON(m.path, b); err != nil {
		return fmt.Errorf("备份原配置失败 · %w", err)
	}
	m.saved = &b
	err = m.sys.change(change{ID: b.ID, Before: s.Config, After: desired, RequirePrimary: true, Effective: s.Effective})
	if err != nil && !errors.Is(err, errApply) {
		// The locked compare or authorization failed before commit.
		return errors.Join(err, m.forget())
	}
	if err == nil {
		deadline := time.Now().Add(2 * time.Second)
		for {
			current, e := m.sys.read(b.ID)
			if e != nil {
				err = e
				break
			}
			if !current.Primary || !matches(current.Config, desired) {
				err = errors.New("网络或系统配置已改变")
				break
			}
			if matches(current.Effective, desired) {
				return nil
			}
			if time.Now().After(deadline) {
				err = errors.New("系统代理未生效")
				break
			}
			time.Sleep(80 * time.Millisecond)
		}
	}
	return errors.Join(err, m.restore())
}

func (m *Manager) forget() error {
	if err := os.Remove(m.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	m.saved = nil
	return nil
}

func (m *Manager) restore() error {
	b := m.saved
	desired, err := b.desired()
	if err != nil {
		return err
	}
	s, err := m.sys.read(b.ID)
	if err != nil {
		return err
	}
	next := b.restore(s.Config, desired)
	// A previous commit may have succeeded while ApplyChanges failed. In
	// that case re-apply the saved values without replacing newer settings.
	pending := func(current service) bool {
		if !current.Primary {
			return false
		}
		for _, k := range protocols {
			if !sameGroup(next, desired, k) && sameGroup(current.Effective, desired, k) {
				return true
			}
		}
		return false
	}
	if !reflect.DeepEqual(s.Config, next) || (reflect.DeepEqual(s.Config, b.Before) && pending(s)) {
		if err = m.sys.change(change{ID: b.ID, Before: s.Config, After: next}); err != nil {
			return fmt.Errorf("恢复系统代理失败 · %w", err)
		}
		// configd publishes effective settings asynchronously. Keep the
		// listener open until the reverted endpoints are out of use.
		deadline := time.Now().Add(2 * time.Second)
		for {
			current, err := m.sys.read(b.ID)
			if err != nil {
				return err
			}
			if !pending(current) {
				break
			}
			if time.Now().After(deadline) {
				return errors.New("系统代理恢复尚未生效，请重试")
			}
			time.Sleep(80 * time.Millisecond)
		}
	}
	return m.forget()
}

// Recover handles a previous process that died after saving its journal.
// No file or network service is changed during ordinary startup.
func (m *Manager) Recover() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return os.ErrClosed
	}
	if m.saved != nil {
		return errBusy
	}
	if _, err := os.Stat(m.path); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if err := m.acquire(); err != nil {
		return err
	}
	defer m.release()
	raw, err := os.ReadFile(m.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var b backup
	if json.Unmarshal(raw, &b) != nil {
		return errors.New("无法读取系统代理备份")
	}
	m.saved = &b
	return m.restore()
}

func (m *Manager) Disable() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.saved == nil {
		return nil
	}
	if err := m.restore(); err != nil {
		return err
	}
	m.release()
	return nil
}

func (m *Manager) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	if m.saved == nil {
		return nil
	}
	defer m.release()
	return m.restore()
}
