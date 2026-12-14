package core

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"blackbird/internal/egress"
	"blackbird/internal/georules"
)

const DefaultListen = "127.0.0.1:1080"

type ConnectionConfig struct {
	Node  Node
	Mode  ProxyMode
	Rules RuleSet
}

func (s Settings) Config() ConnectionConfig {
	return ConnectionConfig{Node: s.Current(), Mode: s.Mode, Rules: slices.Clone(s.Rules)}
}

func (cfg ConnectionConfig) Ready() bool {
	return cfg.Mode == DirectMode || cfg.Node.Supported()
}

// Keep the user's selection in settings, but detach it from the direct
// listener. Responses from older tunnels must not mark it as proxied.
func (s *ConnectionSession) configure(cfg ConnectionConfig) {
	if cfg.Mode == DirectMode {
		cfg = ConnectionConfig{Mode: DirectMode}
	}
	if s.config.Node.ID != cfg.Node.ID || (s.config.Mode == DirectMode) != (cfg.Mode == DirectMode) {
		s.status.Remote = "未验证"
		s.status.LastError = ""
	}
	if cfg.Mode == DirectMode {
		s.status.Remote = "无需节点"
	}
	s.config = cfg
}

type Status struct {
	TUN, TUNError        string
	UDPBlocked           uint64
	Listening            bool
	Address              string
	Started              time.Time
	Uptime               time.Duration
	Active               int
	Uploaded, Downloaded uint64
	Proxied, Direct      uint64
	LastRoute            Action
	Remote               string
	LastError            string
}

type ConnectionSession struct {
	lists     *georules.Store
	lifecycle sync.Mutex
	mu        sync.Mutex
	wg        sync.WaitGroup
	listener  net.Listener
	cancel    context.CancelFunc
	config    ConnectionConfig
	status    Status
	up, down  atomic.Uint64
	serial    uint64
	flows     map[uint64]*flow
	recent    []Connection
}

func NewConnectionSession(lists *georules.Store) *ConnectionSession {
	return &ConnectionSession{lists: lists}
}

func (s *ConnectionSession) RuleStore() *georules.Store { return s.lists }

// RecordProbe only affects the active node. Testing a different entry in
// the list must not change the status of connections using this session.
func (s *ConnectionSession) RecordProbe(nodeID string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.status.Listening || s.config.Mode == DirectMode || s.config.Node.ID != nodeID {
		return
	}
	if err != nil {
		s.status.Remote = "测试失败"
		s.status.LastError = err.Error()
		return
	}
	s.status.Remote = "HTTPS 可用"
}

func (s *ConnectionSession) Snapshot() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.status
	if st.Listening {
		st.Uptime = time.Since(st.Started)
	}
	st.Uploaded = s.up.Load()
	st.Downloaded = s.down.Load()
	return st
}

