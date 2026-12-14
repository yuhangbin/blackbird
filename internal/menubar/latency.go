package menubar

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"sync"
	"time"

	"blackbird/internal/core"
	"blackbird/internal/daemon"
)

type measurements struct {
	delays           map[string]time.Duration
	running          map[string]bool
	completed, total int
	active           bool
}

// Only the action loop starts and stops runs. Workers and the observer share
// results, never the menu or node selection.
type latencyChecks struct {
	mu     sync.Mutex
	state  measurements
	cancel context.CancelFunc
	done   chan struct{}
}

func (b *latencyChecks) snapshot(delays map[string]time.Duration) measurements {
	b.mu.Lock()
	defer b.mu.Unlock()
	view := b.state
	view.running = maps.Clone(view.running)
	if delays != nil && !view.active {
		view.delays = delays
	} else {
		view.delays = maps.Clone(view.delays)
	}
	return view
}

func (b *latencyChecks) stop() {
	if b.cancel != nil {
		b.cancel()
		<-b.done
		b.cancel = nil
	}
}

// Older daemons only return measurements in Attach. Read a short-lived
// snapshot on startup and after edits, never on every traffic tick.
func (b *latencyChecks) restore(socket string) {
	b.mu.Lock()
	active := b.state.active
	b.mu.Unlock()
	if active {
		return
	}
	c, err := daemon.Dial(socket)
	if err != nil {
		return
	}
	initial, err := c.Attach("")
	c.Close()
	if err == nil {
		b.mu.Lock()
		if !b.state.active {
			b.state.delays = initial.Latency
		}
		b.mu.Unlock()
	}
}

func plan(cfg core.Settings) []core.Node {
	var queue []core.Node
	seen := make(map[string]bool)
	for _, sub := range cfg.Subscriptions {
		for _, n := range sub.Nodes {
			if !n.Supported() || seen[n.ID] || core.PremiumRate(n.Name) != "" {
				continue
			}
			seen[n.ID] = true
			queue = append(queue, n)
		}
	}
	return queue
}

func (b *latencyChecks) start(ctx context.Context, o Options) error {
	c, err := daemon.Open(o.Socket, o.File, o.Listen)
	if err != nil {
		return err
	}
	initial, err := c.Attach("")
	if err != nil {
		c.Close()
		return err
	}
	queue := plan(initial.Settings)
	if len(queue) == 0 {
		c.Close()
		return errors.New("没有可测速的普通节点")
	}
	b.begin(ctx, queue, initial.Latency, c.Probe, func() { c.Close() })
	return nil
}

func (b *latencyChecks) begin(ctx context.Context, queue []core.Node, delays map[string]time.Duration, probe func(context.Context, core.Node) (time.Duration, error), closeClient func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	b.cancel, b.done = cancel, done
	if delays == nil {
		delays = make(map[string]time.Duration)
	}
	b.mu.Lock()
	b.state = measurements{active: true, delays: delays, running: make(map[string]bool), total: len(queue)}
	b.mu.Unlock()
	var workers sync.WaitGroup
	for range min(3, len(queue)) {
		workers.Go(func() {
			for {
				b.mu.Lock()
				if ctx.Err() != nil || len(queue) == 0 {
					b.mu.Unlock()
					return
				}
				n := queue[0]
				queue = queue[1:]
				b.state.running[n.ID] = true
				b.mu.Unlock()

				d, err := probe(ctx, n)
				b.mu.Lock()
				delete(b.state.running, n.ID)
				if ctx.Err() == nil {
					if err != nil {
						d = -1
					}
					b.state.delays[n.ID] = d
					b.state.completed++
				}
				b.mu.Unlock()
			}
		})
	}
	go func() {
		workers.Wait()
		cancel()
		closeClient()
		b.mu.Lock()
		b.state.active = false
		b.mu.Unlock()
		close(done)
	}()
}

func (v measurements) label(id string) string {
	if v.running[id] {
		return "测速中"
	}
	d, ok := v.delays[id]
	if !ok {
		return "未测"
	}
	if d < 0 {
		return "失败"
	}
	return fmt.Sprintf("%d ms", d.Milliseconds())
}
