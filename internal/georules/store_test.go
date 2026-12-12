package georules

import (
	"context"
	"encoding/binary"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"blackbird/internal/storage"
	"github.com/klauspost/compress/zstd"
)

// Remove one single-prefix range from the real snapshot. This gives us a
// second release with an observable change in routing, entirely in memory.
func withoutLastRange(t *testing.T) ([]byte, netip.Addr) {
	t.Helper()
	dec, err := zstd.NewReader(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer dec.Close()
	plain, err := dec.DecodeAll(bundledIPs, nil)
	if err != nil {
		t.Fatal(err)
	}
	last := netip.AddrFrom16([16]byte(plain[len(plain)-32:]))
	plain = plain[:len(plain)-32]
	for _, offset := range []int{5, 22} {
		binary.BigEndian.PutUint64(plain[offset:], binary.BigEndian.Uint64(plain[offset:])-1)
	}
	enc, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1), zstd.WithEncoderLevel(zstd.SpeedFastest))
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	return enc.EncodeAll(plain, nil), last
}

func TestUpdatesAndRecovery(t *testing.T) {
	dir := t.TempDir()
	s := Open(dir)
	if s.Current().Info().Source != "内置" || !s.NextCheck().IsZero() {
		t.Fatal("no offline snapshot")
	}
	var replies atomic.Int32
	second, removed := withoutLastRange(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/main/geosite/cn.mrs", "/backup/geosite/cn.mrs":
			w.Write(bundledDomains)
		case "/main/geoip/cn.mrs":
			w.Write(bundledIPs[:100])
		case "/backup/geoip/cn.mrs":
			switch replies.Load() {
			case 0:
				w.Write(bundledIPs)
			case 1:
				w.Write(second)
			default:
				http.Error(w, "down", 503)
			}
		default:
			t.Errorf("wrong path %q", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	s.mirrors = []mirror{{"primary", server.URL + "/main"}, {"secondary", server.URL + "/backup"}}
	if err := s.Update(t.Context()); err != nil {
		t.Fatal(err)
	}
	first := s.Current()
	if first.Info().Source != "secondary" || !first.Domain("www.baidu.com") || !s.NextCheck().Equal(first.Info().Checked.Add(24*time.Hour)) {
		t.Fatal("fallback failed")
	}
	current := filepath.Join(dir, "current.json")
	if fi, err := os.Stat(current); err != nil || fi.Mode().Perm() != 0600 {
		t.Fatal("not a private file")
	}
	if got := Open(dir).Current(); got.Info().Source != "缓存" || got.data.Digest != first.data.Digest {
		t.Fatal("cache not loaded")
	}
	replies.Store(1)
	if err := s.Update(t.Context()); err != nil {
		t.Fatal(err)
	}
	latest := s.Current()
	if latest == first || first.data.Digest == latest.data.Digest || !first.IP(removed) || latest.IP(removed) {
		t.Fatal("new pair not published")
	}
	// Refreshing an identical snapshot must not discard the last distinct pair.
	if err := s.Update(t.Context()); err != nil {
		t.Fatal(err)
	}
	latest = s.Current()
	replies.Store(2)
	if err := s.Update(t.Context()); err == nil || s.Current() != latest {
		t.Fatal("failed update replaced running pair")
	}
	if got := Open(dir).Current(); got.data.Digest != latest.data.Digest {
		t.Fatal("disk version changed on failure")
	}
	corrupt := latest.data
	corrupt.Digest = first.data.Digest
	if err := storage.SaveJSON(current, corrupt); err != nil {
		t.Fatal(err)
	}
	recovered := Open(dir)
	if recovered.Current().data.Digest != first.data.Digest || !recovered.Current().IP(removed) || recovered.Current().Info().Source != "备份" || !recovered.NextCheck().IsZero() {
		t.Fatal("did not use previous pair")
	}
	if err := os.WriteFile(filepath.Join(dir, "previous.json"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if got := Open(dir).Current(); got != embedded() {
		t.Fatal("failed to fall back to embedded snapshot")
	}
}

func TestConcurrentRefreshAndCancellation(t *testing.T) {
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
	}))
	defer server.Close()
	s := Open(t.TempDir())
	s.mirrors = []mirror{{"pending", server.URL}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.Update(ctx) }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("download didn't start")
	}
	if err := s.Update(ctx); err == nil {
		t.Fatal("second update started")
	}
	if !s.Current().Domain("www.qq.com") {
		t.Fatal("lost active data")
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) || s.Current() != embedded() {
		t.Fatal("update not cancelled", err)
	}
}

func TestLiveRuleUpdate(t *testing.T) {
	if os.Getenv("BLACKBIRD_LIVE_RULES") != "1" {
		t.Skip("set BLACKBIRD_LIVE_RULES=1 to test the public CN mirrors")
	}
	s := Open(t.TempDir())
	if err := s.Update(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Logf("updated %+v", s.Current().Info())
	if cached := Open(s.dir); cached.Current().data.Digest != s.Current().data.Digest || cached.NextCheck().Before(time.Now()) {
		t.Fatal("cannot reuse saved CN sets")
	}
}
