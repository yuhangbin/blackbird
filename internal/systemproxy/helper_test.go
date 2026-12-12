//go:build darwin || linux

package systemproxy

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

type localLink struct {
	server *HelperServer
	id     uint64
}

func (l *localLink) exchange(data []byte) ([]byte, error) { return l.server.Handle(l.id, data), nil }
func (l *localLink) close()                               { l.server.Disconnect(l.id) }

func testClient(t *testing.T, s *HelperServer, id uint64) *Client {
	c := NewClient(t.TempDir())
	c.local.sys = &isolated{service: service{ID: "local", Primary: true}}
	c.state = func() helperState { return enabledHelper }
	c.connect = func() (link, error) { return &localLink{s, id}, nil }
	t.Cleanup(func() { c.Close() })
	return c
}

func TestHelperLifecycle(t *testing.T) {
	m, d, _ := setup(t, nil)
	s := &HelperServer{manager: m}
	a, b := testClient(t, s, 1), testClient(t, s, 2)
	for range 3 {
		if err := a.Enable(address, ""); err != nil {
			t.Fatal(err)
		}
		if st, err := a.Status(); err != nil || !st.Active || !st.Managed || !st.Helper {
			t.Fatal(st, err)
		}
		if b.Recover() == nil || b.Enable(address, "") == nil {
			t.Fatal("second client acquired active service")
		}
		if err := b.Disable(); err != nil || !enabled(d.Config["HTTPEnable"]) {
			t.Fatal("unowned disable")
		}
		if err := a.Disable(); err != nil || d.Config != nil {
			t.Fatal("helper did not restore")
		}
	}
	if d.writes != 6 || a.local.sys.(*isolated).writes != 0 {
		t.Fatal("unexpected write count")
	}
	if err := a.Enable(address, ""); err != nil {
		t.Fatal(err)
	}
	d.Config["HTTPPort"] = float64(9888)
	s.Disconnect(1)
	if d.Config["HTTPPort"] != float64(9888) || d.Config["SOCKSProxy"] != nil {
		t.Fatal("disconnect did not preserve other proxy")
	}
}

func TestHelperStrictInputAndRecovery(t *testing.T) {
	m, d, dir := setup(t, nil)
	s := &HelperServer{manager: m}
	l := &localLink{s, 77}
	for _, q := range []string{
		`{"Version":1,"Op":"enable","Address":"0.0.0.0:1080"}`,
		`{"Version":1,"Op":"enable","Address":"127.0.0.1:0"}`,
		`{"Version":1,"Op":"enable","Address":"127.0.0.1:1080","After":{}}`,
		`{"Version":1,"Op":"disable","Address":"a"}`,
		`{"Version":1,"Op":"run"}`, `{"Version":2,"Op":"enable","Address":"127.0.0.1:9000"}`,
		`{"Version":1,"Op":"ping"}{}`,
	} {
		var r response
		if json.Unmarshal(s.Handle(77, []byte(q)), &r) != nil || r.Error == "" || d.writes != 0 {
			t.Fatal(q)
		}
	}
	if _, err := call(l, request{Op: "enable", Address: address}); err != nil {
		t.Fatal(err)
	}
	d.fail = errors.New("interrupted")
	l.close()
	if _, err := os.Stat(filepath.Join(dir, "proxy-backup.json")); err != nil {
		t.Fatal("lost journal")
	}
	if _, err := call(l, request{Op: "recover"}); err != nil || d.Config != nil {
		t.Fatal("could not recover", err)
	}
}

func TestHelperConflictAndNoDuplicateWrite(t *testing.T) {
	m, d, _ := setup(t, properties{"HTTPEnable": float64(1), "HTTPPort": float64(7888), "HTTPProxy": "127.0.0.1"})
	c := testClient(t, &HelperServer{manager: m}, 1)
	var conflict *Conflict
	if !errors.As(c.Enable(address, ""), &conflict) || conflict.Token == "" || d.writes != 0 {
		t.Fatal("missing conflict")
	}
	if err := c.Enable(address, conflict.Token); err != nil {
		t.Fatal(err)
	}
	c.state = func() helperState { return needsApproval }
	if err := c.Disable(); err != nil || d.Config["HTTPPort"] != float64(7888) {
		t.Fatal("changed controller during restore")
	}
	c.state = func() helperState { return enabledHelper }
	c.connect = func() (link, error) { return nil, errors.New("XPC down") }
	if c.Enable(address, "") == nil || c.local.sys.(*isolated).writes != 0 {
		t.Fatal("transport error triggered a second write")
	}
	c.state = func() helperState { return notInstalled }
	if err := c.Enable(address, ""); err != nil {
		t.Fatal(err)
	}
	c.state = func() helperState { return enabledHelper }
	if err := c.Disable(); err != nil || c.local.sys.(*isolated).writes != 2 {
		t.Fatal("original method must restore")
	}
}
