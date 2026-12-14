//go:build darwin && cgo

// blackbird-helper is a launchd Mach service. It has no command-line
// configuration, no network listener and no access to user subscriptions.
package main

/*
#cgo blackbird_local CFLAGS: -DBB_LOCAL_BUILD
#include <stdlib.h>
int bb_listen(void);
*/
import "C"

import (
	"os"
	"runtime"
	"syscall"
	"unsafe"

	"blackbird/internal/systemproxy"
)

const journalDir = "/private/var/db/io.blackbirdproxy.Blackbird.ProxyHelper"

var server *systemproxy.HelperServer

func init() { runtime.LockOSThread() }

func main() {
	if os.Geteuid() != 0 || len(os.Args) != 1 {
		os.Exit(1)
	}
	// The parent is a system directory. Never follow a caller's symlink or
	// accept a journal owned by another user.
	if err := os.Mkdir(journalDir, 0700); err != nil && !os.IsExist(err) {
		os.Exit(1)
	}
	fi, err := os.Lstat(journalDir)
	if err != nil || !fi.IsDir() || fi.Mode().Perm() != 0700 || fi.Sys().(*syscall.Stat_t).Uid != 0 {
		os.Exit(1)
	}
	server = systemproxy.NewHelperServer(journalDir)
	os.Exit(int(C.bb_listen()))
}

//export bb_perform
func bb_perform(id C.ulonglong, p unsafe.Pointer, n C.int) *C.char {
	if p == nil || n < 1 || n > 1024 {
		return nil
	}
	return C.CString(string(server.Handle(uint64(id), C.GoBytes(p, n))))
}

//export bb_tunnel_fd
func bb_tunnel_fd(id C.ulonglong) C.int { return C.int(server.TunnelFD(uint64(id))) }

//export bb_lost
func bb_lost(id C.ulonglong) { server.Disconnect(uint64(id)) }
