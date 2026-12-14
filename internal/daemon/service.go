package daemon

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/rpc"
	"os"
	"path/filepath"
	"sync"
	"time"

	"blackbird/internal/core"
	"blackbird/internal/georules"
	"blackbird/internal/systemproxy"
	"blackbird/internal/tun"
)

type systemController interface {
	Recover() error
	Status() (systemproxy.Status, error)
	Enable(address, token string) error
	Disable() error
	Close() error
	OfferHelper() bool
	InstallHelper() (bool, string, error)
}

type Service struct {
	session  core.Controller
	tunnel   *tun.Engine
	system   systemController
	recovery string
	lists    *georules.Store
	listMu   sync.Mutex
	rules    RuleState
	next     time.Time

	mu       sync.Mutex // serialize control changes, including system proxy restoration
	monitor  bool
	latency  map[string]time.Duration
	owner    *peer
	stopping bool
	listener net.Listener
	shutdown *peer
}

func New(file, listen, dir string) (*Service, error) {
	cfg, err := core.Load(file)
	if err != nil {
		return nil, err
	}
	lists := georules.Open(filepath.Join(filepath.Dir(file), "rules"))
	return &Service{
		lists: lists, next: lists.NextCheck(),
		session: core.Controller{ConnectionSession: core.NewConnectionSession(lists), Path: file, Listen: listen, Settings: cfg},
		system:  systemproxy.NewClient(dir),
		latency: make(map[string]time.Duration),
	}, nil
}

// Serve is the only process allowed to recover and own the system proxy.
// Closing an individual console connection never calls system.Close.
func (s *Service) Serve(ctx context.Context, path string) (err error) {
	listener, lock, err := bind(path)
	if err != nil {
		return err
	}
	s.listener = listener
	if e := s.system.Recover(); e != nil {
		s.recovery = e.Error()
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { listener.Close() })
	defer stop()
	go s.maintain(ctx)
	for {
		conn, e := listener.Accept()
		if e != nil {
			if !errors.Is(e, net.ErrClosed) {
				err = e
			}
			break
		}
		go s.servePeer(ctx, conn)
	}
	listener.Close()
	s.mu.Lock()
	s.stopping = true
	stopping := s.shutdown
	s.stopTunnel("")
	if e := s.system.Close(); e != nil {
		err = errors.Join(err, fmt.Errorf("请运行 blackbird restore-proxy 重试 · %w", e))
	}
	s.session.Stop()
	s.mu.Unlock()
	lock.Close()
	if stopping != nil {
		// Only acknowledge stop after releasing both listeners and the lock.
		close(stopping.stopped)
		select {
		case <-stopping.done:
		case <-time.After(2 * time.Second):
		}
	}
	return err
}

func (s *Service) maintain(ctx context.Context) {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		s.updateRules(ctx, false)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		// Also restore if the accept loop failed while no TUI was present.
		if !s.session.Snapshot().Listening && s.mu.TryLock() {
			if s.monitor && !s.stopping && !s.session.Snapshot().Listening {
				s.monitor = false
				s.stopTunnel("")
				if err := s.system.Disable(); err != nil {
					s.recovery = err.Error()
				}
			}
			s.mu.Unlock()
		}
	}
}

func (s *Service) updateRules(ctx context.Context, manual bool) {
	s.listMu.Lock()
	defer s.listMu.Unlock()
	if s.rules.Updating || (!manual && time.Now().Before(s.next)) {
		return
	}
	s.rules.Updating = true
	go func() {
		err := s.lists.Update(ctx)
		s.listMu.Lock()
		defer s.listMu.Unlock()
		s.rules.Updating = false
		s.rules.Failed = err != nil
		s.next = time.Now().Add(georules.RefreshInterval)
	}()
}

type peer struct {
	s             *Service
	ctx, lifetime context.Context
	done          chan struct{}
	probes        sync.Map
	stopped       chan struct{}
}

func (s *Service) servePeer(lifetime context.Context, conn net.Conn) {
	ctx, cancel := context.WithCancel(lifetime)
	defer cancel()
	p := &peer{s: s, ctx: ctx, lifetime: lifetime, done: make(chan struct{})}
	defer close(p.done)
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	server := rpc.NewServer()
	if err := server.RegisterName("Blackbird", p); err != nil {
		conn.Close()
		return
	}
	server.ServeConn(&cancelOnClose{Conn: conn, cancel: cancel})
	s.mu.Lock()
	if s.owner == p {
		s.owner = nil
	}
	s.mu.Unlock()
}

// ServeConn waits for pending handlers before returning. Cancel their outbound
// dials as soon as the terminal goes away, without touching forwarding streams.
type cancelOnClose struct {
	net.Conn
	cancel context.CancelFunc
}

func (c *cancelOnClose) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if err != nil {
		c.cancel()
	}
	return n, err
}

func (p *peer) Attach(listen string, out *Initial) error {
	s := p.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping {
		return ErrOffline
	}
	if s.owner != nil && s.owner.ctx.Err() == nil {
		return errors.New("界面已在其他终端打开，请先在那里按 q 返回后台")
	}
	if listen != "" && listen != s.session.Listen {
		return fmt.Errorf("后台服务使用 %s，请先运行 stop 再更改监听地址", s.session.Listen)
	}
	s.owner = p
	*out = Initial{Listen: s.session.Listen, Settings: s.session.Settings, Recovery: s.recovery, Latency: maps.Clone(s.latency)}
	return nil
}

func (p *peer) Status(_ bool, out *Status) error {
	s := p.s
	s.mu.Lock()
	defer s.mu.Unlock()
	out.PID = os.Getpid()
	out.Latency = maps.Clone(s.latency)
	out.SupportsTunnel = true
	out.Listen = s.session.Listen
	out.Mode = s.session.Settings.Mode
	out.Node = s.session.Settings.Current().Name
	out.Proxy = s.session.Snapshot()
	out.System, _ = s.system.Status()
	out.Recovery = s.recovery
	return nil
}

func (p *peer) Shutdown(_ bool, _ *bool) error {
	s := p.s
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		return ErrOffline
	}
	if err := s.system.Disable(); err != nil {
		s.mu.Unlock()
		return fmt.Errorf("恢复系统代理失败，已保留后台服务和监听 · %w", err)
	}
	s.stopping = true
	p.stopped = make(chan struct{})
	s.shutdown = p
	s.listener.Close()
	s.mu.Unlock()
	<-p.stopped
	return nil
}
