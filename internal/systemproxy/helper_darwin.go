//go:build darwin && cgo

package systemproxy

/*
#cgo LDFLAGS: -framework ServiceManagement
#include <stdlib.h>
int bb_helper_state(void);
char *bb_register(int);
void bb_settings(void);
void *bb_connect(void);
char *bb_exchange(void*, const char*);
void bb_disconnect(void*);
*/
import "C"

import (
	"errors"
	"unsafe"
)

func platformState() helperState { return helperState(C.bb_helper_state()) }
func platformOpenSettings()      { C.bb_settings() }
func platformRegister(install bool) error {
	var enable C.int
	if install {
		enable = 1
	}
	msg := C.bb_register(enable)
	if msg == nil {
		return nil
	}
	defer C.free(unsafe.Pointer(msg))
	return errors.New(C.GoString(msg))
}

type xpcLink struct{ ptr unsafe.Pointer }

func platformConnect() (link, error) {
	p := C.bb_connect()
	if p == nil {
		return nil, errors.New("无法验证 Blackbird 签名")
	}
	return &xpcLink{p}, nil
}

func (l *xpcLink) exchange(data []byte) ([]byte, error) {
	payload := C.CString(string(data))
	defer C.free(unsafe.Pointer(payload))
	reply := C.bb_exchange(l.ptr, payload)
	if reply == nil {
		return nil, errors.New("Helper 未响应，请检查系统批准状态和签名")
	}
	defer C.free(unsafe.Pointer(reply))
	return []byte(C.GoString(reply)), nil
}
func (l *xpcLink) close() { C.bb_disconnect(l.ptr); l.ptr = nil }
