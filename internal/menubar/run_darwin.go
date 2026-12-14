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
				checks.stop()
				switch key {
				case "probe-stop":
				case "probe-all":
					e = checks.start(ctx, o)
				case "console":
					e = o.openConsole()
				default:
					e = o.perform(ctx, key, confirmNative)
				}
				quit := C.int(0)
				if key == "quit" && e == nil {
					quit = 1
				}
				msg := ""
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

// A private .command lets Terminal run the exact app and config, without
// relying on PATH or requesting Apple Events automation permission.
func (o Options) openConsole() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(o.Socket), "Blackbird-*.command")
	if err != nil {
		return err
	}
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
	_, err = fmt.Fprintf(f, "#!/bin/sh\n/bin/rm -- \"$0\"\nexec %s -config %s\n", quote(exe), quote(o.File))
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
