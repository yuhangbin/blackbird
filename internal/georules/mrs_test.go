package georules

import (
	"net/netip"
	"os"
	"testing"
)

func TestRealSnapshot(t *testing.T) {
	for i, file := range []string{"data/geosite.mrs", "data/geoip.mrs"} {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		n, b, err := unpack(raw, byte(i))
		if err != nil {
			t.Fatal(file, err)
		}
		t.Log(file, n)
		if i == 0 {
			d, err := readDomains(b, n)
			if err != nil {
				t.Fatal(file, err)
			}
			for h, want := range map[string]bool{"baidu.com": true, "www.baidu.com": true, "www.qq.com": true, "bilibili.com": true, "abc.cn": true, "baidu.com.example.org": false, "notbaidu.com": false, "google.com": false, "example.org": false} {
				if d.has(h) != want {
					t.Errorf("unexpected match for %s", h)
				}
			}
		} else {
			r, err := readRanges(b, n)
			if err != nil {
				t.Fatal(file, err)
			}
			for a, want := range map[string]bool{"223.5.5.5": true, "::ffff:223.5.5.5": true, "240e::1": true, "8.8.8.8": false, "2001:4860:4860::8888": false} {
				if r.has(netip.MustParseAddr(a)) != want {
					t.Errorf("unexpected match for %s", a)
				}
			}
		}
	}
}

func TestMalformedMRS(t *testing.T) {
	for _, raw := range [][]byte{nil, []byte("html"), bundledDomains[:200], bundledIPs, bundledDomains[:len(bundledDomains)-1], make([]byte, maxCompressed+1)} {
		if _, _, err := unpack(raw, domainKind); err == nil {
			t.Fatal("accepted invalid domain file")
		}
	}
	n, d, err := unpack(bundledDomains, domainKind)
	if err != nil {
		t.Fatal(err)
	}
	header := d
	shapeOffset := 8 + len(header.vector(8))
	for _, offset := range []int{0, shapeOffset, len(d) - 1} {
		broken := append(payload{}, d...)
		broken[offset] = 0xff
		if _, err := readDomains(broken, n); err == nil {
			t.Fatal("invalid trie accepted", offset)
		}
	}
	if _, err = readDomains(d[:len(d)-1], n); err == nil {
		t.Fatal("accepted truncated trie")
	}
	n, ip, err := unpack(bundledIPs, ipKind)
	if err != nil {
		t.Fatal(err)
	}
	// Overlap two adjacent ranges.
	copy(ip[40:56], ip[8:24])
	if _, err = readRanges(ip, n); err == nil {
		t.Fatal("overlap accepted")
	}
}

func TestRangeBoundaries(t *testing.T) {
	n, ip, err := unpack(bundledIPs, ipKind)
	if err != nil {
		t.Fatal(err)
	}
	r, err := readRanges(ip, n)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < len(r); i += 32 {
		lo := netip.AddrFrom16([16]byte(r[i : i+16]))
		hi := netip.AddrFrom16([16]byte(r[i+16 : i+32]))
		if !r.has(lo) || !r.has(hi) {
			t.Errorf("excluded range endpoint %s...%s", lo, hi)
		}
		if i > 0 && lo.Prev() != netip.AddrFrom16([16]byte(r[i-16:i])) && r.has(lo.Prev()) {
			t.Errorf("matched a gap before %s", lo)
		}
	}
}
