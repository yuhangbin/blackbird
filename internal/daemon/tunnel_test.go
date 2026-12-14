package daemon

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"blackbird/internal/core"
	"blackbird/internal/tun"
)

func TestTunnelConsoleOwnership(t *testing.T) {
	path, _, _ := startService(t)
	console := directConsole(t, path)
	observer := connect(t, path)
	if err := observer.Tunnel(true); err == nil {
		t.Fatal("non-owner may not enable TUN")
	}
	if err := console.Tunnel(false); err != nil {
		t.Fatal(err)
	}
	if !console.Snapshot().Listening {
		t.Fatal("disabling TUN stopped local proxy")
	}
	if err := console.Stop(); err != nil {
		t.Fatal(err)
	}
	if err := console.Tunnel(true); err == nil {
		t.Fatal("started without a listener")
	}
}

func TestTunnelCleanup(t *testing.T) {
	for _, test := range []string{"stop", "disable", "lost", "remove"} {
		t.Run(test, func(t *testing.T) {
			session := core.NewConnectionSession(nil)
			if err := session.Start("127.0.0.1:0", core.ConnectionConfig{Mode: core.DirectMode}); err != nil {
				t.Fatal(err)
			}
			defer session.Stop()
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer w.Close()
			engine, err := tun.Start(r, session)
			if err != nil {
				t.Fatal(err)
			}
			defer engine.Close()
			s := &Service{session: core.Controller{ConnectionSession: session, Path: t.TempDir() + "/test.json"}, system: &preferences{}, tunnel: engine}
			p := &peer{s: s, ctx: context.Background()}
			s.owner = p
			session.SetTunnel("utun-test", 0, "")
			go s.watchTunnel(engine, "utun-test")
			switch test {
			case "disable":
				err = p.Tunnel(false, nil)
			case "stop":
				err = p.Stop(false, nil)
			case "remove":
				err = p.Save(core.Settings{Mode: core.Global}, nil)
			case "lost":
				err = w.Close()
			}
			if err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(2 * time.Second)
			for session.Snapshot().TUN != "" && time.Now().Before(deadline) {
				time.Sleep(5 * time.Millisecond)
			}
			st := session.Snapshot()
			if st.TUN != "" || st.Listening != (test == "disable" || test == "lost") || (st.TUNError != "") != (test == "lost") {
				t.Fatalf("unexpected status: %+v", st)
			}
			if _, err = r.Stat(); !errors.Is(err, os.ErrClosed) {
				t.Fatal("device remained open")
			}
		})
	}
}
