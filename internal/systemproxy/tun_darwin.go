//go:build darwin && cgo

package systemproxy

/*
int bb_tun_fd(void *);
*/
import "C"

import (
	"errors"
	"fmt"
	"os"

	"blackbird/internal/utun"
	"golang.org/x/sys/unix"
)

func platformPrepare() (*os.File, error)   { return utun.Open() }
func platformActivate(file *os.File) error { return utun.Activate(file) }

// TunnelFD is only called by the authenticated NSXPC listener. NSFileHandle
// owns this duplicate. The original stays alive until activation or disconnect.
func (s *HelperServer) TunnelFD(id uint64) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tunnel == nil || id == 0 || s.tunOwner != id {
		return -1
	}
	fd, err := unix.FcntlInt(s.tunnel.Fd(), unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		return -1
	}
	return fd
}

// PrepareTunnel lends the daemon a packet fd before modifying the routing
// table. The caller starts the packet pumps and then invokes activate once.
func PrepareTunnel() (file *os.File, activate func() error, release func(), err error) {
	switch platformState() {
	case enabledHelper:
	case needsApproval:
		return nil, nil, nil, errors.New(approvalHint)
	case unbundled:
		return nil, nil, nil, errors.New("TUN 需要 Blackbird.app 和 Helper，无开发者证书可从源码运行 ./macos/install.sh --local")
	default:
		return nil, nil, nil, errors.New("TUN 需要新版 Helper，请在终端运行 blackbird helper install")
	}
	l, err := platformConnect()
	if err != nil {
		return nil, nil, nil, err
	}
	ok := false
	defer func() {
		if !ok {
			l.close()
		}
	}()
	r, err := call(l, request{Op: "tun-prepare"})
	if err != nil {
		return nil, nil, nil, fmt.Errorf("无法准备 TUN，请确认 Helper 版本 · %w", err)
	}
	fd := int(C.bb_tun_fd(l.(*xpcLink).ptr))
	if fd < 0 {
		return nil, nil, nil, errors.New("Helper 传递 utun 句柄失败")
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		unix.Close(fd)
		return nil, nil, nil, err
	}
	file = os.NewFile(uintptr(fd), r.Interface)
	ok = true
	return file, func() error {
		_, err := call(l, request{Op: "tun-activate"})
		return err
	}, l.close, nil
}
