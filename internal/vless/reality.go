package vless

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"slices"
	"time"

	tls "github.com/refraction-networking/utls"
)

var fingerprints = map[string]tls.ClientHelloID{
	"chrome":  tls.HelloChrome_Auto,
	"firefox": tls.HelloFirefox_Auto,
	"safari":  tls.HelloSafari_Auto,
	"ios":     tls.HelloIOS_Auto,
	"edge":    tls.HelloEdge_Auto,
}

// Current REALITY peers require the hybrid group before X25519. Some
// uTLS presets predate that group. Make a fresh spec for each connection
// so key generation and the announced supported groups stay consistent.
func clientHello(id tls.ClientHelloID) (tls.ClientHelloSpec, error) {
	spec, err := tls.UTLSIdToSpec(id)
	if err != nil {
		return spec, err
	}
	for _, ext := range spec.Extensions {
		switch e := ext.(type) {
		case *tls.SupportedCurvesExtension:
			i := slices.Index(e.Curves, tls.X25519)
			if i >= 0 && !slices.Contains(e.Curves, tls.X25519MLKEM768) {
				e.Curves = slices.Insert(e.Curves, i, tls.X25519MLKEM768)
			}
		case *tls.KeyShareExtension:
			for i, key := range e.KeyShares {
				if key.Group == tls.X25519MLKEM768 {
					break
				}
				if key.Group == tls.X25519 {
					e.KeyShares = slices.Insert(e.KeyShares, i, tls.KeyShare{Group: tls.X25519MLKEM768})
					break
				}
			}
		}
	}
	return spec, nil
}

// A TLS reader normally reads ahead. Vision can switch from the outer TLS
// connection to the same TCP stream immediately after a record. Never let
// uTLS buffer any bytes belonging to the next record.
type recordConn struct {
	net.Conn
	header    [5]byte
	offset    int
	remaining int
}

func (c *recordConn) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if c.remaining == 0 {
		n, err := c.Conn.Read(p[:min(len(p), 5-c.offset)])
		c.offset += copy(c.header[c.offset:], p[:n])
		if c.offset == 5 {
			c.remaining = int(binary.BigEndian.Uint16(c.header[3:]))
			c.offset = 0
		}
		return n, err
	}
	n, err := c.Conn.Read(p[:min(len(p), c.remaining)])
	c.remaining -= n
	return n, err
}

func verifyCertificate(raw [][]byte, key []byte) error {
	bad := errors.New("REALITY 服务器认证失败")
	if len(raw) == 0 || len(key) != 32 {
		return bad
	}
	leaf, err := x509.ParseCertificate(raw[0])
	if err != nil {
		return bad
	}
	pub, ok := leaf.PublicKey.(ed25519.PublicKey)
	if !ok {
		return bad
	}
	tag := hmac.New(sha512.New, key)
	tag.Write(pub)
	if !hmac.Equal(leaf.Signature, tag.Sum(nil)) {
		return bad
	}
	return nil
}

func reality(ctx context.Context, raw net.Conn, c Config, cred credentials) (*tls.UConn, error) {
	var secret []byte
	verified := false
	tc := tls.UClient(&recordConn{Conn: raw}, &tls.Config{
		ServerName: c.ServerName, MinVersion: tls.VersionTLS13, SessionTicketsDisabled: true,
		// REALITY authenticates its ephemeral certificate with an ECDH-derived
		// MAC. A normal Web PKI certificate must never authorize this peer.
		InsecureSkipVerify: true,
		VerifyPeerCertificate: func(certs [][]byte, _ [][]*x509.Certificate) error {
			err := verifyCertificate(certs, secret)
			verified = err == nil
			return err
		},
	}, tls.HelloCustom)
	spec, err := clientHello(fingerprints[c.Fingerprint])
	if err != nil {
		return nil, err
	}
	if err := tc.ApplyPreset(&spec); err != nil {
		return nil, err
	}
	if err := tc.BuildHandshakeState(); err != nil {
		return nil, err
	}
	h := tc.HandshakeState.Hello
	keys := tc.HandshakeState.State13.KeyShareKeys
	// Handshake prefix (4), legacy_version (2), random (32), session length (1).
	const sidOffset = 39
	if keys == nil || len(h.Raw) < sidOffset+32 || h.Raw[sidOffset-1] != 32 || len(h.Random) != 32 {
		return nil, errors.New("TLS 指纹不兼容 REALITY")
	}
	private := keys.Ecdhe
	if private == nil {
		private = keys.MlkemEcdhe
	}
	if private == nil {
		return nil, errors.New("TLS 指纹缺少 X25519 密钥")
	}
	pub, err := ecdh.X25519().NewPublicKey(cred.key[:])
	if err != nil {
		return nil, err
	}
	shared, err := private.ECDH(pub)
	if err != nil {
		return nil, err
	}
	secret, err = hkdf.Key(sha256.New, shared, h.Random[:20], "REALITY", 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(secret)
	if err != nil {
		return nil, err
	}
	box, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	auth := [16]byte{1, 8, 24, 0} // compatible REALITY wire version, then reserved byte
	binary.BigEndian.PutUint32(auth[4:8], uint32(time.Now().Unix()))
	copy(auth[8:], cred.sid[:])
	id := h.Raw[sidOffset : sidOffset+32]
	clear(id)
	h.SessionId = box.Seal(nil, h.Random[20:], auth[:], h.Raw)
	copy(id, h.SessionId)
	if err = tc.HandshakeContext(ctx); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("REALITY 握手被远端关闭")
		}
		return nil, err
	}
	if !verified || tc.ConnectionState().Version != tls.VersionTLS13 {
		return nil, errors.New("REALITY 认证未完成")
	}
	return tc, nil
}
