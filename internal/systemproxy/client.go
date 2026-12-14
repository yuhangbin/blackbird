package systemproxy

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
)

type helperState int

// Local builds use sudo in a foreground Terminal. Apple-signed builds use
// the native SMAppService approval flow.
const HelperNeedsTerminal = !canRegisterFromDaemon

const (
	unbundled helperState = iota
	notInstalled
	enabledHelper
	needsApproval
	notFound
)

const approvalHint = "请在系统设置 → 通用 → 登录项与扩展中批准 Blackbird 后重试"

type link interface {
	exchange([]byte) ([]byte, error)
	close()
}

func call(l link, q request) (response, error) {
	q.Version = helperVersion
	b, err := json.Marshal(q)
	if err != nil {
		return response{}, err
	}
	raw, err := l.exchange(b)
	if err != nil {
		return response{}, err
	}
	var r response
	if len(raw) > 16384 || json.Unmarshal(raw, &r) != nil || r.Version != helperVersion {
		return response{}, errors.New("Helper 响应无效，请检查已安装的版本")
	}
	if r.Error != "" {
		return r, errors.New(r.Error)
	}
	if r.Conflict != nil {
		return r, r.Conflict
	}
	return r, nil
}

// Client chooses a controller on enable and pins it until the corresponding
// restore. A transport failure must never cause a second write via another path.
type Client struct {
	mu      sync.Mutex
	local   *Manager
	state   func() helperState
	connect func() (link, error)
	remote  link
	closed  bool
}

func NewClient(dir string) *Client {
	return &Client{local: New(dir), state: platformState, connect: platformConnect}
}

func (c *Client) OfferHelper() bool {
	state := c.state()
	return (state == notInstalled && canRegisterFromDaemon) || state == needsApproval
}

func (c *Client) InstallHelper() (bool, string, error) {
	if !canRegisterFromDaemon {
		if c.state() == needsApproval {
			platformOpenSettings()
			return false, approvalHint, nil
		}
		return false, "", errors.New("请在终端运行 blackbird helper install 并授权")
	}
	message, err := HelperCommand("install")
	return err == nil && c.state() == enabledHelper, message, err
}

func (c *Client) Status() (Status, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.remote == nil {
		return c.local.Status()
	}
	r, err := call(c.remote, request{Op: "status"})
	if err != nil {
		return Status{Managed: true, Unavailable: true, Detail: "Helper · " + err.Error()}, err
	}
	r.Status.Detail = "Helper · " + r.Status.Detail
	r.Status.Helper = true
	return r.Status, nil
}

func (c *Client) Enable(address, token string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return os.ErrClosed
	}
	if c.remote != nil || c.local.saved != nil {
		return errors.New("请先恢复原系统代理")
	}
	if c.state() != enabledHelper {
		return c.local.Enable(address, token)
	}
	// Coordinate with standalone and pre-Helper clients for the same user.
	if err := c.local.acquire(); err != nil {
		return err
	}
	defer func() {
		if c.remote == nil {
			c.local.release()
		}
	}()
	if _, err := os.Stat(c.local.path); !os.IsNotExist(err) {
		return errors.New("原有代理备份未恢复，请先运行 restore-proxy")
	}
	l, err := c.connect()
	if err != nil {
		return err
	}
	r, err := call(l, request{Op: "enable", Address: address, Token: token})
	if r.Managed {
		c.remote = l
	} else {
		l.close()
		if err == nil {
			return errors.New("Helper 未接管系统代理")
		}
	}
	return err
}

func (c *Client) disable() error {
	if c.remote == nil {
		return c.local.Disable()
	}
	_, err := call(c.remote, request{Op: "disable"})
	if err == nil {
		c.remote.close()
		c.remote = nil
		c.local.release()
	}
	return err
}

func (c *Client) Disable() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.disable()
}

func (c *Client) Recover() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return os.ErrClosed
	}
	if c.remote != nil {
		return errBusy
	}
	// Recover the user journal first, including on the first run after upgrading.
	if err := c.local.Recover(); err != nil {
		return err
	}
	if c.state() != enabledHelper {
		return nil
	}
	l, err := c.connect()
	if err != nil {
		return err
	}
	defer l.close()
	_, err = call(l, request{Op: "recover"})
	return err
}

func (c *Client) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	if c.remote == nil {
		return c.local.Close()
	}
	err := c.disable()
	if c.remote != nil {
		c.remote.close()
		c.remote = nil
		c.local.release()
	}
	return err
}

func HelperCommand(op string) (string, error) {
	if op != "status" && op != "install" && op != "uninstall" {
		return "", errors.New("用法 blackbird helper install | status | uninstall")
	}
	state := platformState()
	if state == unbundled {
		if op == "status" {
			return "独立程序 · 系统代理可单次授权。使用 TUN 请运行 Blackbird.app 内的 blackbird，无开发者证书可从源码运行 ./macos/install.sh --local", nil
		}
		return "", errors.New("需要 macOS 13 或更新版本和 Blackbird.app，无开发者证书可从源码运行 ./macos/install.sh --local")
	}
	if op == "uninstall" {
		if state == notInstalled {
			return "Helper 未注册", nil
		}
		if state == enabledHelper {
			if r, err := pingHelper(); err != nil {
				return "", err
			} else if r.Pending {
				return "", errors.New("请先断开系统代理或运行 blackbird restore-proxy，再卸载 Helper")
			}
		}
		if err := platformRegister(false); err != nil {
			return "", err
		}
		return "Helper 已注销", nil
	}
	if op == "install" && state == notInstalled {
		err := platformRegister(true)
		state = platformState()
		if err != nil && state != needsApproval && state != enabledHelper {
			return "", err
		}
	}
	switch state {
	case enabledHelper:
		r, err := pingHelper()
		if err != nil {
			return "", fmt.Errorf("Helper 已注册，但 XPC 验证失败 · %w", err)
		}
		if !r.SupportsTUN {
			return "Helper 已启用 · XPC 正常 · 旧版不支持 TUN，请更新应用和 Helper", nil
		}
		if r.Pending {
			return "Helper 已启用 · XPC 正常 · 正在管理代理或有待恢复配置", nil
		}
		return "Helper 已启用 · XPC 正常 · 支持系统代理和 TUN", nil
	case needsApproval:
		if op == "install" {
			platformOpenSettings()
		}
		return "Helper 等待批准 · " + approvalHint, nil
	case notInstalled:
		if op == "install" {
			return "", errors.New("Helper 注册尚未生效，请运行 blackbird helper status 检查")
		}
		return "Helper 未注册 · 系统代理可单次授权，使用 TUN 请在终端运行 blackbird helper install", nil
	default:
		return "", errors.New("未找到 Helper，请检查应用包和代码签名")
	}
}
func pingHelper() (response, error) {
	l, err := platformConnect()
	if err != nil {
		return response{}, err
	}
	defer l.close()
	return call(l, request{Op: "ping"})
}
