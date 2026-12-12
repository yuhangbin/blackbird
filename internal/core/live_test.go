package core

import (
	"net"
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// This integration test is opt-in. It never picks a node on the user's behalf.
func TestLiveSubscription(t *testing.T) {
	file := os.Getenv("BLACKBIRD_URL_FILE")
	checkRoutes := os.Getenv("BLACKBIRD_LIVE_SOCKS") == "1"
	if file == "" {
		if checkRoutes {
			t.Fatal("BLACKBIRD_LIVE_SOCKS requires BLACKBIRD_URL_FILE")
		}
		t.Skip("set BLACKBIRD_URL_FILE to a private file containing one subscription URL")
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	sub, err := Fetch(t.Context(), strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	compatible := 0
	for _, n := range sub.Nodes {
		counts[n.Protocol]++
		if n.Supported() {
			compatible++
		}
	}
	t.Logf("protocols %v, compatible %d/%d", counts, compatible, len(sub.Nodes))
	name := os.Getenv("BLACKBIRD_TEST_NODE")
	if name == "" {
		if checkRoutes {
			t.Fatal("select a node by name with BLACKBIRD_TEST_NODE")
		}
		return
	}
	for _, n := range sub.Nodes {
		if n.Name == name {
			elapsed, err := Probe(t.Context(), n)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("HTTPS 204 in %v", elapsed)
			if checkRoutes {
				checkSOCKS(t, n)
			}
			return
		}
	}
	t.Fatal("selected test node not found")
}

// checkSOCKS runs the same HTTPS check both directly and via all three routes.
func checkSOCKS(t *testing.T, n Node) {
	t.Helper()
	curl := func(proxy string) netip.Addr {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "curl", "-q", "-fsS", "--max-time", "25", "--noproxy", "", "--proxy", proxy, "https://checkip.amazonaws.com")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("curl: %v %s", err, out)
		}
		ip, err := netip.ParseAddr(strings.TrimSpace(string(out)))
		if err != nil {
			t.Fatal("invalid IP response")
		}
		return ip
	}
	baseline := curl("")
	var server ConnectionSession
	cfg := ConnectionConfig{Node: n, Mode: Global, Rules: RuleSet{{"DOMAIN", "checkip.amazonaws.com", Direct}}}
	if err := server.Start(DefaultListen, cfg); err != nil {
		t.Fatal(err)
	}
	defer server.Stop()
	via := "socks5h://" + DefaultListen
	global := curl(via)
	if st := server.Snapshot(); st.LastRoute != Proxy || st.Remote != "已收响应" {
		t.Fatalf("global: %+v", st)
	}
	cfg.Mode = Rules
	server.Update(cfg)
	direct := curl(via)
	if st := server.Snapshot(); st.LastRoute != Direct {
		t.Fatalf("rule DIRECT: %+v", st)
	}
	cfg.Rules = RuleSet{{"DOMAIN-SUFFIX", "checkip.amazonaws.com", Proxy}, {"DOMAIN", "checkip.amazonaws.com", Direct}}
	server.Update(cfg)
	proxied := curl(via)
	st := server.Snapshot()
	if st.LastRoute != Proxy || st.Direct != 1 || st.Proxied != 2 || st.Uploaded == 0 || st.Downloaded == 0 {
		t.Fatalf("rule PROXY: %+v", st)
	}
	t.Logf("baseline=%s global=%s rule DIRECT=%s rule PROXY=%s up=%d down=%d", baseline, global, direct, proxied, st.Uploaded, st.Downloaded)
	if baseline != direct {
		t.Error("DIRECT egress differs from baseline")
	}
	// A single upstream address and port can legitimately rotate exits.
	// Check both proxy requests against the independently measured baseline.
	if global != proxied {
		t.Log("observed different public IPs through the same selected node")
	}
	if global == baseline || proxied == baseline {
		if os.Getenv("BLACKBIRD_ALLOW_SHARED_EXIT") != "1" {
			t.Error("a proxied request used the baseline IP; cannot verify distinct egress")
		} else {
			t.Log("shared egress: verify the two proxied requests in the test peer's access log")
		}
	}
	server.Stop()
	if c, err := net.DialTimeout("tcp", DefaultListen, time.Second); err == nil {
		c.Close()
		t.Fatal("listener still open")
	}
}
