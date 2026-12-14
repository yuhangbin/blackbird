package daemon

import (
	"context"
	"errors"
	"fmt"
	"time"

	"blackbird/internal/core"
	"blackbird/internal/egress"
	"blackbird/internal/systemproxy"
	"blackbird/internal/tun"
)

func (c *Client) Tunnel(enable bool) error {
	return c.call("Tunnel", enable, new(bool))
}

func (p *peer) Tunnel(enable bool, _ *bool) error {
	return p.control(func(s *Service) error {
		if !enable {
			s.stopTunnel("")
			return nil
		}
		if s.tunnel != nil {
			return nil
		}
		if !s.session.Snapshot().Listening {
			return errors.New("请先连接节点或启动直连监听")
		}
		if s.session.Settings.Mode != core.DirectMode {
			n := s.session.Settings.Current()
			_, err := core.Probe(p.ctx, n)
			s.session.RecordProbe(n.ID, err)
			if err != nil {
				return fmt.Errorf("TUN 启动前节点验证失败 · %w", err)
			}
		}
		return s.startTunnel(p.ctx)
	})
}

// Controller calls run under Service.mu. The XPC connection is needed only
// for setup. After transfer the daemon's descriptor owns the interface.
func (s *Service) startTunnel(ctx context.Context) (err error) {
	dev, activate, release, err := systemproxy.PrepareTunnel()
	if err != nil {
		return err
	}
	defer release()
	if err = egress.Refresh(); err != nil {
		dev.Close()
		return err
	}
	defer func() {
		if err != nil {
			egress.Reset()
			s.session.SetTunnel("", 0, err.Error())
		}
	}()
	engine, err := tun.Start(dev, s.session.ConnectionSession)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			engine.Close()
		}
	}()
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = activate(); err != nil {
		return err
	}
	if err = engine.Err(); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if !s.session.Snapshot().Listening {
		return errors.New("监听已停止")
	}
	s.tunnel = engine
	s.session.SetTunnel(dev.Name(), 0, "")
	go s.watchTunnel(engine, dev.Name())
	return nil
}

func (s *Service) watchTunnel(engine *tun.Engine, name string) {
	timer := time.NewTicker(3 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-engine.Done():
		case <-timer.C:
		}
		s.mu.Lock()
		if s.tunnel != engine {
			s.mu.Unlock()
			return
		}
		if err := engine.Err(); err != nil {
			s.stopTunnel(err.Error())
			s.mu.Unlock()
			return
		}
		var note string
		if err := egress.Refresh(); err != nil {
			note = err.Error()
		}
		s.session.SetTunnel(name, engine.Blocked(), note)
		s.mu.Unlock()
	}
}

func (s *Service) stopTunnel(problem string) {
	if s.tunnel == nil {
		return
	}
	e := s.tunnel
	s.tunnel = nil
	e.Close()
	egress.Reset()
	s.session.SetTunnel("", e.Blocked(), problem)
}
