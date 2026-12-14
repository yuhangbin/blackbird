package menubar

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"blackbird/internal/core"
	"blackbird/internal/vless"
)

func testNodes(names ...string) []core.Node {
	var nodes []core.Node
	for _, name := range names {
		nodes = append(nodes, core.Node{ID: name, Name: name, Protocol: "VLESS", VLESS: &vless.Config{}})
	}
	return nodes
}

func TestProbePlanAndMenu(t *testing.T) {
	nodes := testNodes("A", "B", "C 3倍")
	nodes = append(nodes, core.Node{Name: "unsupported", ID: "u"})
	cfg := core.Settings{Selected: "B", Subscriptions: []core.Subscription{{Nodes: nodes}}}
	if q := plan(cfg); len(q) != 2 || q[0].ID != "A" || q[1].ID != "B" {
		t.Fatal("unexpected batch")
	}
	idle := nodeMenu(cfg, measurements{})
	if len(idle) != 5 || idle[0].Button != "批量测速" || idle[0].Action != "probe-all" || idle[1].Title != "" || idle[2].Action != "node:A" {
		t.Fatal("expected one batch control, separator and three nodes", idle)
	}
	v := measurements{active: true, total: 2, completed: 1, running: map[string]bool{"B": true}, delays: map[string]time.Duration{"A": 123 * time.Millisecond, "B": -1}}
	menu := nodeMenu(cfg, v)
	if menu[0].Action != "probe-stop" || menu[0].Title != "测速中   1 / 2" || menu[0].Button != "停止" || menu[0].Progress != 0.5 {
		t.Fatal(menu[:2])
	}
	rows := menu[2:]
	if len(rows) != 3 || rows[0].Delay != "123 ms" || rows[1].Delay != "测速中" || !rows[1].Checked || rows[1].Action != "node:B" || rows[2].Delay != "未测" {
		t.Fatal(rows)
	}
	v.active = false
	v.completed = v.total
	v.running = nil
	menu = nodeMenu(cfg, v)
	if menu[0].Action != "probe-all" || menu[0].Title != "已完成   2 / 2" || menu[0].Progress != 1 || menu[0].Button != "重新测速" || menu[3].Delay != "失败" {
		t.Fatal(menu)
	}
	cfg.Subscriptions = append(cfg.Subscriptions, core.Subscription{ID: "2", Nodes: testNodes("D")})
	groups := nodeMenu(cfg, v)
	if groups[2].Children[1].Action != "node:B" || groups[3].Children[0].Action != "node:D" {
		t.Fatal("grouped actions mixed up")
	}
}

func TestCancelLatencyPreservesCompleted(t *testing.T) {
	var b latencyChecks
	var calls atomic.Int32
	entered := make(chan struct{}, 10)
	closed := make(chan struct{})
	probe := func(ctx context.Context, n core.Node) (time.Duration, error) {
		calls.Add(1)
		if n.ID == "a" {
			return time.Millisecond * 73, nil
		}
		entered <- struct{}{}
		<-ctx.Done()
		return 0, ctx.Err()
	}
	b.begin(t.Context(), testNodes("a", "b", "c", "d", "e"), map[string]time.Duration{"d": 21 * time.Millisecond}, probe, func() { close(closed) })
	for range 3 {
		select {
		case <-entered:
		case <-time.After(time.Second):
			t.Fatal("missing worker")
		}
	}
	active := b.snapshot(nil)
	if len(active.running) != 3 || active.completed != 1 {
		t.Fatal(active)
	}
	b.stop()
	select {
	case <-closed:
	default:
		t.Fatal("editing lease retained")
	}
	result := b.snapshot(nil)
	button := nodeMenu(core.Settings{Subscriptions: []core.Subscription{{Nodes: testNodes("a", "b", "c", "d", "e")}}}, result)[0]
	if button.Title != "已停止   1 / 5" || button.Action != "probe-all" || button.Progress != 0.2 {
		t.Fatal(button)
	}
	if result.active || result.total != 5 || result.label("a") != "73 ms" || result.label("b") != "未测" || result.label("d") != "21 ms" || calls.Load() != 4 {
		t.Fatal(result, calls.Load())
	}
	if active.label("d") != "测速中" {
		t.Fatal("observer snapshot was mutated")
	}
}

func TestProbeFailuresAndSharedResults(t *testing.T) {
	var b latencyChecks
	b.begin(t.Context(), testNodes("A"), nil, func(context.Context, core.Node) (time.Duration, error) {
		return 0, errors.New("unreachable")
	}, func() {})
	select {
	case <-b.done:
	case <-time.After(time.Second):
		t.Fatal("did not finish")
	}
	if b.snapshot(nil).label("A") != "失败" {
		t.Fatal("lost failed test")
	}
	if b.snapshot(map[string]time.Duration{"A": 34 * time.Millisecond}).label("A") != "34 ms" {
		t.Fatal("daemon result not shared")
	}
	if b.snapshot(map[string]time.Duration{}).label("A") != "未测" {
		t.Fatal("stale measurement after refresh")
	}
}
