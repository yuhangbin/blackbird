package mieru

import (
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"time"

	"golang.org/x/crypto/chacha20poly1305"
)

const (
	openRequest   byte = 2
	openResponse  byte = 3
	closeRequest  byte = 4
	closeResponse byte = 5
	clientData    byte = 6
	serverData    byte = 7
	serverAck     byte = 9
	metadataSize       = 32
	maxData            = 32768
)

func sessionCipher(passwordHash []byte, now time.Time) (cipher.AEAD, error) {
	var epoch [8]byte
	binary.BigEndian.PutUint64(epoch[:], uint64(now.Round(2*time.Minute).Unix()))
	salt := sha256.Sum256(epoch[:])
	key, err := pbkdf2.Key(sha256.New, string(passwordHash), salt[:], 64, chacha20poly1305.KeySize)
	if err != nil {
		return nil, err
	}
	return chacha20poly1305.NewX(key)
}

// Each direction transmits its own first nonce. Metadata and any nonempty
// payload are separate AEAD messages with successive big-endian nonces.
type nonce [chacha20poly1305.NonceSizeX]byte

func (n *nonce) advance() {
	for i := len(n) - 1; i >= 0; i-- {
		n[i]++
		if n[i] != 0 {
			return
		}
	}
}
func clientNonce(user string) nonce {
	var n nonce
	rand.Read(n[:])
	hint := sha256.Sum256(append([]byte(user), n[:16]...))
	copy(n[20:], hint[:4])
	return n
}

type sender struct {
	dst          io.Writer
	key          cipher.AEAD
	iv           nonce
	session, seq uint32
}

func (s *sender) send(kind byte, body []byte) error {
	var meta [metadataSize]byte
	meta[0] = kind
	binary.BigEndian.PutUint32(meta[2:], uint32(time.Now().Unix()/60))
	binary.BigEndian.PutUint32(meta[6:], s.session)
	binary.BigEndian.PutUint32(meta[10:], s.seq)
	if kind == clientData {
		binary.BigEndian.PutUint16(meta[18:], 64)
		binary.BigEndian.PutUint16(meta[22:], uint16(len(body)))
	} else {
		binary.BigEndian.PutUint16(meta[15:], uint16(len(body)))
	}
	wire := make([]byte, 0, len(s.iv)+metadataSize+2*s.key.Overhead()+len(body))
	if kind == openRequest {
		wire = append(wire, s.iv[:]...)
	}
	wire = s.key.Seal(wire, s.iv[:], meta[:], nil)
	s.iv.advance()
	if len(body) > 0 {
		wire = s.key.Seal(wire, s.iv[:], body, nil)
		s.iv.advance()
	}
	s.seq++
	n, err := s.dst.Write(wire)
	if err == nil && n != len(wire) {
		err = io.ErrShortWrite
	}
	return err
}

type receiver struct {
	src          io.Reader
	key          cipher.AEAD
	iv           nonce
	session, seq uint32
	initialized  bool
	pending      []byte
}

func (r *receiver) decrypt(buf []byte) ([]byte, error) {
	if _, err := io.ReadFull(r.src, buf); err != nil {
		return nil, err
	}
	plain, err := r.key.Open(buf[:0], r.iv[:], buf, nil)
	if err != nil {
		return nil, errors.New("Mieru 数据认证失败")
	}
	r.iv.advance()
	return plain, nil
}

func (r *receiver) receive() error {
	if !r.initialized {
		if _, err := io.ReadFull(r.src, r.iv[:]); err != nil {
			return fmt.Errorf("Mieru 未返回握手: %w", err)
		}
		r.initialized = true
	}
	var header [metadataSize + chacha20poly1305.Overhead]byte
	m, err := r.decrypt(header[:])
	if err != nil {
		return err
	}
	if binary.BigEndian.Uint32(m[6:]) != r.session {
		return errors.New("Mieru 会话 ID 不匹配")
	}
	delta := int64(binary.BigEndian.Uint32(m[2:])) - time.Now().Unix()/60
	if delta < -1 || delta > 1 {
		return errors.New("Mieru 时间戳无效，请检查本机时间")
	}
	kind := m[0]
	var prefix, size, suffix int
	switch kind {
	case openResponse, closeRequest, closeResponse:
		if m[14] != 0 {
			return fmt.Errorf("Mieru 会话被拒绝，状态码 %d", m[14])
		}
		size = int(binary.BigEndian.Uint16(m[15:]))
		suffix = int(m[17])
		if size > 1024 || kind == openResponse && r.seq != 0 {
			return errors.New("Mieru 会话控制帧无效")
		}
	case serverData, serverAck:
		prefix = int(m[21])
		size = int(binary.BigEndian.Uint16(m[22:]))
		suffix = int(m[24])
		if size > maxData || kind == serverAck && size != 0 {
			return errors.New("Mieru 数据长度无效")
		}
	default:
		return fmt.Errorf("不支持的 Mieru 帧类型 %d", kind)
	}
	if kind == openResponse || kind == serverData {
		if binary.BigEndian.Uint32(m[10:]) != r.seq {
			return errors.New("Mieru 响应序号无效")
		}
		r.seq++
	}
	if prefix != 0 {
		if _, err := io.CopyN(io.Discard, r.src, int64(prefix)); err != nil {
			return err
		}
	}
	var data []byte
	if size > 0 {
		data, err = r.decrypt(make([]byte, size+r.key.Overhead()))
		if err != nil {
			return err
		}
	}
	if suffix != 0 {
		if _, err := io.CopyN(io.Discard, r.src, int64(suffix)); err != nil {
			return err
		}
	}
	if kind == closeRequest || kind == closeResponse {
		return io.EOF
	}
	r.pending = data
	return nil
}

func (r *receiver) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for len(r.pending) == 0 {
		if err := r.receive(); err != nil {
			return 0, err
		}
	}
	n := copy(p, r.pending)
	r.pending = r.pending[n:]
	return n, nil
}
