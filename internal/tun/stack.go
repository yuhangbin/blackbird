// Package tun adapts Darwin IP datagrams to the proxy's stream interface.
package tun

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv6"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
	"gvisor.dev/gvisor/pkg/waiter"
)

// utun uses a network-order Darwin address family, not an Ethernet header.
const (
	af4 = 2
	af6 = 30
	mtu = 1500
	nic = 1
)

type Handler interface {
	TunnelTCP(context.Context, net.Conn, netip.AddrPort)
	TunnelDNS(context.Context, string, netip.AddrPort, []byte) ([]byte, error)
}

type Engine struct {
	ctx             context.Context
	cancel          context.CancelCauseFunc
	dev             io.ReadWriteCloser
	stack           *stack.Stack
	link            *channel.Endpoint
	handler         Handler
	done            chan struct{}
	pumps           sync.WaitGroup
	gate            sync.Mutex
	workers         sync.WaitGroup
	slots, dnsSlots chan struct{}
	blocked         atomic.Uint64
}

// Start takes ownership of the device. Each read or write is one datagram.
// Start both pumps before the privileged helper enables the routes.
func Start(dev io.ReadWriteCloser, h Handler) (*Engine, error) {
	ctx, cancel := context.WithCancelCause(context.Background())
	s := stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol, ipv6.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol},
	})
	e := &Engine{ctx: ctx, cancel: cancel, dev: dev, stack: s, handler: h, done: make(chan struct{}),
		link: channel.New(512, mtu, ""), slots: make(chan struct{}, 1024), dnsSlots: make(chan struct{}, 128)}
	for _, step := range []func() tcpip.Error{
		func() tcpip.Error { return s.CreateNIC(nic, e.link) },
		func() tcpip.Error { return s.SetPromiscuousMode(nic, true) },
		func() tcpip.Error { return s.SetSpoofing(nic, true) },
	} {
		if err := step(); err != nil {
			cancel(nil)
			dev.Close()
			s.Destroy()
			e.link.Close()
			return nil, fmt.Errorf("初始化 TUN 协议栈: %s", err)
		}
	}
	s.SetRouteTable([]tcpip.Route{{Destination: header.IPv4EmptySubnet, NIC: nic}, {Destination: header.IPv6EmptySubnet, NIC: nic}})
	s.SetTransportProtocolHandler(tcp.ProtocolNumber, tcp.NewForwarder(s, 0, 256, e.tcp).HandlePacket)
	s.SetTransportProtocolHandler(udp.ProtocolNumber, e.udp)
	e.pumps.Add(2)
	go e.read()
	go e.write()
	go e.shutdown()
	return e, nil
}

func (e *Engine) Done() <-chan struct{} { return e.done }
func (e *Engine) Err() error            { return context.Cause(e.ctx) }
func (e *Engine) Blocked() uint64       { return e.blocked.Load() }
func (e *Engine) Close()                { e.cancel(nil); <-e.done }

func (e *Engine) shutdown() {
	<-e.ctx.Done()
	e.dev.Close()
	e.pumps.Wait()
	// A TCP callback can have been scheduled but not yet run. After this
	// barrier begin rejects it, so no new worker can join Wait.
	e.gate.Lock()
	e.gate.Unlock()
	e.stack.Close()
	e.workers.Wait()
	e.stack.Wait()
	e.link.Close()
	close(e.done)
}
func (e *Engine) begin(slots chan struct{}) bool {
	e.gate.Lock()
	defer e.gate.Unlock()
	if e.ctx.Err() != nil {
		return false
	}
	select {
	case slots <- struct{}{}:
		e.workers.Add(1)
		return true
	default:
		return false
	}
}
func (e *Engine) end(slots chan struct{}) { <-slots; e.workers.Done() }

func (e *Engine) read() {
	defer e.pumps.Done()
	buf := make([]byte, 65540)
	for e.ctx.Err() == nil {
		n, err := e.dev.Read(buf)
		if err != nil {
			e.cancel(fmt.Errorf("读取 utun: %w", err))
			return
		}
		if n < 5 {
			continue
		}
		var proto tcpip.NetworkProtocolNumber
		switch binary.BigEndian.Uint32(buf[:4]) {
		case af4:
			if buf[4]>>4 != 4 {
				continue
			}
			proto = ipv4.ProtocolNumber
		case af6:
			if buf[4]>>4 != 6 {
				continue
			}
			proto = ipv6.ProtocolNumber
		default:
			continue
		}
		packet := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(buf[4:n])})
		e.link.InjectInbound(proto, packet)
		packet.DecRef()
	}
}
func (e *Engine) write() {
	defer e.pumps.Done()
	buf := make([]byte, 4, 65540)
	for e.ctx.Err() == nil {
		pkt := e.link.ReadContext(e.ctx)
		if pkt == nil {
			return
		}
		buf = buf[:4]
		switch pkt.NetworkProtocolNumber {
		case ipv4.ProtocolNumber:
			binary.BigEndian.PutUint32(buf, af4)
		case ipv6.ProtocolNumber:
			binary.BigEndian.PutUint32(buf, af6)
		default:
			pkt.DecRef()
			continue
		}
		for _, slice := range pkt.AsSlices() {
			buf = append(buf, slice...)
		}
		pkt.DecRef()
		n, err := e.dev.Write(buf)
		if err == nil && n != len(buf) {
			err = io.ErrShortWrite
		}
		if err != nil {
			e.cancel(fmt.Errorf("写入 utun: %w", err))
			return
		}
	}
}
func target(id stack.TransportEndpointID) netip.AddrPort {
	a, _ := netip.AddrFromSlice(id.LocalAddress.AsSlice())
	return netip.AddrPortFrom(a.Unmap(), id.LocalPort)
}
func (e *Engine) tcp(req *tcp.ForwarderRequest) {
	if !e.begin(e.slots) {
		req.Complete(true)
		return
	}
	defer e.end(e.slots)
	dst := target(req.ID())
	var q waiter.Queue
	ep, err := req.CreateEndpoint(&q)
	req.Complete(err != nil)
	if err != nil {
		return
	}
	c := gonet.NewTCPConn(&q, ep)
	defer c.Close()
	stop := context.AfterFunc(e.ctx, func() { c.Close() })
	defer stop()
	e.handler.TunnelTCP(e.ctx, c, dst)
}

// UDP other than DNS is rejected by netstack, never dialed directly.
func (e *Engine) udp(id stack.TransportEndpointID, pkt *stack.PacketBuffer) bool {
	if id.LocalPort != 53 || !e.begin(e.dnsSlots) {
		e.blocked.Add(1)
		return false
	}
	var q waiter.Queue
	ep, err := udp.NewForwarderRequest(e.stack, id, pkt).CreateEndpoint(&q)
	if err != nil {
		e.end(e.dnsSlots)
		return false
	}
	c := gonet.NewUDPConn(&q, ep)
	go func() {
		defer e.end(e.dnsSlots)
		defer c.Close()
		stop := context.AfterFunc(e.ctx, func() { c.Close() })
		defer stop()
		query := make([]byte, 4096)
		for e.ctx.Err() == nil {
			c.SetReadDeadline(time.Now().Add(4 * time.Second))
			n, err := c.Read(query)
			if err != nil {
				return
			}
			reply, err := e.handler.TunnelDNS(e.ctx, c.RemoteAddr().String(), target(id), query[:n])
			if err != nil || e.ctx.Err() != nil {
				return
			}
			if _, err = c.Write(reply); err != nil {
				return
			}
		}
	}()
	return true
}
