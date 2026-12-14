package core

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"golang.org/x/crypto/cryptobyte"
	"golang.org/x/net/dns/dnsmessage"
)

func (s *ConnectionSession) SetTunnel(name string, dropped uint64, problem string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status.TUN = name
	s.status.UDPBlocked = dropped
	s.status.TUNError = problem
}

// The IP destination is authoritative. An observed TLS SNI or HTTP Host can
// participate in rule selection but must never change the actual dial target.
func (s *ConnectionSession) TunnelTCP(ctx context.Context, client net.Conn, dst netip.AddrPort) {
	s.mu.Lock()
	inspect := s.config.Mode == Rules && (dst.Port() == 443 || dst.Port() == 80)
	s.mu.Unlock()
	var hint string
	if inspect {
		reader := bufio.NewReaderSize(client, 16*1024+5)
		client.SetReadDeadline(time.Now().Add(750 * time.Millisecond))
		hint = domainHint(reader, dst.Port())
		client.SetReadDeadline(time.Time{})
		client = &bufferedConn{Conn: client, reader: reader}
	}
	remote, err := s.openTarget(ctx, client.RemoteAddr().String(), "TUN", dst.Addr().String(), dst.String(), hint)
	if err != nil {
		return
	}
	defer remote.Close()
	s.relay(client, remote)
}

// Peek only; even malformed, incomplete and encrypted handshakes must be
// forwarded byte-for-byte. Never retain headers, paths or TLS contents.
func domainHint(r *bufio.Reader, port uint16) string {
	var host string
	switch port {
	case 443:
		hdr, err := r.Peek(5)
		if err != nil || hdr[0] != 22 || hdr[1] != 3 {
			return ""
		}
		packet, err := r.Peek(5 + int(binary.BigEndian.Uint16(hdr[3:])))
		if err != nil {
			return ""
		}
		host = serverName(packet[5:])
	case 80:
		var data []byte
		for {
			if _, err := r.Peek(len(data) + 1); err != nil {
				return ""
			}
			data, _ = r.Peek(r.Buffered())
			if bytes.Contains(data, []byte("\r\n\r\n")) {
				break
			}
		}
		req, err := http.ReadRequest(bufio.NewReader(bytes.NewReader(data)))
		if err != nil {
			return ""
		}
		host = req.Host
		if name, _, err := net.SplitHostPort(host); err == nil {
			host = name
		}
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if !ValidDomain(host) || net.ParseIP(host) != nil {
		return ""
	}
	return host
}

// Parse only the length-delimited server_name extension of one ClientHello.
func serverName(msg cryptobyte.String) string {
	var hello, skip, exts cryptobyte.String
	var kind uint8
	if !msg.ReadUint8(&kind) || kind != 1 || !msg.ReadUint24LengthPrefixed(&hello) ||
		!hello.Skip(34) || !hello.ReadUint8LengthPrefixed(&skip) ||
		!hello.ReadUint16LengthPrefixed(&skip) || !hello.ReadUint8LengthPrefixed(&skip) ||
		!hello.ReadUint16LengthPrefixed(&exts) {
		return ""
	}
	for !exts.Empty() {
		var tag uint16
		var data, list, name cryptobyte.String
		if !exts.ReadUint16(&tag) || !exts.ReadUint16LengthPrefixed(&data) {
			return ""
		}
		if tag == 0 && data.ReadUint16LengthPrefixed(&list) && list.ReadUint8(&kind) && kind == 0 && list.ReadUint16LengthPrefixed(&name) {
			return string(name)
		}
	}
	return ""
}

// Convert a DNS datagram to a length-prefixed DNS-over-TCP exchange with the
// original resolver via the same route as any other stream. No direct retry.
func (s *ConnectionSession) TunnelDNS(ctx context.Context, client string, dst netip.AddrPort, query []byte) ([]byte, error) {
	var q dnsmessage.Message
	if dst.Port() != 53 || len(query) > 4096 || q.Unpack(query) != nil || q.Response || len(q.Questions) != 1 {
		return nil, errors.New("无效的 DNS 请求")
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	remote, err := s.open(ctx, client, "TUN DNS", dst.Addr().String(), dst.String())
	if err != nil {
		return nil, err
	}
	defer remote.Close()
	if _, err := remote.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(query))), query...)); err != nil {
		return nil, err
	}
	var prefix [2]byte
	if _, err := io.ReadFull(remote, prefix[:]); err != nil {
		return nil, err
	}
	reply := make([]byte, binary.BigEndian.Uint16(prefix[:]))
	if _, err := io.ReadFull(remote, reply); err != nil {
		return nil, err
	}
	if len(reply) < 12 || !bytes.Equal(reply[:2], query[:2]) || reply[2]&128 == 0 {
		return nil, errors.New("无效的 DNS 响应")
	}
	limit := 512
	for _, a := range q.Additionals {
		if a.Header.Type == dnsmessage.TypeOPT {
			limit = min(1232, max(512, int(a.Header.Class)))
		}
	}
	if len(reply) <= limit {
		return reply, nil
	}
	// Ask the original client to retry over TCP instead of fragmenting UDP.
	q.Response, q.Truncated = true, true
	q.Additionals, q.Answers, q.Authorities = nil, nil, nil
	return q.Pack()
}
