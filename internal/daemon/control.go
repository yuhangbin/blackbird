package daemon

import (
	"context"
	"errors"
	"time"

	"blackbird/internal/core"
	"blackbird/internal/georules"
	"blackbird/internal/systemproxy"
)

// Only Attach returns the configuration, including node credentials. Status
// is intentionally a separate, small diagnostic response.
type Initial struct {
	Listen, Recovery string
	Settings         core.Settings
	Latency          map[string]time.Duration // negative means the last probe failed
}
type Status struct {
	Latency                map[string]time.Duration
	SupportsTunnel         bool
	PID                    int
	Listen, Node, Recovery string
	Mode                   core.ProxyMode
	Proxy                  core.Status
	System                 systemproxy.Status
}
type RuleState struct {
	Info             georules.Info
	Updating, Failed bool
}
type Snapshot struct {
	Proxy core.Status
	Rules RuleState
}
type Connections struct{ Active, Recent []core.Connection }
type SystemRequest struct{ Address, Token string }
type SystemResult struct {
	Status   systemproxy.Status
	Conflict *systemproxy.Conflict
	Message  string
	Ready    bool
}
type ProbeRequest struct {
	ID   uint64
	Node string
	Exit core.Action
}
type ProbeResult struct {
	Duration time.Duration
	IP       string
}
type ProbeStatus struct{ Node, Failure string }

func (p *peer) control(fn func(*Service) error) error {
	s := p.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping || s.owner != p || p.ctx.Err() != nil {
		return ErrOffline
	}
	return fn(s)
}

// Binding and remembering a newly verified selection form one operation.
// A disconnected TUI cannot leave the listener running a different node.
func (p *peer) Start(id string, _ *bool) error {
	return p.control(func(s *Service) error {
		next := s.session.Settings
		next.Selected = id
		if err := s.session.Start(next); err != nil {
			return err
		}
		s.monitor = true
		return nil
	})
}

func (p *peer) Save(next core.Settings, _ *bool) error {
	return p.control(func(s *Service) error {
		old := s.session.Settings
		cfg := next.Config()
		if !cfg.Ready() {
			s.stopTunnel("")
			if err := s.system.Disable(); err != nil {
				return err
			}
		}
		if err := s.session.Save(next); err != nil {
			return err
		}
		if len(next.Subscriptions) != len(old.Subscriptions) {
			clear(s.latency)
		} else {
			for i, sub := range next.Subscriptions {
				if !sub.Updated.Equal(old.Subscriptions[i].Updated) || sub.ID != old.Subscriptions[i].ID {
					clear(s.latency)
					break
				}
			}
		}
		if !cfg.Ready() {
			s.monitor = false
		}
		return nil
	})
}
func (p *peer) Stop(_ bool, _ *bool) error {
	return p.control(func(s *Service) error {
		if err := s.system.Disable(); err != nil {
			return err
		}
		s.monitor = false
		s.stopTunnel("")
		return s.session.Stop()
	})
}
func (p *peer) Snapshot(_ bool, out *Snapshot) error {
	s := p.s
	out.Proxy = s.session.Snapshot()
	s.listMu.Lock()
	out.Rules = s.rules
	s.listMu.Unlock()
	out.Rules.Info = s.lists.Current().Info()
	return nil
}
func (p *peer) Connections(_ bool, out *Connections) error {
	out.Active, out.Recent = p.s.session.Connections()
	return nil
}
func (p *peer) Refresh(_ bool, _ *bool) error {
	return p.control(func(s *Service) error {
		s.updateRules(p.lifetime, true)
		return nil
	})
}

func (p *peer) Probe(q ProbeRequest, out *ProbeResult) error {
	var n core.Node
	if err := p.control(func(s *Service) error {
		cfg := s.session.Settings
		cfg.Selected = q.Node
		n = cfg.Current()
		return nil
	}); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(p.ctx)
	defer cancel()
	p.probes.Store(q.ID, cancel)
	defer p.probes.Delete(q.ID)
	var err error
	if q.Exit != "" {
		out.IP, err = core.ExitIP(ctx, n, q.Exit)
		return err
	}
	out.Duration, err = core.Probe(ctx, n)
	if ctx.Err() == nil {
		d := out.Duration
		if err != nil {
			d = -1
		}
		p.s.mu.Lock()
		p.s.latency[n.ID] = d
		p.s.mu.Unlock()
	}
	return err
}
func (p *peer) Cancel(id uint64, _ *bool) error {
	if fn, ok := p.probes.Load(id); ok {
		fn.(context.CancelFunc)()
	}
	return nil
}
func (p *peer) RecordProbe(q ProbeStatus, _ *bool) error {
	var err error
	if q.Failure != "" {
		err = errors.New(q.Failure)
	}
	p.s.session.RecordProbe(q.Node, err)
	return nil
}

func (p *peer) System(_ bool, out *SystemResult) error {
	out.Status, _ = p.s.system.Status()
	return nil
}
func (p *peer) Enable(q SystemRequest, out *SystemResult) error {
	return p.control(func(s *Service) error {
		st := s.session.Snapshot()
		if !st.Listening || q.Address != st.Address {
			return errors.New("本地监听已变化")
		}
		err := s.system.Enable(st.Address, q.Token)
		if errors.As(err, &out.Conflict) {
			return nil
		}
		return err
	})
}
func (p *peer) Disable(_ bool, _ *bool) error {
	return p.control(func(s *Service) error { return s.system.Disable() })
}
func (p *peer) OfferHelper(_ bool, out *bool) error {
	*out = p.s.system.OfferHelper()
	return nil
}
func (p *peer) InstallHelper(_ bool, out *SystemResult) error {
	return p.control(func(s *Service) error {
		var err error
		out.Ready, out.Message, err = s.system.InstallHelper()
		return err
	})
}
