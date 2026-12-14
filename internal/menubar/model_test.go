package menubar

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"blackbird/internal/core"
	"blackbird/internal/daemon"
	"blackbird/internal/vless"
)

func TestRateUsesSessionUptime(t *testing.T) {
	var m meter
	s := core.Status{Listening: true, Started: time.Now(), Uptime: time.Hour, Uploaded: 12345678, Downloaded: 500}
	check := func(up, down uint64) {
		t.Helper()
		u, d := m.sample(s)
		if u != up || d != down {
			t.Fatalf("rates = %d/%d, want %d/%d", u, d, up, down)
		}
	}
	check(0, 0)
	s.Uptime += 2500 * time.Millisecond
	s.Uploaded += 250
	s.Downloaded += 5120
	check(100, 2048)
	s.Started = s.Started.Add(time.Hour)
	s.Uptime += time.Second
	s.Uploaded += 1000
	check(0, 0)
	s.Downloaded = 0
	s.Uptime += time.Second
	check(0, 0)
}

func TestMenuStates(t *testing.T) {
	cfg := core.Settings{Mode: core.Global, Selected: "n", Subscriptions: []core.Subscription{
		{URL: "https://example.org/list?secret=never-show", Nodes: []core.Node{
			{ID: "n", Name: "Hong Kong", Protocol: "VLESS", VLESS: &vless.Config{UUID: "never-show"}},
			{ID: "x", Name: "unsupported", Protocol: "unsupported"},
		}},
	}}
	var m meter
	st := daemon.Status{PID: 123, Mode: core.Global, Node: "Hong Kong"}
	for _, tc := range []struct {
		listening     bool
		remote, state string
	}{
		{false, "", "idle"}, {true, "未验证", "pending"}, {true, "测试失败", "error"}, {true, "已收响应", "ok"},
	} {
		st.Proxy.Listening, st.Proxy.Remote = tc.listening, tc.remote
		v := present(st, cfg, nil, &m, measurements{})
		if v.State != tc.state {
			t.Fatalf("remote %s: %s", tc.remote, v.State)
		}
		data, err := json.Marshal(v)
		if err != nil || strings.Contains(string(data), "never-show") || strings.Contains(string(data), "unsupported") {
			t.Fatal("menu exposed credentials or offered incompatible node")
		}
		if !strings.Contains(string(data), "node:n") || strings.Contains(string(data), "tun-on") {
			t.Fatal("unsupported control or missing node")
		}
	}
	st.SupportsTunnel = true
	st.Mode = core.DirectMode
	st.System.Managed = true
	st.Proxy.Remote = "无需节点"
	v := present(st, cfg, nil, &m, measurements{})
	data, _ := json.Marshal(v)
	if !strings.Contains(string(data), "tun-on") || !strings.Contains(string(data), "system-off") || v.State != "ok" || !strings.Contains(v.Subtitle, "本机直连") {
		t.Fatal("direct/tunnel/system state")
	}
}
