// Package mieru implements one Mieru v3 session per TCP connection.
package mieru

import (
	"crypto/sha256"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"strings"
)

type Config struct {
	Host         string `json:"host"`
	FirstPort    uint16 `json:"first_port"`
	LastPort     uint16 `json:"last_port"`
	Username     string `json:"username"`
	PasswordHash []byte `json:"password_hash"`
	NoWait       bool   `json:"no_wait"`
}

func New(host, ports, user, password, handshake string) (*Config, error) {
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	if host == "" || strings.ContainsAny(host, " \t\n\r/\\") {
		return nil, errors.New("Mieru 服务器地址无效")
	}
	if strings.Contains(host, ":") {
		if _, err := netip.ParseAddr(host); err != nil {
			return nil, errors.New("Mieru IPv6 地址无效")
		}
	}
	a, b, span := strings.Cut(ports, "-")
	if !span {
		b = a
	}
	lo, e1 := strconv.ParseUint(a, 10, 16)
	hi, e2 := strconv.ParseUint(b, 10, 16)
	if e1 != nil || e2 != nil || lo == 0 || lo > hi {
		return nil, errors.New("Mieru 端口范围无效")
	}
	if user == "" || password == "" {
		return nil, errors.New("缺少 Mieru 用户名或密码")
	}
	switch handshake {
	case "", "HANDSHAKE_STANDARD", "HANDSHAKE_NO_WAIT":
	default:
		return nil, errors.New("不支持该 Mieru 握手模式")
	}
	digest := sha256.Sum256([]byte(password + "\x00" + user))
	return &Config{Host: host, FirstPort: uint16(lo), LastPort: uint16(hi), Username: user, PasswordHash: digest[:], NoWait: handshake == "HANDSHAKE_NO_WAIT"}, nil
}

func (c Config) address(port int) string {
	return net.JoinHostPort(c.Host, strconv.Itoa(port))
}
