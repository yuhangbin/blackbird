package georules

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"blackbird/internal/storage"
)

//go:embed data/geosite.mrs
var bundledDomains []byte

//go:embed data/geoip.mrs
var bundledIPs []byte

const RefreshInterval = 24 * time.Hour

// One file contains both compressed sets so even a crash cannot mix versions.
type bundle struct {
	Checked time.Time `json:"checked"`
	Domain  []byte    `json:"geosite"`
	IP      []byte    `json:"geoip"`
	Digest  string    `json:"sha256"`
}

func (b *bundle) digest() string {
	return fmt.Sprintf("%x-%x", sha256.Sum256(b.Domain), sha256.Sum256(b.IP))
}

type Info struct {
	Source            string
	Checked           time.Time
	Domains, Prefixes int
}

type Snapshot struct {
	data    bundle
	info    Info
	domains domains
	ips     ranges
}

func (s *Snapshot) Info() Info                   { return s.info }
func (s *Snapshot) Domain(lowerHost string) bool { return s.domains.has(lowerHost) }
func (s *Snapshot) IP(addr netip.Addr) bool      { return s.ips.has(addr) }

func parse(b bundle, source string) (*Snapshot, error) {
	dn, d, err := unpack(b.Domain, domainKind)
	if err != nil {
		return nil, err
	}
	domains, err := readDomains(d, dn)
	if err != nil {
		return nil, err
	}
	pn, p, err := unpack(b.IP, ipKind)
	if err != nil {
		return nil, err
	}
	ips, err := readRanges(p, pn)
	if err != nil {
		return nil, err
	}
	// Reject empty, obviously incomplete or unrelated lists even if they are
	// structurally valid MRS files. A wrong direct list changes traffic routing.
	if dn < 1000 || pn < 1000 || !domains.has("www.baidu.com") || domains.has("example.org") ||
		!ips.has(netip.MustParseAddr("223.5.5.5")) || ips.has(netip.MustParseAddr("8.8.8.8")) {
		return nil, invalid
	}
	return &Snapshot{data: b, info: Info{source, b.Checked, dn, pn}, domains: domains, ips: ips}, nil
}

var embedded = sync.OnceValue(func() *Snapshot {
	s, err := parse(bundle{Domain: bundledDomains, IP: bundledIPs}, "内置")
	if err != nil {
		return &Snapshot{info: Info{Source: "不可用"}}
	}
	return s
})

type mirror struct{ name, base string }

type Store struct {
	dir     string
	active  atomic.Pointer[Snapshot]
	update  sync.Mutex
	mirrors []mirror
	client  *http.Client
}

// Open is entirely local. The caller can start an update after rendering.
func Open(dir string) *Store {
	s := &Store{dir: dir,
		mirrors: []mirror{
			{"GitHub", "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/meta/geo"},
			{"jsDelivr", "https://cdn.jsdelivr.net/gh/MetaCubeX/meta-rules-dat@meta/geo"},
		},
		client: &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
	if current, err := s.load("current.json", "缓存"); err == nil {
		s.active.Store(current)
	} else if prev, err := s.load("previous.json", "备份"); err == nil {
		s.active.Store(prev)
	} else {
		s.active.Store(embedded())
	}
	return s
}

// A zero-value ConnectionSession can use the embedded lists offline.
func (s *Store) Current() *Snapshot {
	if s != nil {
		if current := s.active.Load(); current != nil {
			return current
		}
	}
	return embedded()
}

// A fallback always schedules a repair, even if the backup was made today.
func (s *Store) NextCheck() time.Time {
	info := s.Current().Info()
	if info.Source == "备份" || info.Checked.IsZero() {
		return time.Time{}
	}
	return info.Checked.Add(RefreshInterval)
}

func (s *Store) load(name, source string) (*Snapshot, error) {
	f, err := os.Open(filepath.Join(s.dir, name))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	const maxCache = 3 * maxCompressed
	raw, err := io.ReadAll(io.LimitReader(f, maxCache+1))
	if err != nil || len(raw) > maxCache {
		return nil, invalid
	}
	var b bundle
	if json.Unmarshal(raw, &b) != nil || b.Checked.IsZero() || b.Checked.After(time.Now().Add(time.Minute)) || b.digest() != b.Digest {
		return nil, invalid
	}
	return parse(b, source)
}

func (s *Store) download(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxCompressed+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxCompressed {
		return nil, invalid
	}
	return data, nil
}

func (s *Store) fetch(ctx context.Context, m mirror) (*Snapshot, error) {
	d, err := s.download(ctx, m.base+"/geosite/cn.mrs")
	if err != nil {
		return nil, err
	}
	ip, err := s.download(ctx, m.base+"/geoip/cn.mrs")
	if err != nil {
		return nil, err
	}
	b := bundle{Checked: time.Now().UTC(), Domain: d, IP: ip}
	b.Digest = b.digest()
	return parse(b, m.name)
}

// Update never holds a lock on local lookups. Disk and memory only advance
// after both lists from the same mirror validate and the new file is durable.
func (s *Store) Update(ctx context.Context) error {
	if !s.update.TryLock() {
		return errors.New("规则库正在更新")
	}
	defer s.update.Unlock()
	var failures []error
	for _, m := range s.mirrors {
		next, err := s.fetch(ctx, m)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			failures = append(failures, fmt.Errorf("%s · %w", m.name, err))
			continue
		}
		old := s.Current()
		if old.data.Digest != "" && old.data.Digest != next.data.Digest && old.info.Source != "备份" {
			if err = storage.SaveJSON(filepath.Join(s.dir, "previous.json"), old.data); err != nil {
				return err
			}
		}
		if err = storage.SaveJSON(filepath.Join(s.dir, "current.json"), next.data); err != nil {
			return err
		}
		s.active.Store(next)
		return nil
	}
	return errors.Join(failures...)
}
