package egress

import (
	"errors"
	"net"
	"net/netip"
	"strings"
	"sync/atomic"
	"syscall"

	"golang.org/x/net/route"
	"golang.org/x/sys/unix"
)

type interfaces struct{ v4, v6 int }

var current atomic.Pointer[interfaces]

func Reset() { current.Store(nil) }

// Read the unscoped default routes, never the /1 routes installed on utun.
// Do not select a different VPN as an underlay.
func Refresh() error {
	next := new(interfaces)
	raw, err := route.FetchRIB(unix.AF_UNSPEC, route.RIBTypeRoute, 0)
	if err != nil {
		return err
	}
	messages, err := route.ParseRIB(route.RIBTypeRoute, raw)
	if err != nil {
		return err
	}
	for _, message := range messages {
		r, ok := message.(*route.RouteMessage)
		if !ok || r.Index == 0 || r.Flags&(unix.RTF_UP|unix.RTF_IFSCOPE|unix.RTF_HOST|unix.RTF_REJECT|unix.RTF_BLACKHOLE) != unix.RTF_UP || len(r.Addrs) <= unix.RTAX_NETMASK {
			continue
		}
		var slot *int
		switch a := r.Addrs[unix.RTAX_DST].(type) {
		case *route.Inet4Addr:
			if a.IP != [4]byte{} {
				continue
			}
			slot = &next.v4
		case *route.Inet6Addr:
			if a.IP != [16]byte{} {
				continue
			}
			slot = &next.v6
		default:
			continue
		}
		switch mask := r.Addrs[unix.RTAX_NETMASK].(type) {
		case *route.Inet4Addr:
			if mask.IP != [4]byte{} {
				continue
			}
		case *route.Inet6Addr:
			if mask.IP != [16]byte{} {
				continue
			}
		case nil:
		default:
			continue
		}
		nic, err := net.InterfaceByIndex(r.Index)
		if err != nil || nic.Flags&net.FlagLoopback != 0 || strings.HasPrefix(nic.Name, "utun") {
			continue
		}
		*slot = r.Index
	}
	if *next == (interfaces{}) {
		if current.Load() != nil {
			current.Store(next)
		}
		return errors.New("未找到可用的物理默认路由，请检查网络或其他 VPN")
	}
	current.Store(next)
	return nil
}

func configure(d *net.Dialer) {
	d.Control = bind
	if current.Load() != nil {
		// Resolve the proxy host without sending bootstrap queries into
		// the tunnel that is waiting for this very dial to finish.
		dns := &net.Dialer{Control: bind, Timeout: d.Timeout}
		d.Resolver = &net.Resolver{PreferGo: true, Dial: dns.DialContext}
	}
}

func bind(network, address string, raw syscall.RawConn) error {
	nic := current.Load()
	if nic == nil {
		return nil
	}
	if ap, err := netip.ParseAddrPort(address); err == nil && ap.Addr().Unmap().IsLoopback() {
		return nil
	}
	level, opt, index := unix.IPPROTO_IP, unix.IP_BOUND_IF, nic.v4
	if strings.HasSuffix(network, "6") {
		level, opt, index = unix.IPPROTO_IPV6, unix.IPV6_BOUND_IF, nic.v6
	}
	if index == 0 {
		return unix.ENETUNREACH
	}
	var setErr error
	if err := raw.Control(func(fd uintptr) { setErr = unix.SetsockoptInt(int(fd), level, opt, index) }); err != nil {
		return err
	}
	return setErr
}
