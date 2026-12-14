// Package systemproxy manages the primary network service's proxy settings.
// Its signed XPC transport also brokers a separate, ephemeral utun descriptor.
package systemproxy

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"reflect"
	"strings"
	"unicode"
)

type properties map[string]any

type service struct {
	ID, Name          string
	Primary           bool
	Config, Effective properties
}

type change struct {
	ID             string
	Before, After  properties
	RequirePrimary bool
	Effective      properties
}

type backend interface {
	read(id string) (service, error)
	change(change) error
}

type backup struct {
	ID      string
	Address string
	Before  properties
}

var protocols = []string{"HTTP", "HTTPS", "SOCKS"}
var automatic = []string{"ProxyAutoConfigEnable", "ProxyAutoDiscoveryEnable"}

func (b backup) desired() (properties, error) {
	a, err := netip.ParseAddrPort(b.Address)
	if err != nil || !a.Addr().IsLoopback() || a.Port() == 0 || a.Addr().Zone() != "" || b.ID == "" || strings.ContainsAny(b.ID, "/\x00") || b.ID == "." || b.ID == ".." {
		return nil, errors.New("无效的代理地址或网络服务")
	}
	p := maps.Clone(b.Before)
	if p == nil {
		p = properties{}
	}
	for _, k := range protocols {
		if user, ok := p[k+"User"]; ok && user != "" {
			return nil, errors.New("请先关闭原代理的身份认证")
		}
		// CF property list integers are decoded as float64 by encoding/json.
		p[k+"Enable"] = float64(1)
		p[k+"Proxy"] = a.Addr().String()
		p[k+"Port"] = float64(a.Port())
	}
	for _, k := range automatic {
		p[k] = float64(0)
	}
	return p, nil
}

func enabled(v any) bool { return v == true || v == float64(1) }

func sameGroup(p, q properties, k string) bool {
	return enabled(p[k+"Enable"]) == enabled(q[k+"Enable"]) &&
		p[k+"Proxy"] == q[k+"Proxy"] && p[k+"Port"] == q[k+"Port"]
}

func matches(p, desired properties) bool {
	for _, k := range protocols {
		if !sameGroup(p, desired, k) {
			return false
		}
	}
	for _, k := range automatic {
		if enabled(p[k]) {
			return false
		}
	}
	return true
}

// Revert a protocol as a unit. A client that changed even one field of an
// endpoint owns that group. Keep unrelated changes (e.g. proxy exceptions).
func (b backup) restore(current, desired properties) properties {
	if reflect.DeepEqual(current, desired) {
		return b.Before
	}
	next := maps.Clone(current)
	copyBack := func(key string) {
		if v, ok := b.Before[key]; ok {
			next[key] = v
		} else {
			delete(next, key)
		}
	}
	for _, k := range protocols {
		if sameGroup(current, desired, k) {
			for _, suffix := range []string{"Enable", "Proxy", "Port"} {
				copyBack(k + suffix)
			}
		}
	}
	if matches(current, desired) && reflect.DeepEqual(current["ProxyAutoConfigURLString"], b.Before["ProxyAutoConfigURLString"]) && reflect.DeepEqual(current["ProxyAutoConfigJavaScript"], b.Before["ProxyAutoConfigJavaScript"]) {
		for _, k := range automatic {
			copyBack(k)
		}
	}
	return next
}

func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

func describe(ps ...properties) string {
	for _, p := range ps {
		if enabled(p[automatic[0]]) {
			return "PAC"
		}
		if enabled(p[automatic[1]]) {
			return "自动发现"
		}
		for _, k := range protocols {
			if !enabled(p[k+"Enable"]) {
				continue
			}
			host, _ := p[k+"Proxy"].(string)
			port, _ := p[k+"Port"].(float64)
			if host == "" || strings.ContainsAny(host, "/@?#") {
				return k
			}
			return k + " " + net.JoinHostPort(clean(host), fmt.Sprint(port))
		}
	}
	return ""
}

// Confirmation is valid only for the exact settings seen by the user.
type Conflict struct{ Token, Description string }

func (c *Conflict) Error() string { return "已有系统代理 · " + c.Description }

func (s service) token() string {
	raw, _ := json.Marshal(s)
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}
