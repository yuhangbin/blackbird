package vless

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"blackbird/internal/egress"
)

func request(user [16]byte, destination string) ([]byte, error) {
	host, p, err := net.SplitHostPort(destination)
	if err != nil {
		return nil, err
	}
	port, err := strconv.ParseUint(p, 10, 16)
	if err != nil || port == 0 || host == "" || len(host) > 255 {
		return nil, errors.New("无效的 VLESS 目标")
	}
	b := append([]byte{0}, user[:]...)
	// Addons is a single protobuf string (field 1). Command 1 is TCP.
	b = append(b, byte(2+len(flow)), 0x0a, byte(len(flow)))
	b = append(b, flow...)
	b = binary.BigEndian.AppendUint16(append(b, 1), uint16(port))
	if ip, err := netip.ParseAddr(host); err == nil {
		ip = ip.Unmap()
		kind := byte(1)
		if ip.Is6() {
			kind = 3
		}
		b = append(b, kind)
		b = append(b, ip.AsSlice()...)
	} else {
		b = append(b, 2, byte(len(host)))
		b = append(b, host...)
	}
	return b, nil
}

func (c Config) DialContext(ctx context.Context, destination string) (net.Conn, error) {
	cred, err := c.validate()
	if err != nil {
		return nil, err
	}
	header, err := request(cred.user, destination)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	tcp, err := egress.Dial(ctx, "tcp", c.Address)
	if err != nil {
		return nil, fmt.Errorf("节点 TCP 连接失败: %w", err)
	}
	stop := context.AfterFunc(ctx, func() { tcp.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	tcp.SetDeadline(deadline)
	outer, err := reality(ctx, tcp, c, cred)
	if err != nil {
		tcp.Close()
		return nil, fmt.Errorf("REALITY: %w", err)
	}
	// Send a zero-content Vision frame so server-first protocols can respond.
	header = append(header, cred.user[:]...)
	if _, err = outer.Write(frame(header, more, nil)); err != nil {
		tcp.Close()
		return nil, err
	}
	if !stop() {
		tcp.Close()
		return nil, ctx.Err()
	}
	tcp.SetDeadline(time.Time{})
	return &visionConn{Conn: tcp, outer: outer, user: cred.user}, nil
}

const (
	more byte = iota
	end
	rawStream
)

// The two directions switch framing independently. rawStream always uses
// the already authenticated node socket. It never dials the destination.
type visionConn struct {
	net.Conn
	outer            net.Conn
	user             [16]byte
	rmu, wmu         sync.Mutex
	started          bool
	rcmd, wcmd       byte
	content, padding int
	writes           int
	tlsClient        bool
	tlsServer        atomic.Bool
}

func frame(prefix []byte, cmd byte, payload []byte) []byte {
	var b [1]byte
	rand.Read(b[:])
	pad := int(b[0])
	if len(payload) < 900 && cmd == more {
		pad += 900 - len(payload)
	}
	out := append(prefix, cmd)
	out = binary.BigEndian.AppendUint16(out, uint16(len(payload)))
	out = binary.BigEndian.AppendUint16(out, uint16(pad))
	out = append(out, payload...)
	return append(out, make([]byte, pad)...)
}

func (v *visionConn) readHeader() error {
	var h [2]byte
	if _, err := io.ReadFull(v.outer, h[:]); err != nil {
		return fmt.Errorf("VLESS 响应头: %w", err)
	}
	if h[0] != 0 {
		return errors.New("VLESS 响应版本无效")
	}
	if _, err := io.CopyN(io.Discard, v.outer, int64(h[1])); err != nil {
		return err
	}
	var user [16]byte
	if _, err := io.ReadFull(v.outer, user[:]); err != nil {
		return fmt.Errorf("Vision 响应头: %w", err)
	}
	if user != v.user {
		return errors.New("Vision 用户标识不匹配")
	}
	v.started = true
	return nil
}

func (v *visionConn) Read(b []byte) (int, error) {
	v.rmu.Lock()
	defer v.rmu.Unlock()
	if len(b) == 0 {
		return 0, nil
	}
	if !v.started {
		if err := v.readHeader(); err != nil {
			return 0, err
		}
	}
	for {
		if v.content > 0 {
			n, err := v.outer.Read(b[:min(len(b), v.content)])
			v.content -= n
			if !v.tlsServer.Load() && serverTLS13(b[:n]) {
				v.tlsServer.Store(true)
			}
			return n, err
		}
		if v.padding > 0 {
			if _, err := io.CopyN(io.Discard, v.outer, int64(v.padding)); err != nil {
				return 0, err
			}
			v.padding = 0
		}
		switch v.rcmd {
		case rawStream:
			return v.Conn.Read(b)
		case end:
			return v.outer.Read(b)
		}
		var h [5]byte
		if _, err := io.ReadFull(v.outer, h[:]); err != nil {
			return 0, err
		}
		if h[0] > rawStream {
			return 0, errors.New("Vision 命令无效")
		}
		v.rcmd = h[0]
		v.content = int(binary.BigEndian.Uint16(h[1:]))
		v.padding = int(binary.BigEndian.Uint16(h[3:]))
	}
}

func (v *visionConn) Write(p []byte) (int, error) {
	v.wmu.Lock()
	defer v.wmu.Unlock()
	written := 0
	for len(p) > 0 {
		switch v.wcmd {
		case rawStream:
			n, err := v.Conn.Write(p)
			return written + n, err
		case end:
			n, err := v.outer.Write(p)
			return written + n, err
		}
		if v.writes == 0 {
			v.tlsClient = len(p) > 5 && p[0] == 22 && p[1] == 3 && p[5] == 1
		}
		v.writes++
		data := p[:min(7900, len(p))]
		cmd := more
		if v.tlsClient && applicationRecords(data) {
			cmd = end
			if v.tlsServer.Load() {
				cmd = rawStream
			}
		} else if v.writes >= 6 || !v.tlsClient {
			cmd = end
		}
		if _, err := v.outer.Write(frame(nil, cmd, data)); err != nil {
			return written, err
		}
		v.wcmd = cmd
		written += len(data)
		p = p[len(data):]
	}
	return written, nil
}

func (v *visionConn) CloseWrite() error {
	if tcp, ok := v.Conn.(*net.TCPConn); ok {
		return tcp.CloseWrite()
	}
	return nil
}

// Incomplete inner records stay inside REALITY. Only switch the uplink
// at a record boundary after seeing a TLS 1.3 ServerHello.
func applicationRecords(p []byte) bool {
	if len(p) == 0 {
		return false
	}
	for len(p) > 0 {
		if len(p) < 5 || p[0] != 23 || p[1] != 3 || p[2] != 3 {
			return false
		}
		size := int(binary.BigEndian.Uint16(p[3:5]))
		if size == 0 || size > len(p)-5 {
			return false
		}
		p = p[5+size:]
	}
	return true
}
func serverTLS13(p []byte) bool {
	if len(p) < 44 || p[0] != 22 || p[1] != 3 || p[2] != 3 || p[5] != 2 {
		return false
	}
	size := 5 + int(binary.BigEndian.Uint16(p[3:]))
	i := 44 + int(p[43]) // after legacy session id
	if size > len(p) || i+5 > size {
		return false
	}
	suite := binary.BigEndian.Uint16(p[i:])
	if suite < 0x1301 || suite > 0x1304 {
		return false
	}
	i += 5
	for i+4 <= size {
		typ := binary.BigEndian.Uint16(p[i:])
		n := int(binary.BigEndian.Uint16(p[i+2:]))
		i += 4
		if i+n > size {
			return false
		}
		if typ == 43 && n == 2 {
			return binary.BigEndian.Uint16(p[i:]) == 0x0304
		}
		i += n
	}
	return false
}
