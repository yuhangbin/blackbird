package core

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

func TestClashProfile(t *testing.T) {
	// Inline JSON and block YAML can coexist in a provider profile.
	const profile = `mixed-port: 8888
dns:
  nameserver: [https://example.org/dns-query]
proxies:
  - {"name":"TCP", "type":"mieru", "server":"a.test", "transport":"TCP","port-range":"1000-1010","handshake-mode":"HANDSHAKE_NO_WAIT","udp":true}
  - name: UDP
    type: mieru
    server: b.test
    transport: UDP
    port-range: 4000-4100
  - {name: "SS", type: ss, server: c.test, port: "2000", cipher: 2022-blake3-aes-128-gcm}
  - {name: "HY", type: hysteria2, server: d.test, port: 443}
proxy-groups:
  - name: Auto
    type: url-test
    url: https://example.org
    proxies: [TCP, UDP, SS]
rules: [MATCH,DIRECT]
`
	for _, input := range []string{profile, base64.RawURLEncoding.EncodeToString([]byte(profile))} {
		nodes, err := ParseNodes("test", []byte(input))
		if err != nil || len(nodes) != 4 {
			t.Fatalf("Clash got %d, err %v", len(nodes), err)
		}
		for i, want := range []string{"Mieru TCP", "Mieru UDP", "SS 2022", "Hysteria2"} {
			if nodes[i].Protocol != want || nodes[i].Supported() || nodes[i].Reason == "" {
				t.Errorf("unexpected compatibility for %s", want)
			}
		}
	}
}

func TestClashVLESS(t *testing.T) {
	u, err := url.Parse(nodeURI(t, "[2001:db8::1]:443"))
	if err != nil {
		t.Fatal(err)
	}
	input := fmt.Sprintf(`proxies:
  - name: Node
    type: vless
    server: "2001:db8::1"
    port: "443"
    uuid: %s
    flow: xtls-rprx-vision
    network: tcp
    encryption: none
    tls: true
    servername: example.org
    client-fingerprint: chrome
    reality-opts:
      public-key: %s
      short-id: 0011
`, u.User.Username(), u.Query().Get("pbk"))
	parse := func(body string) Node {
		t.Helper()
		ns, err := ParseNodes("test", []byte(body))
		if err != nil || len(ns) != 1 {
			t.Fatalf("invalid profile: %v", err)
		}
		return ns[0]
	}
	n, link := parse(input), parse(u.String())
	if !n.Supported() || *n.VLESS != *link.VLESS || n.ID != link.ID {
		t.Fatal("Clash and URI parameters diverged")
	}
	if parse(strings.Replace(input, "Node", "Renamed", 1)).ID != n.ID {
		t.Fatal("rename changed selection")
	}
	for _, pair := range [][2]string{{"tls: true", "tls: false"}, {"network: tcp", "network: ws"}, {"encryption: none", "encryption: custom"}, {"short-id: 0011", "short-id: invalid"}} {
		if parse(strings.Replace(input, pair[0], pair[1], 1)).Supported() {
			t.Errorf("invalid configuration accepted: %s", pair[1])
		}
	}
}

func TestClashInvalid(t *testing.T) {
	for _, input := range []string{"proxies: []", "proxies: [", "proxies: private", "proxies:\n  - {name: private, type: vless}", "proxy-groups:\n  - name: All\n    proxies: [a, b]"} {
		_, err := ParseNodes("test", []byte(input))
		if err == nil || strings.Contains(err.Error(), "private") {
			t.Fatal("invalid profile accepted or sensitive field exposed")
		}
	}
}

func TestMieruSubscriptionCredentials(t *testing.T) {
	const profile = `proxies:
  - name: Sample
    type: mieru
    server: example.org
    transport: TCP
    username: user
    password: test-value
    port-range: "1010-1020"
    handshake-mode: HANDSHAKE_NO_WAIT
    udp: true
`
	const uri = "mierus://user:test-value@example.org?protocol=TCP&port=1010-1020&handshake-mode=HANDSHAKE_NO_WAIT&profile=Sample"
	parse := func(body string) Node {
		t.Helper()
		nodes, err := ParseNodes("sub", []byte(body))
		if err != nil || len(nodes) != 1 {
			t.Fatalf("unexpected nodes %d, %v", len(nodes), err)
		}
		return nodes[0]
	}
	n := parse(profile)
	linked := parse(uri)
	if !n.Supported() || !linked.Supported() || !reflect.DeepEqual(n.Mieru, linked.Mieru) || !n.Mieru.NoWait {
		t.Fatal("different Mieru TCP settings")
	}
	serialized, err := json.Marshal(n)
	if err != nil || strings.Contains(string(serialized), "test-value") {
		t.Fatal("raw password persisted")
	}
	if parse(strings.Replace(profile, "Sample", "Renamed", 1)).ID != n.ID {
		t.Fatal("lost selection after rename")
	}
	for _, input := range []string{strings.Replace(profile, "TCP", "UDP", 1), strings.Replace(profile, "1010-1020", "0", 1), strings.Replace(uri, "test-value", "", 1)} {
		if parse(input).Supported() {
			t.Fatal("invalid or non-TCP node marked connectable")
		}
	}
}
