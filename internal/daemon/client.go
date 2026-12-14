package daemon

import (
	"context"
	"errors"
	"net"
	"net/rpc"
	"sync"
	"sync/atomic"
	"time"

	"blackbird/internal/core"
	"blackbird/internal/systemproxy"
)

// Client keeps a single connection for the console's lifetime. Never reconnect
// mid-command: a restarted process may have a different configuration.
type Client struct {
	rpc          *rpc.Client
	serial       atomic.Uint64
	rules        atomic.Value
	disconnected chan struct{}
	once         sync.Once
}

func newClient(conn net.Conn) *Client {
	return &Client{rpc: rpc.NewClient(conn), disconnected: make(chan struct{})}
}
func (c *Client) Close() error          { return c.rpc.Close() }
func (c *Client) Done() <-chan struct{} { return c.disconnected }

func (c *Client) call(method string, arg, out any) error {
	err := c.rpc.Call("Blackbird."+method, arg, out)
	var appErr rpc.ServerError
	if err != nil && !errors.As(err, &appErr) {
		c.once.Do(func() { close(c.disconnected) })
		return ErrOffline
	}
	return err
}
func (c *Client) Attach(listen string) (Initial, error) {
	var v Initial
	err := c.call("Attach", listen, &v)
	return v, err
}
func (c *Client) Inspect() (Status, error) {
	var v Status
	err := c.call("Status", false, &v)
	return v, err
}
func (c *Client) Shutdown() error {
	return c.call("Shutdown", false, new(bool))
}
func (c *Client) Start(next core.Settings) error {
	return c.call("Start", next.Selected, new(bool))
}
func (c *Client) Save(next core.Settings) error {
	return c.call("Save", next, new(bool))
}
func (c *Client) Stop() error {
	return c.call("Stop", false, new(bool))
}
func (c *Client) Snapshot() core.Status {
	var v Snapshot
	if err := c.call("Snapshot", false, &v); err != nil {
		return core.Status{LastError: err.Error()}
	}
	c.rules.Store(v.Rules)
	return v.Proxy
}
func (c *Client) Rules() RuleState {
	state, _ := c.rules.Load().(RuleState)
	return state
}
func (c *Client) Refresh() error {
	return c.call("Refresh", false, new(bool))
}
func (c *Client) Connections() ([]core.Connection, []core.Connection) {
	var out Connections
	c.call("Connections", false, &out)
	return out.Active, out.Recent
}

func (c *Client) probe(ctx context.Context, n core.Node, exit core.Action) (ProbeResult, error) {
	if err := ctx.Err(); err != nil {
		return ProbeResult{}, err
	}
	q := ProbeRequest{ID: c.serial.Add(1), Node: n.ID, Exit: exit}
	var v ProbeResult
	call := c.rpc.Go("Blackbird.Probe", q, &v, nil)
	select {
	case <-ctx.Done():
		c.rpc.Go("Blackbird.Cancel", q.ID, new(bool), nil)
		return ProbeResult{}, ctx.Err()
	case result := <-call.Done:
		return v, result.Error
	}
}
func (c *Client) Probe(ctx context.Context, n core.Node) (time.Duration, error) {
	v, err := c.probe(ctx, n, "")
	return v.Duration, err
}
func (c *Client) ExitIP(ctx context.Context, n core.Node, exit core.Action) (string, error) {
	v, err := c.probe(ctx, n, exit)
	return v.IP, err
}
func (c *Client) RecordProbe(id string, err error) {
	q := ProbeStatus{Node: id}
	if err != nil {
		q.Failure = err.Error()
	}
	c.call("RecordProbe", q, new(bool))
}

func (c *Client) Status() (systemproxy.Status, error) {
	var out SystemResult
	err := c.call("System", false, &out)
	return out.Status, err
}
func (c *Client) Disable() error {
	return c.call("Disable", false, new(bool))
}
func (c *Client) Enable(address, token string) error {
	var out SystemResult
	err := c.call("Enable", SystemRequest{Address: address, Token: token}, &out)
	if out.Conflict != nil {
		return out.Conflict
	}
	return err
}
func (c *Client) OfferHelper() bool {
	var offer bool
	c.call("OfferHelper", false, &offer)
	return offer
}
func (c *Client) InstallHelper() (bool, string, error) {
	var out SystemResult
	err := c.call("InstallHelper", false, &out)
	return out.Ready, out.Message, err
}
