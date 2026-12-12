package core

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func nodeURI(t *testing.T, endpoint string) string {
	t.Helper()
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("vless://%x@%s?flow=xtls-rprx-vision&pbk=%s&sid=0011&sni=example.org&fp=chrome&security=reality&type=tcp&encryption=none", key.Bytes()[:16], endpoint, base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes()))
}

func TestSubscriptionFormats(t *testing.T) {
	uri := nodeURI(t, "example.org:443")
	ss := "2022-blake3-aes-128-gcm:test"
	body := strings.Join([]string{"#comment", "STATUS=ignored", uri + "#Test%20node%1b%0a", uri + "#renamed",
		"mierus://u:p@host.test?port=123&protocol=TCP&profile=Mieru%20A", "hy2://key@host.test:443#Fast",
		"ss://" + base64.StdEncoding.EncodeToString([]byte(ss+"@host.test:9999")) + "#legacy",
		"ss://" + base64.RawURLEncoding.EncodeToString([]byte(ss)) + "@host.test:9998#sip002",
		strings.Replace(uri, "encryption=none", "encryption=other", 1),
		strings.Replace(uri, "type=tcp", "type=ws", 1),
		strings.Replace(uri, "security=reality", "security=tls", 1),
		strings.Replace(uri, "sid=0011", "sid=1", 1),
		strings.Replace(uri, "fp=chrome", "fp=unknown", 1),
		strings.Replace(uri, "xtls-rprx-vision", "none", 1),
	}, "\r\n")
	for _, enc := range []*base64.Encoding{nil, base64.RawStdEncoding, base64.StdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		input := body
		if enc != nil {
			input = enc.EncodeToString([]byte(body))
			input = input[:42] + "\r\n" + input[42:]
		}
		nodes, err := ParseNodes("id", []byte(input))
		if err != nil || len(nodes) != 11 {
			t.Fatalf("parse count %d, %v", len(nodes), err)
		}
		if nodes[0].Name != "Test node" || !nodes[0].Supported() {
			t.Fatal("compatible VLESS not found")
		}
		for i, p := range []string{"VLESS", "Mieru TCP", "Hysteria2", "SS 2022", "SS 2022"} {
			if nodes[i].Protocol != p {
				t.Errorf("%d: %s", i, nodes[i].Protocol)
			}
		}
		if nodes[1].Name != "Mieru A" {
			t.Error("profile name lost")
		}
		if !nodes[1].Supported() || nodes[1].Mieru.FirstPort != 123 {
			t.Fatal("Mieru TCP credentials or port lost")
		}
		for i, n := range nodes[2:] {
			if n.Supported() || n.Reason == "" {
				t.Errorf("unsupported #%d marked connectable", i)
			}
		}
	}
	for _, s := range []string{"", "missing nodes", "<html>Error</html>", "https://example.org/", "vless://"} {
		if _, err := ParseNodes("id", []byte(s)); err == nil {
			t.Errorf("invalid subscription accepted %q", s)
		}
	}
}

func TestSubscriptionPersistence(t *testing.T) {
	line := nodeURI(t, "example.org:443")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/feed" {
			fmt.Fprintln(w, line+"#Node")
		} else {
			http.Error(w, "failure", 503)
		}
	}))
	defer srv.Close()
	url := srv.URL + "/feed?token=private"
	sub, err := Fetch(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	s := Settings{Mode: Rules, Rules: RuleSet{{"DOMAIN", "example.org", Direct}}}.Upsert(sub)
	s.Selected = sub.Nodes[0].ID
	path := filepath.Join(t.TempDir(), "nested", "state.json")
	if err = s.Save(path); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatal("file should be private")
	}
	got, err := Load(path)
	if err != nil || got.Current().Name != "Node" || got.Mode != Rules || !reflect.DeepEqual(got.Rules, s.Rules) {
		t.Fatal("reload failed")
	}
	updated := sub
	updated.Nodes, err = ParseNodes(sub.ID, []byte(line+"#After"))
	if err != nil {
		t.Fatal(err)
	}
	next := got.Upsert(updated)
	if next.Current().Name != "After" || got.Current().Name != "Node" {
		t.Fatal("update damaged selection or previous snapshot")
	}
	if next.Delete(0).Selected != "" || next.Selected == "" {
		t.Fatal("delete did not clear selection atomically")
	}
	srv.Close()
	if _, err = Fetch(t.Context(), url); err == nil || strings.Contains(err.Error(), "private") {
		t.Fatal("error leaked URL or absent")
	}
}
