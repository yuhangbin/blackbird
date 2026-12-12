package mieru

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"io"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"golang.org/x/crypto/chacha20poly1305"
)

func TestConfigAndCipher(t *testing.T) {
	cfg, err := New("[2001:db8::3]", "1000-1010", "sample", "pass", "HANDSHAKE_NO_WAIT")
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.NoWait || cfg.FirstPort != 1000 || cfg.LastPort != 1010 || cfg.address(1001) != "[2001:db8::3]:1001" {
		t.Fatal("endpoint or handshake mode lost")
	}
	for _, ports := range []string{"0", "-1", "65536", "21-20", "1-2-3", "1-", "not-a-port"} {
		if _, err := New("example.org", ports, "test", "test", ""); err == nil {
			t.Errorf("accepted port %s", ports)
		}
	}
	// Independently computed PBKDF2 vector for the two-minute epoch.
	keyBytes, _ := hex.DecodeString("137dcdef6e965c6263f8806a0e13da29b3fdef179b46a4bb6193ae71fb2a46fb")
	want, _ := chacha20poly1305.NewX(keyBytes)
	iv := clientNonce(cfg.Username)
	hint := sha256.Sum256(append([]byte(cfg.Username), iv[:16]...))
	if !bytes.Equal(iv[20:], hint[:4]) {
		t.Fatal("wrong user hint")
	}
	for _, delta := range []int64{-60, -1, 0, 59, 60} {
		got, err := sessionCipher(cfg.PasswordHash, time.Unix(1700000040+delta, 0))
		if err != nil {
			t.Fatal(err)
		}
		same := bytes.Equal(got.Seal(nil, iv[:], nil, nil), want.Seal(nil, iv[:], nil, nil))
		if same != (delta < 60) {
			t.Fatalf("epoch rounding at %ds", delta)
		}
	}
}

func TestRequestAddresses(t *testing.T) {
	for _, tt := range []struct {
		dest string
		typ  byte
		size int
	}{
		{"127.0.0.1:443", 1, 10}, {"[2001:db8::3]:443", 4, 22}, {"example.org:443", 3, 18},
	} {
		b, err := connectRequest(tt.dest)
		if err != nil || len(b) != tt.size || b[3] != tt.typ || binary.BigEndian.Uint16(b[len(b)-2:]) != 443 {
			t.Errorf("bad request for %s", tt.dest)
		}
		b[1] = 0
		if err := readConnectReply(bytes.NewReader(b)); err != nil {
			t.Error(err)
		}
	}
	for _, b := range [][]byte{{5, 5, 0, 1}, {4, 0, 0, 1}, {5, 0, 0, 2}, {5, 0, 0, 4, 0}} {
		if readConnectReply(bytes.NewReader(b)) == nil {
			t.Error("accepted bad CONNECT reply")
		}
	}
}

// Exercise receive paths with split TCP reads, nonempty padding and both
// CONNECT and application bytes sharing one authenticated data segment.
func TestReceiveFrames(t *testing.T) {
	key, _ := chacha20poly1305.NewX(make([]byte, 32))
	var wire []byte
	var iv nonce
	iv[23] = 255
	wire = append(wire, iv[:]...)
	add := func(kind byte, seq uint32, payload []byte) {
		var meta [32]byte
		meta[0] = kind
		binary.BigEndian.PutUint32(meta[2:], uint32(time.Now().Unix()/60))
		binary.BigEndian.PutUint32(meta[6:], 123)
		binary.BigEndian.PutUint32(meta[10:], seq)
		if kind == serverData {
			meta[21] = 1
			binary.BigEndian.PutUint16(meta[22:], uint16(len(payload)))
			meta[24] = 2
		} else {
			meta[17] = 2
		}
		wire = key.Seal(wire, iv[:], meta[:], nil)
		iv.advance()
		if len(payload) > 0 {
			wire = append(wire, 0)
			wire = key.Seal(wire, iv[:], payload, nil)
			iv.advance()
		}
		wire = append(wire, 0, 0)
	}
	add(openResponse, 0, nil)
	add(serverData, 1, []byte{5, 0, 0, 1})
	add(serverData, 2, append(make([]byte, 6), []byte("payload")...))
	end := len(wire)
	add(closeRequest, 3, nil)
	read := func(stream []byte, id uint32) (string, error) {
		r := receiver{src: iotest.OneByteReader(bytes.NewReader(stream)), key: key, session: id}
		if err := readConnectReply(&r); err != nil {
			return "", err
		}
		data, err := io.ReadAll(&r)
		return string(data), err
	}
	if data, err := read(wire, 123); err != nil || data != "payload" {
		t.Fatalf("round trip: %q, %v", data, err)
	}
	if _, err := read(wire, 321); err == nil {
		t.Fatal("accepted wrong session")
	}
	for _, at := range []int{0, 24, end - 3} {
		tampered := bytes.Clone(wire)
		tampered[at] ^= 1
		if data, err := read(tampered, 123); err == nil || data != "" {
			t.Fatal("unauthenticated data delivered")
		}
	}
}

func TestWriteFragmentation(t *testing.T) {
	key, _ := chacha20poly1305.NewX(make([]byte, 32))
	var out bytes.Buffer
	c := conn{tx: sender{dst: &out, key: key, session: 11, iv: clientNonce("test")}}
	if err := c.tx.send(openRequest, []byte("connect")); err != nil {
		t.Fatal(err)
	}
	data := strings.Repeat("x", maxData*2+7)
	if n, err := c.Write([]byte(data)); err != nil || n != len(data) {
		t.Fatal("short write")
	}
	if err := c.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Write([]byte("more")); err == nil {
		t.Fatal("accepted write after close")
	}
	if c.tx.seq != 5 || out.Len() != 24+5*(metadataSize+16)+4*16+len("connect")+len(data) {
		t.Fatal("incorrect frame sizes")
	}
}
