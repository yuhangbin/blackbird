package core

import (
	"cmp"
	"slices"
	"sync/atomic"
	"time"
)

// Connection contains only endpoint and routing metadata. The remote peer of
// a proxied TCP stream is the node, not necessarily its public egress address.
type Connection struct {
	ID                         uint64
	Started, Ended             time.Time
	Client, Inbound, Listener  string
	Local, Peer, Destination   string
	Mode                       ProxyMode
	Action                     Action
	Rule                       Rule
	NodeID, NodeName, Protocol string
	Uploaded, Downloaded       uint64
	DialFailed                 bool
}

type flow struct {
	info     Connection // protected by ConnectionSession.mu
	up, down atomic.Uint64
}

func (f *flow) snapshot() Connection {
	c := f.info
	c.Uploaded, c.Downloaded = f.up.Load(), f.down.Load()
	return c
}

const RecentLimit = 32

func (s *ConnectionSession) release(f *flow, failed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.flows[f.info.ID] != f {
		return // A previous listener's HTTP transport finished closing.
	}
	delete(s.flows, f.info.ID)
	s.status.Active = len(s.flows)
	if !s.status.Listening {
		return
	}
	c := f.snapshot()
	c.Ended, c.DialFailed = time.Now(), failed
	if len(s.recent) == RecentLimit {
		s.recent = s.recent[:RecentLimit-1]
	}
	s.recent = slices.Insert(s.recent, 0, c)
}

// Connections is separate from Snapshot so the dashboard doesn't copy the
// connection list on each keystroke. Recent contains short-lived requests too.
func (s *ConnectionSession) Connections() (active, recent []Connection) {
	s.mu.Lock()
	active = make([]Connection, 0, len(s.flows))
	for _, f := range s.flows {
		active = append(active, f.snapshot())
	}
	recent = slices.Clone(s.recent)
	s.mu.Unlock()
	slices.SortFunc(active, func(a, b Connection) int { return cmp.Compare(a.ID, b.ID) })
	return active, recent
}
