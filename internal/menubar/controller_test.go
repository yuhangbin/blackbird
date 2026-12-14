package menubar

import (
	"context"
	"errors"
	"testing"
	"time"

	"blackbird/internal/core"
	"blackbird/internal/daemon"
	"blackbird/internal/systemproxy"
	"blackbird/internal/vless"
)

type recordControl struct {
	st       daemon.Status
	saved    core.Settings
	probeErr error
	probes   int
	tokens   []string
}

func (c *recordControl) Start(s core.Settings) error {
	c.saved = s
	c.st.Proxy.Listening = true
	return nil
}
func (c *recordControl) Stop() error                     { c.st.Proxy.Listening = false; return nil }
func (c *recordControl) Save(s core.Settings) error      { c.saved = s; return nil }
func (c *recordControl) Inspect() (daemon.Status, error) { return c.st, nil }
func (c *recordControl) Enable(_ string, token string) error {
	c.tokens = append(c.tokens, token)
	if token == "" {
		return &systemproxy.Conflict{Token: "confirmed"}
	}
	return nil
}
func (c *recordControl) Disable() error       { return nil }
func (c *recordControl) Tunnel(on bool) error { return errors.New("unexpected TUN change") }
func (c *recordControl) Probe(context.Context, core.Node) (time.Duration, error) {
	c.probes++
	return time.Millisecond, c.probeErr
}
func (c *recordControl) RecordProbe(string, error) {}

func TestChangeGuards(t *testing.T) {
	no := func(string, string) bool { return false }
	yes := func(string, string) bool { return true }
	c := &recordControl{}
	c.st.Proxy.Listening = true
	c.st.Mode = core.Global
	cfg := core.Settings{Mode: core.Global, Selected: "a", Subscriptions: []core.Subscription{{Nodes: []core.Node{
		{ID: "a", Name: "A", Protocol: "VLESS", VLESS: &vless.Config{}},
		{ID: "b", Name: "B 3倍", Protocol: "VLESS", VLESS: &vless.Config{}},
	}}}}
	if err := change(t.Context(), c, cfg, "node:b", no); err != nil || c.probes != 0 || c.saved.Selected != "" {
		t.Fatal("unconfirmed high-cost connection")
	}
	c.probeErr = errors.New("offline")
	if err := change(t.Context(), c, cfg, "node:b", yes); err == nil || c.saved.Selected != "" {
		t.Fatal("failed probe changed selection")
	}
	c.probeErr = nil
	if err := change(t.Context(), c, cfg, "node:b", yes); err != nil || c.saved.Selected != "b" {
		t.Fatal("verified selection not saved")
	}
	if err := change(t.Context(), c, cfg, "system-on", no); err != nil || len(c.tokens) != 1 {
		t.Fatal("existing proxy overwritten")
	}
	if err := change(t.Context(), c, cfg, "system-on", yes); err != nil || len(c.tokens) != 3 || c.tokens[2] != "confirmed" {
		t.Fatal("missing explicit conflict token")
	}
	if err := change(t.Context(), c, cfg, "tun-on", no); err != nil {
		t.Fatal(err)
	}
}
