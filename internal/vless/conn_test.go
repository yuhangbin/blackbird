package vless

import (
	"bytes"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha512"
	"crypto/x509"
	"encoding/binary"
	tls "github.com/refraction-networking/utls"
	"io"
	"math/big"
	"net"
	"slices"
	"testing"
	"time"
)

func TestCertificateMAC(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now(), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, pub, priv)
	if err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	rand.Read(key)
	if verifyCertificate([][]byte{der}, key) == nil {
		t.Fatal("ordinary certificate accepted")
	}
	mac := hmac.New(sha512.New, key)
	mac.Write(pub)
	copy(der[len(der)-mac.Size():], mac.Sum(nil))
	if err = verifyCertificate([][]byte{der}, key); err != nil {
		t.Fatal(err)
	}
	key[0] ^= 1
	if verifyCertificate([][]byte{der}, key) == nil {
		t.Fatal("wrong key accepted")
	}
}

func TestVLESSRequest(t *testing.T) {
	var id [16]byte
	rand.Read(id[:])
	for dest, suffix := range map[string][]byte{
		"a.test:443":    {2, 6, 'a', '.', 't', 'e', 's', 't'},
		"192.0.2.1:443": {1, 192, 0, 2, 1},
		"[::1]:443":     append([]byte{3}, net.IPv6loopback...),
	} {
		b, err := request(id, dest)
		if err != nil {
			t.Fatal(err)
		}
		offset := 20 + len(flow)
		if b[0] != 0 || !bytes.Equal(b[1:17], id[:]) || int(b[17]) != len(flow)+2 || b[18] != 10 || int(b[19]) != len(flow) || string(b[20:offset]) != flow || b[offset] != 1 || binary.BigEndian.Uint16(b[offset+1:]) != 443 || !bytes.Equal(b[offset+3:], suffix) {
			t.Errorf("wrong request for %s", dest)
		}
	}
}

func TestRecordBoundary(t *testing.T) {
	client, peer := net.Pipe()
	defer client.Close()
	client.SetDeadline(time.Now().Add(3 * time.Second))
	go func() { defer peer.Close(); peer.Write([]byte{23, 3, 3, 0, 2, 1, 2, 77, 88}) }()
	c := recordConn{Conn: client}
	buf := make([]byte, 1024)
	for _, size := range []int{2, 3, 2} {
		limit := len(buf)
		if c.offset == 0 && c.remaining == 0 {
			limit = 2
		}
		n, err := c.Read(buf[:limit])
		if err != nil || n != size {
			t.Fatalf("read %d, want %d: %v", n, size, err)
		}
	}
	rest, err := io.ReadAll(client)
	if err != nil || !bytes.Equal(rest, []byte{77, 88}) {
		t.Fatal("read past record boundary")
	}
}

func TestFragmentedVision(t *testing.T) {
	for _, cmd := range []byte{end, rawStream} {
		var id [16]byte
		rand.Read(id[:])
		header := append([]byte{0, 2, 9, 8}, id[:]...)
		msg := frame(header, more, nil)
		msg = frame(msg, more, []byte("Hello"))
		msg = frame(msg, cmd, []byte(" world"))
		outer, peer := net.Pipe()
		raw, remote := net.Pipe()
		v := visionConn{Conn: raw, outer: outer, user: id}
		outer.SetDeadline(time.Now().Add(3 * time.Second))
		raw.SetDeadline(time.Now().Add(3 * time.Second))
		go func() {
			defer peer.Close()
			defer remote.Close()
			for len(msg) > 0 {
				n := min(len(msg), 17)
				if _, err := peer.Write(msg[:n]); err != nil {
					return
				}
				msg = msg[n:]
			}
			if cmd == rawStream {
				remote.Write([]byte("!"))
			} else {
				peer.Write([]byte("!"))
			}
		}()
		result, err := io.ReadAll(&v)
		outer.Close()
		raw.Close()
		if err != nil || string(result) != "Hello world!" {
			t.Fatalf("cmd=%d: %q, %v", cmd, result, err)
		}
	}
}

func TestCompleteTLSRecords(t *testing.T) {
	app := []byte{23, 3, 3, 0, 2, 1, 2}
	if !applicationRecords(append(app, app...)) || applicationRecords(app[:6]) || applicationRecords(nil) {
		t.Fatal("record size")
	}
	h := make([]byte, 49)
	h[0], h[1], h[2], h[5] = 22, 3, 3, 2
	h[44], h[45], h[48] = 0x13, 1, 6
	h = append(h, 0, 43, 0, 2, 3, 4)
	binary.BigEndian.PutUint16(h[3:], uint16(len(h)-5))
	if !serverTLS13(h) || serverTLS13(h[:len(h)-1]) {
		t.Fatal("TLS version detection")
	}
}

func TestKeyShareOrder(t *testing.T) {
	for name, id := range fingerprints {
		t.Run(name, func(t *testing.T) {
			spec, err := clientHello(id)
			if err != nil {
				t.Fatal(err)
			}
			var shares, groups []tls.CurveID
			for _, ext := range spec.Extensions {
				switch e := ext.(type) {
				case *tls.KeyShareExtension:
					for _, k := range e.KeyShares {
						shares = append(shares, k.Group)
					}
				case *tls.SupportedCurvesExtension:
					groups = e.Curves
				}
			}
			for _, s := range [][]tls.CurveID{shares, groups} {
				i, j := slices.Index(s, tls.X25519MLKEM768), slices.Index(s, tls.X25519)
				if i < 0 || j <= i {
					t.Fatal("incompatible key share order")
				}
			}
		})
	}
}
