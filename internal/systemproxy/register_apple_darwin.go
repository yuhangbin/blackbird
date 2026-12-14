//go:build darwin && cgo && !blackbird_local

package systemproxy

/*
#include <stdlib.h>
char *bb_register(int);
*/
import "C"

import (
	"errors"
	"unsafe"
)

const canRegisterFromDaemon = true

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
