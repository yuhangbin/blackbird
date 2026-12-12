// Package georules reads the CN domain and address sets published by MetaCubeX.
// Lookups operate on immutable local data and never perform DNS queries.
package georules

import (
	"bytes"
	"encoding/binary"
	"errors"
	"net/netip"
	"sort"

	"github.com/klauspost/compress/zstd"
)

var invalid = errors.New("无效或不兼容的 CN 规则库")

const (
	domainKind    = 0
	ipKind        = 1
	maxCompressed = 2 << 20
	maxDecoded    = 8 << 20
)

// MRS v1 uses big-endian lengths, including for the optional header extension.
func unpack(raw []byte, kind byte) (int, payload, error) {
	if len(raw) > maxCompressed {
		return 0, nil, invalid
	}
	z, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(maxDecoded))
	if err != nil {
		return 0, nil, err
	}
	defer z.Close()
	b, err := z.DecodeAll(raw, nil)
	if err != nil || len(b) < 22 || string(b[:4]) != "MRS\x01" || b[4] != kind {
		return 0, nil, invalid
	}
	count := binary.BigEndian.Uint64(b[5:13])
	extra := binary.BigEndian.Uint64(b[13:21])
	if count == 0 || count > 1_000_000 || extra > uint64(len(b)-22) || b[21+extra] != 1 {
		return 0, nil, invalid
	}
	return int(count), b[22+extra:], nil
}

type payload []byte

// Bound all lengths by remaining bytes before converting them to int.
func (p *payload) vector(width int) []byte {
	b := *p
	if len(b) < 8 {
		return nil
	}
	n := binary.BigEndian.Uint64(b)
	if n == 0 || n > uint64((len(b)-8)/width) {
		return nil
	}
	end := 8 + int(n)*width
	*p = b[end:]
	return b[8:end]
}

type bitmap []byte

func (b bitmap) bit(i int) bool { return b[(i/64)*8+7-(i%64)/8]&(1<<uint(i%8)) != 0 }

type domains struct {
	terminal bitmap
	edges    []byte
	start    []uint32
}

// The MRS trie is breadth-first and stores domains backwards. Each node has
// one zero per child followed by a one. Edge k leads to node k+1. Expand just
// the offsets so each lookup can skip directly to the next set of siblings.
func readDomains(b payload, count int) (domains, error) {
	var leaves, shape bitmap = b.vector(8), b.vector(8)
	labels := b.vector(1)
	nodes := len(labels) + 1
	if len(b) != 0 || nodes < 2 || nodes > 3_000_000 || len(leaves) != ((nodes+63)/64)*8 || len(shape) != ((2*nodes-1+63)/64)*8 {
		return domains{}, invalid
	}
	offsets := make([]uint32, nodes+1)
	edge, terminals := 0, 0
	for node := 0; node < nodes; node++ {
		if node > edge {
			return domains{}, invalid
		}
		offsets[node] = uint32(edge)
		var previous byte
		for !shape.bit(node + edge) {
			if edge == len(labels) {
				return domains{}, invalid
			}
			c := labels[edge]
			if c <= previous {
				return domains{}, invalid
			}
			switch {
			case c == '+':
				// The CN set uses a terminal '+' after a dot for subdomains.
				if node == 0 || labels[node-1] != '.' || !leaves.bit(edge+1) {
					return domains{}, invalid
				}
			case c == '.':
				if node == 0 || labels[node-1] == '.' || leaves.bit(edge+1) {
					return domains{}, invalid
				}
			case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-', c == '_':
			default:
				return domains{}, invalid
			}
			previous = c
			edge++
		}
		if leaves.bit(node) {
			terminals++
		} else if int(offsets[node]) == edge {
			return domains{}, invalid
		}
	}
	offsets[nodes] = uint32(edge)
	if leaves.bit(0) || edge != len(labels) || terminals < count || terminals > 2*count {
		return domains{}, invalid
	}
	return domains{leaves, labels, offsets}, nil
}

func (d domains) has(host string) bool {
	if len(d.start) == 0 || host == "" {
		return false
	}
	node := 0
	for i := len(host) - 1; i >= 0; i-- {
		first := d.start[node]
		children := d.edges[first:d.start[node+1]]
		if len(children) > 0 && children[0] == '+' {
			return true
		}
		j := bytes.IndexByte(children, host[i])
		if j < 0 {
			return false
		}
		node = int(first) + j + 1
	}
	return d.terminal.bit(node)
}

// IP entries are sorted inclusive ranges. IPv4 uses its IPv4-mapped IPv6
// representation. Keep the ranges intact to avoid expanding them into CIDRs.
type ranges []byte

func readRanges(b payload, count int) (ranges, error) {
	data := b.vector(32)
	if len(b) != 0 || len(data) == 0 || len(data)/32 > count {
		return nil, invalid
	}
	for i := 0; i < len(data); i += 32 {
		lo, hi := data[i:i+16], data[i+16:i+32]
		if bytes.Compare(lo, hi) > 0 || (i != 0 && bytes.Compare(data[i-16:i], lo) >= 0) {
			return nil, invalid
		}
	}
	return data, nil
}

func (r ranges) has(addr netip.Addr) bool {
	if !addr.IsValid() {
		return false
	}
	key := addr.As16()
	i := 32 * sort.Search(len(r)/32, func(i int) bool { return bytes.Compare(r[32*i+16:32*i+32], key[:]) >= 0 })
	return i < len(r) && bytes.Compare(r[i:i+16], key[:]) <= 0
}
