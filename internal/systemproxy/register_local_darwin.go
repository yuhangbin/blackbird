//go:build darwin && cgo && blackbird_local

package systemproxy

/*
#cgo CFLAGS: -DBB_LOCAL_BUILD
#include <stdlib.h>
char *bb_client_hash(void);
char *bb_helper_hash(void);
*/
import "C"

import (
	_ "embed"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"unsafe"
)

//go:embed local_helper.sh
var localHelperScript string

const canRegisterFromDaemon = false

func platformRegister(install bool) error {
	client, helper := C.bb_client_hash(), C.bb_helper_hash()
	defer C.free(unsafe.Pointer(client))
	defer C.free(unsafe.Pointer(helper))
	if client == nil || helper == nil {
		return errors.New("本机签名信息不完整，请重新构建 Blackbird.app")
	}
	action := "uninstall"
	if install {
		action = "install"
	}
	// Only a foreground Terminal command may request administrator access.
	// Never run the app, its user-controlled settings or the project as root.
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("请在终端执行 ./bin/blackbird helper %s 并授权", action)
	}
	defer tty.Close()
	cmd := exec.Command("/usr/bin/sudo", "/bin/bash", "-c", localHelperScript,
		"blackbird-helper", action, C.GoString(client), C.GoString(helper))
	cmd.Stdout, cmd.Stderr = tty, tty
	if install {
		fmt.Fprintln(tty, "正在安装 Blackbird 本机 Helper。请根据 sudo 提示授权。")
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		file, err := os.Open(filepath.Join(filepath.Dir(exe), "BlackbirdProxyHelper"))
		if err != nil {
			return err
		}
		defer file.Close()
		cmd.Stdin = file
	}
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("本机 Helper %s 失败 · %w", action, err)
	}
	return nil
}
