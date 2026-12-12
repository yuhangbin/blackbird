package core

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"
)

// Each probe uses one explicit route. No redirects, environment proxies,
// cached connections or fallback from a failed node to a direct dial.
func request(ctx context.Context, n Node, action Action, url string) (*http.Response, error) {
	tr := &http.Transport{DisableKeepAlives: true}
	switch action {
	case Proxy:
		if !n.Supported() {
			return nil, errors.New("该节点暂不支持连接")
		}
		tr.DialContext = func(ctx context.Context, _, addr string) (net.Conn, error) {
			return n.DialContext(ctx, addr)
		}
	case Direct:
		// Transport.Proxy is nil and the standard TCP dialer is used.
	default:
		return nil, errors.New("无效的探测路径")
	}
	client := http.Client{
		Transport:     tr,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	return client.Do(req)
}

func Probe(ctx context.Context, n Node) (time.Duration, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	start := time.Now()
	resp, err := request(ctx, n, Proxy, "https://www.gstatic.com/generate_204")
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		return 0, fmt.Errorf("连通性测试返回 HTTP %d", resp.StatusCode)
	}
	return time.Since(start), nil
}

// ExitIP is an explicit, independent observation, not an assertion about a
// particular stream. Nodes may rotate public addresses between requests.
func ExitIP(ctx context.Context, n Node, action Action) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	resp, err := request(ctx, n, action, "https://checkip.amazonaws.com")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("出口检测返回 HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 128))
	if err != nil {
		return "", err
	}
	ip, err := netip.ParseAddr(strings.TrimSpace(string(b)))
	if err != nil || ip.Zone() != "" {
		return "", errors.New("出口地址无效")
	}
	return ip.String(), nil
}
