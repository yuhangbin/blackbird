package mieru

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"time"

	"blackbird/internal/egress"
)

// Mieru carries the SOCKS5 CONNECT request without method negotiation.
func connectRequest(destination string) ([]byte, error) {
	host, p, err := net.SplitHostPort(destination)
	if err != nil {
		return nil, err
	}
	port, err := strconv.ParseUint(p, 10, 16)
	if err != nil || port == 0 || len(host) == 0 || len(host) > 255 {
		return nil, errors.New("无效的 Mieru 目标")
	}
	b := []byte{5, 1, 0}
	if ip, err := netip.ParseAddr(host); err == nil {
		ip = ip.Unmap()
		if ip.Is4() {
			b = append(b, 1)
		} else {
			b = append(b, 4)
		}
		b = append(b, ip.AsSlice()...)
	} else {
		b = append(b, 3, byte(len(host)))
		b = append(b, host...)
	}
	return binary.BigEndian.AppendUint16(b, uint16(port)), nil
}

func readConnectReply(r io.Reader) error {
	var b [4]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return err
	}
	if b[0] != 5 || b[2] != 0 {
		return errors.New("无效的 Mieru CONNECT 响应")
	}
	if b[1] != 0 {
		return fmt.Errorf("Mieru 远端 CONNECT 失败，状态码 %d", b[1])
	}
	var n int64
	switch b[3] {
	case 1:
		n = 4
	case 4:
		n = 16
	case 3:
		if _, err := io.ReadFull(r, b[:1]); err != nil {
			return err
		}
		n = int64(b[0])
	default:
		return errors.New("Mieru 响应地址类型无效")
	}
	_, err := io.CopyN(io.Discard, r, n+2)
	return err
}

func (cfg Config) DialContext(ctx context.Context, destination string) (net.Conn, error) {
	if cfg.Host == "" || cfg.FirstPort == 0 || cfg.LastPort < cfg.FirstPort || cfg.Username == "" || len(cfg.PasswordHash) != 32 {
		return nil, errors.New("Mieru 配置不完整")
	}
	req, err := connectRequest(destination)
	if err != nil {
		return nil, err
	}
	offset, err := rand.Int(rand.Reader, big.NewInt(int64(cfg.LastPort-cfg.FirstPort)+1))
	if err != nil {
		return nil, err
	}
	addr := cfg.address(int(cfg.FirstPort) + int(offset.Int64()))
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	tcp, err := egress.Dial(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("Mieru 节点 TCP 连接失败: %w", err)
	}
	stop := context.AfterFunc(ctx, func() { tcp.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	tcp.SetDeadline(deadline)
	key, err := sessionCipher(cfg.PasswordHash, time.Now())
	if err != nil {
		tcp.Close()
		return nil, err
	}
	var sid [4]byte
	for sid == [4]byte{} {
		rand.Read(sid[:])
	}
	id := binary.BigEndian.Uint32(sid[:])
	c := &conn{Conn: tcp,
		tx: sender{dst: tcp, key: key, iv: clientNonce(cfg.Username), session: id},
		rx: receiver{src: tcp, key: key, session: id},
	}
	// The no-wait profile permits application writes before the CONNECT
	// reply. Both modes authenticate and consume it before returning data.
	err = c.tx.send(openRequest, req)
	if err == nil && !cfg.NoWait {
		err = c.handshake()
	}
	if err != nil {
		tcp.Close()
		return nil, fmt.Errorf("Mieru 握手失败: %w", err)
	}
	if !stop() {
		tcp.Close()
		return nil, ctx.Err()
	}
	tcp.SetWriteDeadline(time.Time{})
	return c, nil
}

type conn struct {
	net.Conn
	tx                sender
	rx                receiver
	rmu, wmu          sync.Mutex
	ready             bool
	readErr, writeErr error
}

func (c *conn) handshake() error {
	if err := readConnectReply(&c.rx); err != nil {
		return err
	}
	c.ready = true
	return c.Conn.SetReadDeadline(time.Time{})
}

func (c *conn) Read(p []byte) (int, error) {
	c.rmu.Lock()
	defer c.rmu.Unlock()
	if len(p) == 0 {
		return 0, nil
	}
	if c.readErr != nil {
		return 0, c.readErr
	}
	if !c.ready {
		if err := c.handshake(); err != nil {
			c.readErr = fmt.Errorf("Mieru 握手失败: %w", err)
			c.Conn.Close()
			return 0, c.readErr
		}
	}
	n, err := c.rx.Read(p)
	c.readErr = err
	return n, err
}

func (c *conn) Write(p []byte) (int, error) {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if c.writeErr != nil {
		return 0, c.writeErr
	}
	written := 0
	for len(p) > 0 {
		size := min(len(p), maxData)
		if err := c.tx.send(clientData, p[:size]); err != nil {
			c.writeErr = err
			c.Conn.Close()
			return written, err
		}
		written += size
		p = p[size:]
	}
	return written, nil
}

func (c *conn) CloseWrite() error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if c.writeErr != nil {
		return c.writeErr
	}
	c.writeErr = io.ErrClosedPipe
	return c.tx.send(closeRequest, nil)
}