func (s *ConnectionSession) Start(address string, cfg ConnectionConfig) error {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	if !cfg.Ready() {
		return errors.New("请先选中兼容节点")
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		return errors.New("无认证代理 仅允许监听回环 IP")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listener != nil {
		return errors.New("代理已在运行")
	}
	l, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.listener, s.cancel = l, cancel
	s.flows = make(map[uint64]*flow)
	s.up.Store(0)
	s.down.Store(0)
	s.status = Status{Listening: true, Address: l.Addr().String(), Started: time.Now(), Remote: "未验证"}
	s.configure(cfg)
	s.wg.Add(1)
	go s.accept(ctx, l)
	return nil
}

// Update applies to new CONNECTs. Existing streams retain the node and
// routing decision they had when opened.
func (s *ConnectionSession) Update(cfg ConnectionConfig) {
	if !cfg.Ready() {
		s.Stop()
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.configure(cfg)
}

func (s *ConnectionSession) Stop() {
	s.stop(nil, nil)
}

func (s *ConnectionSession) stop(failed net.Listener, cause error) {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	s.mu.Lock()
	if failed != nil {
		if s.listener != failed {
			s.mu.Unlock()
			return
		}
		s.status.LastError = cause.Error()
	}
	s.config = ConnectionConfig{}
	if s.listener == nil {
		s.mu.Unlock()
		return
	}
	s.cancel()
	s.cancel = nil
	s.listener.Close()
	s.listener = nil
	s.status.Listening = false
	s.recent = nil
	s.status.Uptime = time.Since(s.status.Started)
	s.status.Remote = ""
	s.mu.Unlock()
	s.wg.Wait()
	s.mu.Lock()
	s.flows = nil
	s.status.Active = 0
	s.mu.Unlock()
}

func (s *ConnectionSession) accept(ctx context.Context, l net.Listener) {
	defer s.wg.Done()
	web := s.startHTTP(ctx, l.Addr())
	for {
		client, err := l.Accept()
		if err != nil {
			if ctx.Err() == nil {
				go s.stop(l, err)
			}
			return
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			defer client.Close()
			stop := context.AfterFunc(ctx, func() { client.Close() })
			defer stop()
			s.handle(ctx, client, web)
		}()
	}
}

func (s *ConnectionSession) fail(ctx context.Context, id string, proxy bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() != nil || (id != "" && s.config.Node.ID != id) {
		return
	}
	if proxy {
		s.status.Remote = "失败"
	}
	s.status.LastError = err.Error()
}

func (s *ConnectionSession) handle(ctx context.Context, raw net.Conn, web *httpListener) {
	raw.SetDeadline(time.Now().Add(12 * time.Second))
	reader := bufio.NewReader(raw)
	first, err := reader.Peek(1)
	if err != nil {
		return
	}
	client := &bufferedConn{Conn: raw, reader: reader}
	if first[0] != 5 {
		web.serve(client)
		return
	}
	host, destination, err := negotiate(client)
	if err != nil {
		if !errors.Is(err, io.EOF) {
			s.fail(ctx, "", false, err)
		}
		return
	}
	client.SetDeadline(time.Time{})
	remote, err := s.open(ctx, client.RemoteAddr().String(), "SOCKS5", host, destination)
	if err != nil {
		reply(client, 5)
		return
	}
	defer remote.Close()
	if reply(client, 0) == nil {
		s.relay(client, remote)
	}
}

// Both HTTP and SOCKS call this once per destination. No proxy error path
// is allowed to call the direct dialer.
func (s *ConnectionSession) open(ctx context.Context, client, inbound, host, destination string) (*outbound, error) {
	return s.openTarget(ctx, client, inbound, host, destination, "")
}
func (s *ConnectionSession) openTarget(ctx context.Context, client, inbound, host, destination, hint string) (*outbound, error) {
	s.mu.Lock()
	if !s.status.Listening || ctx.Err() != nil {
		s.mu.Unlock()
		return nil, net.ErrClosed
	}
	cfg := s.config
	action, rule := cfg.Rules.matchTarget(cfg.Mode, host, hint, s.lists)
	s.serial++
	f := &flow{info: Connection{ID: s.serial, Client: client, Inbound: inbound, Listener: s.status.Address,
		Destination: destination, Started: time.Now(), Mode: cfg.Mode, Rule: rule, Action: action}}
	if inbound == "TUN" || inbound == "TUN DNS" {
		f.info.Listener = s.status.TUN
		if hint != "" {
			f.info.Destination = hint + " (" + destination + ")"
		}
	}
	s.flows[s.serial] = f
	s.status.LastRoute = action
	if action == Direct {
		s.status.Direct++
	} else {
		f.info.NodeID, f.info.NodeName, f.info.Protocol = cfg.Node.ID, cfg.Node.Name, cfg.Node.Protocol
		s.status.Proxied++
	}
	s.status.Active++
	s.mu.Unlock()

	var remote net.Conn
	var err error
	if action == Direct {
		remote, err = egress.Dial(ctx, "tcp", destination)
	} else {
		remote, err = cfg.Node.DialContext(ctx, destination)
	}
	if err != nil {
		s.fail(ctx, cfg.Node.ID, action == Proxy, fmt.Errorf("%s · %w", action, err))
		s.release(f, true)
		return nil, err
	}
	s.mu.Lock()
	f.info.Local, f.info.Peer = remote.LocalAddr().String(), remote.RemoteAddr().String()
	s.mu.Unlock()
	c := &outbound{Conn: remote, session: s, ctx: ctx, id: cfg.Node.ID, action: action, flow: f}
	c.cancel = context.AfterFunc(ctx, func() { remote.Close() })
	return c, nil
}

type outbound struct {
	net.Conn
	flow             *flow
	session          *ConnectionSession
	ctx              context.Context
	id               string
	action           Action
	cancel           func() bool
	closeOnce, first sync.Once
	received         atomic.Bool
}

func (c *outbound) Close() error {
	var err error
	c.closeOnce.Do(func() {
		c.cancel()
		err = c.Conn.Close()
		c.session.release(c.flow, false)
	})
	return err
}
func (c *outbound) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	c.session.up.Add(uint64(n))
	c.flow.up.Add(uint64(n))
	return n, err
}
func (c *outbound) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	s := c.session
	s.down.Add(uint64(n))
	c.flow.down.Add(uint64(n))
	if n > 0 && c.action == Proxy {
		c.first.Do(func() {
			c.received.Store(true)
			s.mu.Lock()
			if s.status.Listening && c.id == s.config.Node.ID {
				s.status.Remote = "已收响应"
			}
			s.mu.Unlock()
		})
	}
	if err != nil && err != io.EOF && !errors.Is(err, net.ErrClosed) {
		s.fail(c.ctx, c.id, c.action == Proxy && !c.received.Load(), fmt.Errorf("%s · %w", c.action, err))
	}
	return n, err
}

func (s *ConnectionSession) relay(client net.Conn, remote *outbound) {
	upload := make(chan error, 1)
	go func() {
		_, err := io.Copy(remote, client)
		if cw, ok := remote.Conn.(interface{ CloseWrite() error }); ok && err == nil {
			cw.CloseWrite()
			remote.SetReadDeadline(time.Now().Add(30 * time.Second))
		} else {
			remote.Close()
		}
		upload <- err
	}()
	_, err := io.Copy(client, remote)
	client.Close()
	remote.Close()
	if upErr := <-upload; err == nil && upErr != nil && !errors.Is(upErr, net.ErrClosed) {
		s.fail(remote.ctx, remote.id, remote.action == Proxy && !remote.received.Load(), fmt.Errorf("%s · %w", remote.action, upErr))
	}
}
