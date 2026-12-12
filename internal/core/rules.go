package core

import (
	"errors"
	"net/netip"
	"strings"
)

type ProxyMode string

const (
	Global     ProxyMode = "global"
	Rules      ProxyMode = "rules"
	DirectMode ProxyMode = "direct"
)

type Action string

const (
	Direct Action = "DIRECT"
	Proxy  Action = "PROXY"
)

type Rule struct {
	Type   string `json:"type"`
	Value  string `json:"value"`
	Action Action `json:"action"`
}

type RuleSet []Rule

func ParseRule(s string) (Rule, error) {
	fields := strings.Split(s, ",")
	if len(fields) != 3 {
		return Rule{}, errors.New("规则格式为 类型,匹配值,DIRECT 或 PROXY")
	}
	for i := range fields {
		fields[i] = strings.TrimSpace(fields[i])
	}
	r := Rule{strings.ToUpper(fields[0]), strings.ToLower(fields[1]), Action(strings.ToUpper(fields[2]))}
	if r.Action != Direct && r.Action != Proxy {
		return Rule{}, errors.New("动作应为 DIRECT 或 PROXY")
	}
	switch r.Type {
	case "IP-CIDR":
		p, err := netip.ParsePrefix(r.Value)
		if err != nil {
			return Rule{}, errors.New("无效的 CIDR")
		}
		r.Value = p.Masked().String()
	case "DOMAIN", "DOMAIN-SUFFIX":
		r.Value = strings.TrimSuffix(r.Value, ".")
		if r.Type == "DOMAIN-SUFFIX" {
			r.Value = strings.TrimPrefix(r.Value, ".")
		}
		if !ValidDomain(r.Value) {
			return Rule{}, errors.New("域名无效，请使用 ASCII 或 Punycode")
		}
	default:
		return Rule{}, errors.New("类型应为 DOMAIN、DOMAIN-SUFFIX 或 IP-CIDR")
	}
	return r, nil
}
func (r Rule) String() string { return r.Type + "," + r.Value + "," + string(r.Action) }

func ValidDomain(s string) bool {
	if len(s) > 253 || s == "" {
		return false
	}
	for _, label := range strings.Split(s, ".") {
		if len(label) > 63 || len(label) == 0 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, ch := range label {
			if !(ch >= 'A' && ch <= 'Z' || ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || ch == '-' || ch == '_') {
				return false
			}
		}
	}
	return true
}

// Route never resolves a SOCKS domain locally to test an IP rule.
func (rules RuleSet) Route(mode ProxyMode, host string) Action {
	action, _ := rules.match(mode, host)
	return action
}

// Decide once so the UI can report the exact rule used at dial time.
func (rules RuleSet) match(mode ProxyMode, host string) (Action, Rule) {
	if mode == DirectMode {
		return Direct, Rule{}
	}
	if mode != Rules {
		return Proxy, Rule{}
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	ip, _ := netip.ParseAddr(host)
	ip = ip.Unmap()
	for _, r := range rules {
		if ip.IsValid() {
			if r.Type == "IP-CIDR" {
				if p, e := netip.ParsePrefix(r.Value); e == nil && p.Contains(ip) {
					return r.Action, r
				}
			}
			continue
		}
		if r.Type == "DOMAIN" && host == r.Value || r.Type == "DOMAIN-SUFFIX" && (host == r.Value || strings.HasSuffix(host, "."+r.Value)) {
			return r.Action, r
		}
	}
	return Proxy, Rule{}
}
