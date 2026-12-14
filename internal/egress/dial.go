// Package egress owns the daemon's physical-network socket policy. The TUN
// routes are machine-wide, so probes and explicit proxy listeners must use
// the same policy as transparent flows, including during a node switch.
package egress

import (
	"context"
	"net"
	"time"
)

func Dial(ctx context.Context, network, address string) (net.Conn, error) {
	d := net.Dialer{Timeout: 15 * time.Second}
	configure(&d)
	return d.DialContext(ctx, network, address)
}
