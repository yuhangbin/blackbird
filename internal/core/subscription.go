package core

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"

	"blackbird/internal/mieru"
	"blackbird/internal/vless"
)

type Subscription struct {
	ID      string    `json:"id"`
	URL     string    `json:"url"`
	Updated time.Time `json:"updated"`
	Nodes   []Node    `json:"nodes"`
}

func (s Subscription) Label() string {
	u, err := url.Parse(s.URL)
	if err != nil {
		return "订阅"
	}
	return u.Hostname() + " · " + s.ID[:min(6, len(s.ID))]
}

type Node struct {
	ID       string        `json:"id"`
	Name     string        `json:"name"`
	Protocol string        `json:"protocol"`
	Reason   string        `json:"reason,omitempty"`
	VLESS    *vless.Config `json:"vless,omitempty"`
	Mieru    *mieru.Config `json:"mieru,omitempty"`
}

func (n Node) Supported() bool {
	return n.Reason == "" && ((n.Protocol == "VLESS" && n.VLESS != nil) || (n.Protocol == "Mieru TCP" && n.Mieru != nil))
}

func (n Node) DialContext(ctx context.Context, destination string) (net.Conn, error) {
	if !n.Supported() {
		return nil, errors.New("该节点暂不支持连接")
	}
	if n.Protocol == "Mieru TCP" {
		return n.Mieru.DialContext(ctx, destination)
	}
	return n.VLESS.DialContext(ctx, destination)
}

func (n *Node) configureMieru(host, ports, user, password, handshake string) {
	if n.Protocol != "Mieru TCP" {
		return
	}
	cfg, err := mieru.New(host, ports, user, password, handshake)
	if err != nil {
		n.Reason = err.Error()
		return
	}
	n.Mieru = cfg
	n.Reason = ""
}

func hash(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s)))[:24] }

const maxSize = 8 << 20

func Fetch(ctx context.Context, address string) (Subscription, error) {
	address = strings.TrimSpace(address)
	u, err := url.Parse(address)
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return Subscription{}, errors.New("请输入有效的 HTTPS 或 HTTP 订阅地址")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return Subscription{}, errors.New("无法创建订阅请求")
	}
	req.Header.Set("User-Agent", "Blackbird/1.0")
	client := http.Client{Timeout: 25 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 || (via[len(via)-1].URL.Scheme == "https" && req.URL.Scheme != "https") {
			return errors.New("拒绝重定向")
		}
		req.Header.Del("Referer")
		return nil
	}}
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return Subscription{}, errors.New("订阅下载超时")
		}
		// url.Error includes the complete subscription URL and credentials.
		return Subscription{}, errors.New("订阅下载失败，请检查网络、TLS 或重定向")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Subscription{}, fmt.Errorf("订阅返回 HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSize+1))
	if err != nil || len(body) > maxSize {
		return Subscription{}, errors.New("订阅读取失败或超过 8 MiB")
	}
	id := hash(address)
	nodes, err := ParseNodes(id, body)
	if err != nil {
		return Subscription{}, err
	}
	return Subscription{ID: id, URL: address, Updated: time.Now(), Nodes: nodes}, nil
}

