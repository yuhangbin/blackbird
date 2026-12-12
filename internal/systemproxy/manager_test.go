//go:build darwin || linux

package systemproxy

import (
	"errors"
	"maps"
	"os"
	"reflect"
	"strings"
	"testing"
)

type isolated struct {
	service
	fail   error
	writes int
}

func (d *isolated) read(id string) (service, error) {
	if id != "" && id != d.ID {
		return service{}, errors.New("wrong interface")
	}
	s := d.service
	s.Config = maps.Clone(s.Config)
	s.Effective = maps.Clone(s.Config)
	return s, nil
}

func (d *isolated) change(c change) error {
	if d.ID != c.ID || c.RequirePrimary && !d.Primary || !reflect.DeepEqual(d.Config, c.Before) {
		return errors.New("changed")
	}
	err := d.fail
	d.fail = nil
	if err == nil || err == errApply {
		d.writes++
		d.Config = maps.Clone(c.After)
	}
	return err
}

func setup(t *testing.T, p properties) (*Manager, *isolated, string) {
	t.Helper()
	dir := t.TempDir()
	d := &isolated{service: service{ID: "device", Name: "Wi-Fi", Primary: true, Config: p}}
	m := New(dir)
	m.sys = d
	t.Cleanup(func() { m.Close() })
	return m, d, dir
}

const address = "127.0.0.1:21080"

func TestExistingProxyAndRecovery(t *testing.T) {
	p := properties{"HTTPEnable": float64(1), "HTTPProxy": "127.0.0.1", "HTTPPort": float64(7888),
		"ExceptionsList": []any{"localhost", "*.local"}, "ProxyAutoConfigEnable": float64(1),
		"ProxyAutoConfigURLString": "https://example.org/secret", "ProxyAutoDiscoveryEnable": float64(1)}
	m, d, dir := setup(t, p)
	var conflict *Conflict
	if err := m.Enable(address, ""); !errors.As(err, &conflict) || d.writes != 0 || strings.Contains(err.Error(), "secret") {
		t.Fatal("no safe conflict prompt")
	}
	original := conflict.Token
	p["HTTPPort"] = float64(8888)
	if err := m.Enable(address, original); !errors.As(err, &conflict) || d.writes != 0 {
		t.Fatal("stale confirmation accepted")
	}
	if err := m.Enable(address, conflict.Token); err != nil {
		t.Fatal(err)
	}
	if st, err := m.Status(); err != nil || !st.Active || !st.Managed {
		t.Fatal("incorrect status", st, err)
	}
	for _, k := range protocols {
		if d.Config[k+"Port"] != float64(21080) || d.Config[k+"Proxy"] != "127.0.0.1" || !enabled(d.Config[k+"Enable"]) {
			t.Fatal("wrong endpoint", k)
		}
	}
	if enabled(d.Config[automatic[0]]) || enabled(d.Config[automatic[1]]) || !reflect.DeepEqual(d.Config["ExceptionsList"], p["ExceptionsList"]) {
		t.Fatal("auto proxy or exceptions")
	}
	if f, e := os.Stat(m.path); e != nil || f.Mode().Perm() != 0600 {
		t.Fatal("journal not private")
	}
	second := New(dir)
	second.sys = d
	if err := second.Recover(); !errors.Is(err, errBusy) {
		t.Fatal("recovered live session", err)
	}
	if err := second.Enable(address, ""); !errors.Is(err, errBusy) {
		t.Fatal("took over live session")
	}
	// Simulate process exit without running Close.
	m.release()
	if err := second.Recover(); err != nil || !reflect.DeepEqual(d.Config, p) {
		t.Fatal("did not recover exact original", err)
	}
	if _, err := os.Stat(m.path); !os.IsNotExist(err) {
		t.Fatal("stale journal")
	}
	if err := second.Recover(); err != nil || d.writes != 2 {
		t.Fatal("not idempotent")
	}
}

func TestOtherClientAndServiceSwitch(t *testing.T) {
	m, d, _ := setup(t, properties{"SOCKSEnable": float64(0), "SOCKSPort": float64(9001)})
	if err := m.Enable(address, ""); err != nil {
		t.Fatal(err)
	}
	d.Config["HTTPPort"] = float64(7888)
	d.Config["ExceptionsList"] = []any{"changed"}
	if st, _ := m.Status(); st.Active || !st.Managed || d.writes != 1 {
		t.Fatal("client fought external change")
	}
	d.Primary = false
	if st, _ := m.Status(); st.Active || !strings.Contains(st.Detail, "网络已切换") {
		t.Fatal("service switch missed")
	}
	if err := m.Disable(); err != nil {
		t.Fatal(err)
	}
	if d.Config["HTTPPort"] != float64(7888) || d.Config["HTTPSPort"] != nil || d.Config["SOCKSPort"] != float64(9001) || !reflect.DeepEqual(d.Config["ExceptionsList"], []any{"changed"}) {
		t.Fatal("incorrect selective restore", d.Config)
	}
	d.Primary = true
	var c *Conflict
	if !errors.As(m.Enable(address, ""), &c) {
		t.Fatal("missing conflict")
	}
	if err := m.Enable(address, c.Token); err != nil {
		t.Fatal(err)
	}
	other := properties{"HTTPEnable": float64(1), "HTTPPort": float64(7888)}
	d.Config = other
	writes := d.writes
	if err := m.Close(); err != nil || d.writes != writes || !reflect.DeepEqual(d.Config, other) {
		t.Fatal("overwrote new proxy")
	}
	if !errors.Is(m.Enable(address, ""), os.ErrClosed) {
		t.Fatal("late command after exit")
	}
}

func TestRollbackAndRetry(t *testing.T) {
	m, d, _ := setup(t, nil)
	for _, invalid := range []string{"127.0.0.1:0", "0.0.0.0:80", "example.org:80"} {
		if m.Enable(invalid, "") == nil {
			t.Fatal("invalid listener accepted")
		}
	}
	for _, failure := range []error{errors.New("unauthorized"), errApply} {
		d.fail = failure
		if err := m.Enable(address, ""); !errors.Is(err, failure) || d.Config != nil || m.saved != nil || m.lease != nil {
			t.Fatal("failed rollback", err)
		}
	}
	if err := m.Enable("[::1]:1080", ""); err != nil {
		t.Fatal(err)
	}
	d.fail = errors.New("denied")
	if err := m.Disable(); err == nil || m.saved == nil || m.lease == nil {
		t.Fatal("lost retry state")
	}
	if _, err := os.Stat(m.path); err != nil {
		t.Fatal("lost backup")
	}
	if err := m.Disable(); err != nil || d.Config != nil {
		t.Fatal("retry failed", err)
	}
}

func TestDamagedJournalAndCredentials(t *testing.T) {
	m, d, _ := setup(t, properties{"SOCKSUser": "owner"})
	if m.Enable(address, "") == nil {
		t.Fatal("existing credentials would be sent to new proxy")
	}
	d.Config = nil
	if err := os.WriteFile(m.path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if m.Recover() == nil || m.Enable(address, "") == nil || d.writes != 0 {
		t.Fatal("corrupt journal ignored or overwritten")
	}
}
