package core

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func localMixed(t *testing.T) (*ConnectionSession, string) {
	t.Helper()
	s := new(ConnectionSession)
	cfg := ConnectionConfig{Mode: Rules, Rules: RuleSet{{"IP-CIDR", "127.0.0.0/8", Direct}}, Node: unavailable(t)}
	if err := s.Start("127.0.0.1:0", cfg); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Stop)
	return s, s.Snapshot().Address
}

func TestMixedPort(t *testing.T) {
	s, addr := localMixed(t)
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.RequestURI != "/a?q=b" || r.Header.Get("Proxy-Authorization") != "" || r.Header.Get("X-Hop") != "" {
			t.Error("proxy request sent unchanged to origin")
		}
		data, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		w.Write(data)
	})
	plain := httptest.NewServer(h)
	defer plain.Close()
	secure := httptest.NewTLSServer(h)
	defer secure.Close()
	pool := x509.NewCertPool()
	pool.AddCert(secure.Certificate())
	payload := bytes.Repeat([]byte("upload"), 21000)
	for _, tt := range []struct{ scheme, origin string }{{"http", plain.URL}, {"http", secure.URL}, {"socks5h", secure.URL}} {
		proxy, _ := url.Parse(tt.scheme + "://" + addr)
		tr := &http.Transport{Proxy: http.ProxyURL(proxy), TLSClientConfig: &tls.Config{RootCAs: pool}}
		client := http.Client{Transport: tr, Timeout: 4 * time.Second}
		req, _ := http.NewRequest("POST", tt.origin+"/a?q=b", bytes.NewReader(payload))
		if tt.origin == plain.URL {
			req.Header.Set("Proxy-Authorization", "secret")
			req.Header.Set("Connection", "X-Hop")
			req.Header.Set("X-Hop", "drop this")
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		client.CloseIdleConnections()
		if err != nil || resp.StatusCode != 200 || !bytes.Equal(got, payload) {
			t.Fatalf("%s %s: status %d len %d err %v", tt.scheme, tt.origin, resp.StatusCode, len(got), err)
		}
	}
	st := s.Snapshot()
	if st.Direct != 3 || st.Proxied != 0 || st.Uploaded < uint64(3*len(payload)) || st.Downloaded < uint64(3*len(payload)) {
		t.Fatalf("bad stats %+v", st)
	}
}

func TestMixedPortWithCurl(t *testing.T) {
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl not installed")
	}
	t.Run("rules", func(t *testing.T) {
		s, _ := localMixed(t)
		checkMixedCurl(t, s)
	})
	t.Run("direct without node", func(t *testing.T) {
		var s ConnectionSession
		cfg := ConnectionConfig{Mode: DirectMode, Rules: RuleSet{{"IP-CIDR", "127.0.0.0/8", Proxy}}}
		if err := s.Start("127.0.0.1:0", cfg); err != nil {
			t.Fatal(err)
		}
		defer s.Stop()
		checkMixedCurl(t, &s)
	})
}

func checkMixedCurl(t *testing.T, s *ConnectionSession) {
	t.Helper()
	addr := s.Snapshot().Address
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "via blackbird") })
	origin := httptest.NewServer(handler)
	defer origin.Close()
	secure := httptest.NewTLSServer(handler)
	defer secure.Close()
	path := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: secure.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ proxy, url string }{
		{"http", origin.URL}, {"http", secure.URL}, {"socks5h", secure.URL},
	} {
		cmd := exec.CommandContext(t.Context(), "curl", "-q", "-fsS", "--max-time", "5", "--noproxy", "", "--proxy", tc.proxy+"://"+addr, "--cacert", path, tc.url)
		out, err := cmd.CombinedOutput()
		if err != nil || string(out) != "via blackbird" {
			t.Fatalf("%s %s: %v %s", tc.proxy, tc.url, err, out)
		}
	}
	if st := s.Snapshot(); st.Direct != 3 || st.Proxied != 0 {
		t.Fatal("curl bypassed the mixed listener")
	}
}

func TestConnectKeepsPrefetchedBytes(t *testing.T) {
	s, addr := localMixed(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		c, e := l.Accept()
		if e == nil {
			defer c.Close()
			io.Copy(c, c)
		}
	}()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	fmt.Fprintf(c, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\npipelined", l.Addr(), l.Addr())
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, &http.Request{Method: "CONNECT"})
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("CONNECT: %v", err)
	}
	b := make([]byte, 9)
	if _, err = io.ReadFull(br, b); err != nil || string(b) != "pipelined" {
		t.Fatalf("lost bytes %q %v", b, err)
	}
	s.Stop()
	if _, err = br.ReadByte(); err == nil {
		t.Fatal("open tunnel after stop")
	}
}

func TestHTTPRoutePerRequestAndFailClosed(t *testing.T) {
	s, addr := localMixed(t)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "ok") }))
	defer origin.Close()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	br := bufio.NewReader(c)
	request := func(line string, status int) {
		t.Helper()
		fmt.Fprintf(c, "%s HTTP/1.1\r\nHost: example.test\r\n\r\n", line)
		resp, err := http.ReadResponse(br, &http.Request{Method: strings.Fields(line)[0]})
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != status {
			t.Fatalf("%s: got %d", line, resp.StatusCode)
		}
	}
	request("GET "+origin.URL+"/", 200)
	s.Update(ConnectionConfig{Mode: Global, Node: unavailable(t)})
	request("GET "+origin.URL+"/", 502)
	request("GET /", 400)
	request("CONNECT "+strings.TrimPrefix(origin.URL, "http://"), 502)
	c, err = net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	br = bufio.NewReader(c)
	request("CONNECT example.org:0", 400)
	if st := s.Snapshot(); st.Direct != 1 || st.Proxied != 2 || st.Remote != "失败" {
		t.Fatalf("route failure %+v", st)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() { s.Stop(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("stop did not close keep-alive client")
	}
}

func TestRecentHTTPDoesNotRetainURL(t *testing.T) {
	s, addr := localMixed(t)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "done") }))
	defer origin.Close()
	for _, proto := range []string{"http", "socks5h"} {
		proxy, _ := url.Parse(proto + "://" + addr)
		client := http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true}, Timeout: 3 * time.Second}
		res, err := client.Get(origin.URL + "/private?token=hidden")
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, res.Body)
		res.Body.Close()
	}
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
		live, recent := s.Connections()
		if len(live) == 0 && len(recent) == 2 {
			if recent[0].Inbound != "SOCKS5" || recent[1].Inbound != "HTTP" || strings.Contains(fmt.Sprint(recent), "hidden") {
				t.Fatal("unexpected history metadata")
			}
			for _, c := range recent {
				if c.Destination != strings.TrimPrefix(origin.URL, "http://") || c.Client == "" || c.Uploaded == 0 || c.Downloaded == 0 {
					t.Fatalf("incomplete stream: %+v", c)
				}
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("streams not closed")
}
