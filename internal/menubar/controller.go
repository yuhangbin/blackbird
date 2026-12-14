package menubar

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"blackbird/internal/core"
	"blackbird/internal/daemon"
	"blackbird/internal/systemproxy"
)

type Options struct {
	File, Listen, Socket string
}

type control interface {
	Start(core.Settings) error
	Stop() error
	Save(core.Settings) error
	Inspect() (daemon.Status, error)
	Enable(string, string) error
	Disable() error
	Tunnel(bool) error
	Probe(context.Context, core.Node) (time.Duration, error)
	RecordProbe(string, error)
}

type confirm func(title, description string) bool

// Read-only polling never acquires the editing lease. For changes, read the
// authoritative settings under a short exclusive lease shared with the TUI.
func (o Options) perform(ctx context.Context, key string, ask confirm) error {
	c, err := daemon.Dial(o.Socket)
	if key == "quit" {
		if !ask("完全退出 Blackbird？", "将恢复系统代理、关闭 TUN 并断开全部连接。") {
			if c != nil {
				c.Close()
			}
			return context.Canceled
		}
		if errors.Is(err, daemon.ErrOffline) {
			return nil
		}
		if err != nil {
			return err
		}
		defer c.Close()
		return c.Shutdown()
	}
	if errors.Is(err, daemon.ErrOffline) && (key == "connect" || strings.HasPrefix(key, "mode:") || strings.HasPrefix(key, "node:")) {
		c, err = daemon.Open(o.Socket, o.File, o.Listen)
	}
	if err != nil {
		return err
	}
	defer c.Close()
	initial, err := c.Attach("")
	if err != nil {
		return err
	}
	return change(ctx, c, initial.Settings, key, ask)
}

func change(ctx context.Context, c control, cfg core.Settings, key string, ask confirm) error {
	st, err := c.Inspect()
	if err != nil {
		return err
	}
	p := st.Proxy
	switch key {
	case "disconnect":
		return c.Stop()
	case "system-off":
		return c.Disable()
	case "tun-off":
		return c.Tunnel(false)
	case "tun-on":
		if !ask("开启 TUN 模式？", "将修改系统路由，接管 TCP 和 DNS。其他 UDP（包括 QUIC）会被拒绝。") {
			return nil
		}
		return c.Tunnel(true)
	}
	id, selecting := strings.CutPrefix(key, "node:")
	if mode, ok := strings.CutPrefix(key, "mode:"); ok {
		switch core.ProxyMode(mode) {
		case core.Global, core.Rules, core.DirectMode:
			cfg.Mode = core.ProxyMode(mode)
		default:
			return errors.New("未知代理模式")
		}
		if p.Listening && !cfg.Config().Ready() {
			return errors.New("请先选择兼容节点，再切换代理模式")
		}
		if !p.Listening || st.Mode != core.DirectMode || cfg.Mode == core.DirectMode {
			return c.Save(cfg)
		}
		// Leaving direct mode activates the remembered node. Verify it and
		// confirm any billing multiplier before routing traffic through it.
		id, selecting = cfg.Selected, true
	}
	switch {
	case selecting:
		cfg.Selected = id
		if !cfg.Current().Supported() {
			return errors.New("节点已移除或不兼容，请重新选择")
		}
		if cfg.Mode == core.DirectMode {
			return c.Save(cfg)
		}
	case key == "connect":
		if p.Listening {
			return nil
		}
	case key == "system-on":
		if !p.Listening {
			return errors.New("请先启动本地监听")
		}
		if st.System.Managed {
			return nil
		}
	default:
		return errors.New("未知菜单操作")
	}
	n := cfg.Current()
	if cfg.Mode != core.DirectMode {
		if !n.Supported() {
			return errors.New("请先选择可连接的节点，或切换到直连模式")
		}
		if rate := core.PremiumRate(n.Name); rate != "" && !ask("使用高倍率节点？", n.Name+" 标记为 "+rate+" 倍计费。") {
			return nil
		}
		if _, err := c.Probe(ctx, n); err != nil {
			c.RecordProbe(n.ID, err)
			return fmt.Errorf("节点验证失败，未切换连接 · %w", err)
		}
	}
	if !p.Listening {
		if err := c.Start(cfg); err != nil {
			return err
		}
		st, err = c.Inspect()
		if err != nil {
			return err
		}
	} else if selecting {
		if err := c.Save(cfg); err != nil {
			return err
		}
	}
	if cfg.Mode != core.DirectMode {
		c.RecordProbe(n.ID, nil)
	}
	if key != "system-on" && (p.Listening || !cfg.AutoSystemProxy) {
		return nil
	}
	err = c.Enable(st.Proxy.Address, "")
	var conflict *systemproxy.Conflict
	if !errors.As(err, &conflict) {
		return err
	}
	if key != "system-on" {
		return errors.New("本地已连接，保留现有系统代理。可从菜单手动接管。")
	}
	if !ask("接管现有系统代理？", conflict.Description+"。断开连接时会尝试恢复原设置。") {
		return nil
	}
	return c.Enable(st.Proxy.Address, conflict.Token)
}

// Use a separate observer so menu actions (including HTTPS probes and native
// approval dialogs) never pause the traffic sampler or AppKit event loop.
func (o Options) observe(ctx context.Context, refresh <-chan struct{}, checks *latencyChecks, publish func(display)) {
	var client *daemon.Client
	var last os.FileInfo
	var cfg core.Settings
	var rate meter
	var pid int
	var reload bool
	defer func() {
		if client != nil {
			client.Close()
		}
	}()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		info, err := os.Stat(o.File)
		if err == nil && (last == nil || !os.SameFile(info, last) || !info.ModTime().Equal(last.ModTime())) {
			if data, e := core.Load(o.File); e == nil {
				cfg, last = data, info
				reload = true
			}
		} else if os.IsNotExist(err) {
			cfg, last = core.Settings{Mode: core.Global}, nil
		}
		if client == nil {
			client, _ = daemon.Dial(o.Socket)
		}
		var st daemon.Status
		var rows []core.Connection
		if client != nil {
			cur, e := client.Inspect()
			if e != nil {
				client.Close()
				client = nil
			} else {
				st = cur
				if st.Proxy.Active > 0 {
					rows, _ = client.Connections()
				}
			}
		}
		if st.PID != 0 && st.Latency == nil && (st.PID != pid || reload) {
			checks.restore(o.Socket)
		}
		pid, reload = st.PID, false
		publish(present(st, cfg, rows, &rate, checks.snapshot(st.Latency)))
		select {
		case <-ctx.Done():
			return
		case <-refresh:
			reload = true
		case <-tick.C:
		}
	}
}
