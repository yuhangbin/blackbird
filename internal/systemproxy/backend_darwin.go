//go:build darwin && cgo

package systemproxy

/*
#cgo LDFLAGS: -framework Foundation -framework SystemConfiguration -framework Security
#include <stdlib.h>
char *bb_read(const char *);
int bb_change(const char *);
*/
import "C"

import (
	"encoding/json"
	"errors"
	"unsafe"
)

type native struct{}

func (native) read(id string) (service, error) {
	key := C.CString(id)
	defer C.free(unsafe.Pointer(key))
	raw := C.bb_read(key)
	if raw == nil {
		return service{}, errors.New("无法读取 macOS 网络服务，请检查网络连接")
	}
	defer C.free(unsafe.Pointer(raw))
	var s service
	if err := json.Unmarshal([]byte(C.GoString(raw)), &s); err != nil || s.ID == "" {
		return service{}, errors.New("系统代理配置无法安全解析")
	}
	return s, nil
}

func (native) change(c change) error {
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	payload := C.CString(string(raw))
	defer C.free(unsafe.Pointer(payload))
	switch C.bb_change(payload) {
	case 0:
		return nil
	case 1:
		return errors.New("未获得 macOS 网络配置权限")
	case 2:
		return errors.New("网络服务或代理配置已变化，请重新检查")
	case 4:
		return errApply
	default:
		return errors.New("macOS 系统代理写入失败")
	}
}
