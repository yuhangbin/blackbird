package core

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
)

func reply(c net.Conn, code byte) error {
	_, err := c.Write([]byte{5, code, 0, 1, 0, 0, 0, 0, 0, 0})
	return err
}

// Read exactly the SOCKS5 greeting and CONNECT request. Pipelined payload
// stays in the socket for the relay, including when the request is fragmented.
func negotiate(c net.Conn) (host, addr string, err error) {
	var buf [256]byte
	read := func(n int) error { _, e := io.ReadFull(c, buf[:n]); return e }
	if err = read(2); err != nil {
		return
	}
	count := int(buf[1])
	if buf[0] != 5 {
		return "", "", errors.New("需要 SOCKS5 客户端")
	}
	if err = read(count); err != nil {
		return
	}
	if !slices.Contains(buf[:count], 0) {
		c.Write([]byte{5, 255})
		return "", "", errors.New("SOCKS5 仅支持无认证模式")
	}
	if _, err = c.Write([]byte{5, 0}); err != nil {
		return
	}
	if err = read(4); err != nil {
		return
	}
	if buf[0] != 5 || buf[1] != 1 || buf[2] != 0 {
		reply(c, 7)
		return "", "", errors.New("仅支持 TCP CONNECT")
	}
	switch buf[3] {
	case 1, 4:
		size := 4
		if buf[3] == 4 {
			size = 16
		}
		if err = read(size); err != nil {
			return
		}
		ip, _ := netip.AddrFromSlice(buf[:size])
		host = ip.Unmap().String()
	case 3:
		if err = read(1); err != nil {
			return
		}
		size := int(buf[0])
		if err = read(size); err != nil {
			return
		}
		host = string(buf[:size])
		if !ValidDomain(strings.TrimSuffix(host, ".")) {
			reply(c, 8)
			return "", "", errors.New("无效的 SOCKS5 域名")
		}
	default:
		reply(c, 8)
		return "", "", errors.New("不支持的地址类型")
	}
	if err = read(2); err != nil {
		return
	}
	port := binary.BigEndian.Uint16(buf[:2])
	if port == 0 {
		reply(c, 1)
		return "", "", errors.New("无效的端口")
	}
	return host, net.JoinHostPort(host, strconv.Itoa(int(port))), nil
}
