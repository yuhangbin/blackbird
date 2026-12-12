package core

import (
	"errors"
	"net"
	"net/url"
	"regexp"
	"strings"

	"blackbird/internal/vless"
	"go.yaml.in/yaml/v3"
)

// Match the YAML key rather than a URL parameter or Content-Type. Full
// profiles often contain URLs in their DNS, update or health-check settings.
var proxiesKey = regexp.MustCompile(`(?m)^[ \t]*(proxies|"proxies"|'proxies')[ \t]*:`)

func isClashProfile(s string) bool {
	return strings.HasPrefix(s, "{") || proxiesKey.MatchString(s)
}

// Only import nodes. In particular, the provider's listener, DNS, remote
// providers, proxy groups and routing rules must never reconfigure Blackbird.
type clashProxy struct {
	Name      string
	Type      string
	Server    string
	Port      string
	PortRange string `yaml:"port-range"`
	Transport string
	Cipher    string
	Username  string
	Password  string
	Handshake string `yaml:"handshake-mode"`

	UUID        string
	TLS         bool
	Network     string
	Flow        string
	Encryption  string
	ServerName  string `yaml:"servername"`
	SNI         string
	Fingerprint string `yaml:"client-fingerprint"`
	Reality     struct {
		PublicKey string `yaml:"public-key"`
		ShortID   string `yaml:"short-id"`
		MLDSA     string `yaml:"mldsa65-verify"`
	} `yaml:"reality-opts"`
}

func parseClash(subID, content string) ([]Node, error) {
	var profile struct{ Proxies []clashProxy }
	if err := yaml.Unmarshal([]byte(content), &profile); err != nil {
		// YAML decoder errors can quote credentials.
		return nil, errors.New("Clash 订阅格式错误，请检查 proxies 列表")
	}
	nodes := make([]Node, 0, len(profile.Proxies))
	for _, p := range profile.Proxies {
		if p.Server == "" {
			continue
		}
		n := Node{Name: p.Name, Reason: "暂不支持连接"}
		identity := strings.Join([]string{p.Type, p.Server, p.Port, p.PortRange, p.Transport, p.Name}, "\x00")
		switch strings.ToLower(p.Type) {
		case "mieru":
			n.Protocol = mieruProtocol(p.Transport)
			ports := p.PortRange
			if ports == "" {
				ports = p.Port
			}
			n.configureMieru(p.Server, ports, p.Username, p.Password, p.Handshake)
			if n.Mieru != nil {
				identity = strings.Join([]string{n.Protocol, p.Server, ports, p.Username}, "\x00")
			}
		case "ss":
			n.Protocol = "Shadowsocks"
			if strings.HasPrefix(p.Cipher, "2022-") {
				n.Protocol = "SS 2022"
			}
		case "hy2", "hysteria2":
			n.Protocol = "Hysteria2"
		case "vless":
			n.Protocol = "VLESS"
			u := p.vlessURL()
			cfg, err := vless.Parse(u)
			if err != nil {
				n.Reason = err.Error()
			} else {
				n.VLESS = cfg
				n.Reason = ""
				identity = u.String()
			}
		case "trojan", "vmess", "tuic", "hysteria", "ssr":
			n.Protocol = strings.ToUpper(p.Type)
		default:
			continue
		}
		n.ID = hash(subID + "\x00" + identity)
		nodes = append(nodes, n)
	}
	return nodes, nil
}

// Use the same transport, encryption and credential checks as VLESS links.
// String fields preserve quoted ports and leading zeroes in short IDs.
func (p clashProxy) vlessURL() *url.URL {
	q := url.Values{}
	q.Set("type", p.Network)
	q.Set("flow", p.Flow)
	q.Set("encryption", p.Encryption)
	q.Set("fp", strings.ToLower(p.Fingerprint))
	if p.ServerName == "" {
		p.ServerName = p.SNI
	}
	q.Set("sni", p.ServerName)
	if p.TLS && p.Reality.PublicKey != "" {
		q.Set("security", "reality")
		q.Set("pbk", p.Reality.PublicKey)
		q.Set("sid", p.Reality.ShortID)
		if p.Reality.MLDSA != "" {
			q.Set("pqv", p.Reality.MLDSA)
		}
	}
	host := strings.TrimSuffix(strings.TrimPrefix(p.Server, "["), "]")
	return &url.URL{Scheme: "vless", User: url.User(p.UUID), Host: net.JoinHostPort(host, p.Port), RawQuery: q.Encode()}
}