func decode64(s string) (string, error) {
	s = strings.Map(func(r rune) rune {
		switch r {
		case '-':
			return '+'
		case '_':
			return '/'
		}
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
	b, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(s, "="))
	return string(b), err
}

// SIP002 encodes only userinfo. Legacy Shadowrocket subscriptions can
// also encode the entire method:password@host:port string.
func shadowsocksProtocol(rest string) string {
	raw, _, _ := strings.Cut(rest, "?")
	raw, err := url.PathUnescape(strings.TrimSuffix(raw, "/"))
	if err != nil {
		return ""
	}
	if !strings.Contains(raw, "@") {
		raw, err = decode64(raw)
		if err != nil {
			return ""
		}
	}
	at := strings.LastIndexByte(raw, '@')
	if at <= 0 {
		return ""
	}
	host, port, err := net.SplitHostPort(raw[at+1:])
	if err != nil || host == "" || port == "" {
		return ""
	}
	creds := raw[:at]
	if !strings.Contains(creds, ":") {
		creds, err = decode64(creds)
		if err != nil {
			return ""
		}
	}
	method, password, _ := strings.Cut(creds, ":")
	if method == "" || password == "" {
		return ""
	}
	if strings.HasPrefix(method, "2022-") {
		return "SS 2022"
	}
	return "Shadowsocks"
}

func ParseNodes(subID string, body []byte) ([]Node, error) {
	content := strings.TrimSpace(strings.TrimPrefix(string(body), "\ufeff"))
	// Base64 never contains ':'. Both subscription links and YAML mappings
	// do, even if the YAML has no embedded URLs.
	if !strings.Contains(content, ":") {
		var err error
		content, err = decode64(content)
		if err != nil {
			return nil, errors.New("无法识别订阅编码")
		}
		content = strings.TrimSpace(strings.TrimPrefix(content, "\ufeff"))
	}
	var nodes []Node
	if isClashProfile(content) {
		var err error
		nodes, err = parseClash(subID, content)
		if err != nil {
			return nil, err
		}
	} else {
		nodes = parseLinks(subID, content)
	}
	if len(nodes) == 0 {
		return nil, errors.New("未找到有效节点")
	}
	seen := map[string]bool{}
	result := nodes[:0]
	for _, n := range nodes {
		if seen[n.ID] {
			continue
		}
		seen[n.ID] = true
		n.Name = strings.TrimSpace(strings.Map(func(ch rune) rune {
			if unicode.IsControl(ch) || unicode.Is(unicode.Bidi_Control, ch) {
				return -1
			}
			return ch
		}, n.Name))
		if n.Name == "" {
			n.Name = fmt.Sprintf("%s %02d", n.Protocol, len(result)+1)
		}
		result = append(result, n)
	}
	return result, nil
}

func mieruProtocol(transport string) string {
	switch t := strings.ToUpper(transport); t {
	case "TCP", "UDP":
		return "Mieru " + t
	default:
		return "Mieru"
	}
}

func parseLinks(subID, content string) []Node {
	var nodes []Node
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(line, "\ufeff"))
		scheme, rest, ok := strings.Cut(line, "://")
		if !ok || rest == "" || strings.ContainsAny(scheme, " \t#") {
			continue
		}
		scheme = strings.ToLower(scheme)
		name := ""
		if raw, frag, ok := strings.Cut(rest, "#"); ok {
			rest = raw
			name, _ = url.PathUnescape(frag)
		}
		n := Node{Reason: "暂不支持连接"}
		switch scheme {
		case "vless":
			n.Protocol = "VLESS"
			u, err := url.Parse("vless://" + rest)
			if err != nil || u.Hostname() == "" {
				continue
			}
			n.VLESS, err = vless.Parse(u)
			if err != nil {
				n.Reason = err.Error()
			} else {
				n.Reason = ""
				// Keep the selection when a provider reorders parameters.
				u.RawQuery = u.Query().Encode()
				rest = strings.TrimPrefix(u.String(), "vless://")
			}
		case "mieru", "mierus":
			u, err := url.Parse(scheme + "://" + rest)
			if err != nil || u.Hostname() == "" {
				continue
			}
			q := u.Query()
			n.Protocol = mieruProtocol(q.Get("protocol"))
			port := q.Get("port")
			if port == "" {
				port = u.Port()
			}
			password, _ := u.User.Password()
			n.configureMieru(u.Hostname(), port, u.User.Username(), password, q.Get("handshake-mode"))
			if name == "" {
				name = q.Get("profile")
			}
		case "hysteria2", "hy2":
			if u, err := url.Parse(scheme + "://" + rest); err != nil || u.Hostname() == "" {
				continue
			}
			n.Protocol = "Hysteria2"
		case "ss":
			n.Protocol = shadowsocksProtocol(rest)
			if n.Protocol == "" {
				continue
			}
		case "trojan", "vmess", "tuic", "hysteria", "ssr":
			n.Protocol = strings.ToUpper(scheme)
		default:
			continue // ignore provider metadata, announcements and web links
		}
		n.Name = name
		n.ID = hash(subID + "\x00" + scheme + "://" + rest)
		nodes = append(nodes, n)
	}
	return nodes
}
