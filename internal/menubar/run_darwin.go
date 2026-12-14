//go:build darwin && cgo

package menubar

/*
#cgo CFLAGS: -fblocks -mmacosx-version-min=13.0
#cgo LDFLAGS: -framework AppKit
#include <stdlib.h>
void bbMenuRun(void);
void bbMenuUpdate(const char *);
void bbMenuFinish(const char *, int);
int bbMenuConfirm(const char *, const char *);
*/
import "C"

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"blackbird/internal/systemproxy"
)

func init() {
	// NSApplication.run must execute on the original process thread.
	if os.Getenv(childEnv) == "1" || FinderLaunch() {
		runtime.LockOSThread()
	}
}

func FinderLaunch() bool {
	exe, err := os.Executable()
	return err == nil && os.Getppid() == 1 && strings.HasSuffix(exe, ".app/Contents/MacOS/blackbird")
}

const childEnv = "BLACKBIRD_MENUBAR_CHILD"

func launch(o Options) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	defer r.Close()
	cmd := exec.Command(exe, "-config", o.File, "-listen", o.Listen, "menubar")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Env = append(os.Environ(), childEnv+"=1")
	cmd.Stdout = w
	err = cmd.Start()
	w.Close()
	if err != nil {
		return err
	}
	cmd.Process.Release()
	r.SetReadDeadline(time.Now().Add(10 * time.Second))
	line, err := bufio.NewReader(r).ReadString('\n')
	if err != nil {
		return errors.New("状态栏未能启动，请检查当前 macOS 图形会话")
	}
	if msg, ok := strings.CutPrefix(line, "error:"); ok {
		return errors.New(strings.TrimSpace(msg))
	}
	fmt.Print(line)
	return nil
}

var actions = make(chan string, 1)

//export bbMenuReady
func bbMenuReady() {
	if os.Getenv(childEnv) == "1" {
		fmt.Println("Blackbird 状态栏已启动")
		os.Stdout.Close()
		os.Unsetenv(childEnv)
	}
}

//export bbMenuAction
func bbMenuAction(raw *C.char) {
	actions <- C.GoString(raw)
}

func confirmNative(title, detail string) bool {
	t, d := C.CString(title), C.CString(detail)
	defer C.free(unsafe.Pointer(t))
	defer C.free(unsafe.Pointer(d))
	return C.bbMenuConfirm(t, d) != 0
}

func updateNative(d display) {
	data, err := json.Marshal(d)
	if err != nil {
		return
	}
	raw := C.CString(string(data))
	C.bbMenuUpdate(raw)
	C.free(unsafe.Pointer(raw))
}

func Run(o Options) (err error) {
	child := os.Getenv(childEnv) == "1"
	if !child && !FinderLaunch() {
		return launch(o)
	}
	defer func() {
		if child && err != nil {
			fmt.Println("error:" + err.Error())
		}
	}()
	lock, err := os.OpenFile(o.Socket+".menubar.lock", os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			if child {
				fmt.Println("Blackbird 状态栏已在运行")
			}
			return nil
		}
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	refresh := make(chan struct{}, 1)
	var checks latencyChecks
	go o.observe(ctx, refresh, &checks, updateNative)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case key := <-actions:
				var e error
				var msg string
				checks.stop()
				switch key {
				case "probe-stop":
				case "probe-all":
					e = checks.start(ctx, o)
				case "console":
					e = o.openTerminal("-config", o.File)
				case "helper-install", "helper-status", "helper-uninstall":
					msg, e = o.manageHelper(strings.TrimPrefix(key, "helper-"))
				default:
					e = o.perform(ctx, key, confirmNative)
				}
				quit := C.int(0)
				if key == "quit" && e == nil {
					quit = 1
				}
				if e != nil && !errors.Is(e, context.Canceled) {
					msg = e.Error()
				}
				raw := C.CString(msg)
				C.bbMenuFinish(raw, quit)
				C.free(unsafe.Pointer(raw))
				select {
				case refresh <- struct{}{}:
				default:
				}
			}
		}
	}()
	C.bbMenuRun()
	return nil
}

func (o Options) manageHelper(op string) (string, error) {
	if op == "status" {
		return systemproxy.HelperCommand(op)
	}
	title := "安装或授权 Blackbird 辅助服务？"
	detail := "辅助服务用于设置与恢复系统代理，以及创建 TUN 虚拟网卡。"
	if op == "uninstall" {
		title = "卸载 Blackbird 辅助服务？"
		detail = "请先关闭系统代理和 TUN。卸载后将保留订阅与个人配置。"
	}
	if systemproxy.HelperNeedsTerminal {
		detail += "将打开系统终端，请按提示授权。"
	}
	if !confirmNative(title, detail) {
		return "", context.Canceled
	}
	if systemproxy.HelperNeedsTerminal {
		return "", o.openTerminal("helper", op)
	}
	return systemproxy.HelperCommand(op)
}

// A private .command lets Terminal run the exact app and arguments, without
// relying on PATH or requesting Apple Events automation permission.
func (o Options) openTerminal(args ...string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(o.Socket), "Blackbird-*.command")
	if err != nil {
		return err
	}
	_, err = f.WriteString(terminalScript(exe, args...))
	if err == nil {
		err = f.Chmod(0700)
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = exec.Command("/usr/bin/open", "-a", "Terminal", f.Name()).Run()
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}

func terminalScript(exe string, args ...string) string {
	command := "#!/bin/sh\n/bin/rm -- \"$0\"\nexec"
	for _, arg := range append([]string{exe}, args...) {
		command += " '" + strings.ReplaceAll(arg, "'", "'\\''") + "'"
	}
	return command + "\n"
}
