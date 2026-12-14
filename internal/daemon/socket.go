// Package daemon owns the long-lived proxy session. Its control socket is
// separate from the unauthenticated HTTP/SOCKS listener.
package daemon

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

var (
	ErrOffline = errors.New("后台服务未运行")
	ErrRunning = errors.New("该配置已有后台服务")
)

// A short name also works with macOS's 104-byte sockaddr_un and long
// Application Support paths. Refuse pre-created directories owned by others.
func SocketPath(file string) (string, error) {
	// Resolve the existing ancestor before hashing. The settings directory
	// may not exist until the first Save, especially below /tmp on macOS.
	abs, err := filepath.Abs(file)
	if err != nil {
		return "", err
	}
	parent, base := filepath.Dir(abs), filepath.Base(abs)
	for {
		real, e := filepath.EvalSymlinks(parent)
		if e == nil {
			file = filepath.Join(real, base)
			break
		}
		if !os.IsNotExist(e) || filepath.Dir(parent) == parent {
			return "", e
		}
		base = filepath.Join(filepath.Base(parent), base)
		parent = filepath.Dir(parent)
	}
	uid := os.Geteuid()
	dir := fmt.Sprintf("/tmp/blackbird-%d", uid)
	if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
		return "", err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || info.Mode().Perm() != 0700 || info.Sys().(*syscall.Stat_t).Uid != uint32(uid) {
		return "", errors.New("后台服务目录的所有者或权限异常")
	}
	sum := sha256.Sum256([]byte(file))
	return filepath.Join(dir, fmt.Sprintf("%x.sock", sum[:16])), nil
}

func bind(path string) (*net.UnixListener, *os.File, error) {
	// Keep the lock inode across restarts. A second starter must never
	// unlink a running service's socket, even before its first accept.
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, nil, ErrRunning
		}
		return nil, nil, err
	}
	fail := func(err error) (*net.UnixListener, *os.File, error) {
		lock.Close()
		return nil, nil, err
	}
	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return fail(errors.New("后台服务路径已被其他文件占用"))
		}
		if err = os.Remove(path); err != nil {
			return fail(err)
		}
	} else if !os.IsNotExist(err) {
		return fail(err)
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return fail(err)
	}
	if err := os.Chmod(path, 0600); err != nil {
		l.Close()
		return fail(err)
	}
	return l, lock, nil
}

func Dial(path string) (*Client, error) {
	conn, err := net.DialTimeout("unix", path, 2*time.Second)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) {
		return nil, ErrOffline
	}
	if err != nil {
		return nil, err
	}
	return newClient(conn), nil
}

// Open attaches to a live daemon or starts the same executable in its own
// session. No terminal or stdio pipes survive the short startup handshake.
func Open(path, file, listen string) (*Client, error) {
	if c, err := Dial(path); !errors.Is(err, ErrOffline) {
		return c, err
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(exe, "-config", file, "-listen", listen, "daemon")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	// os/exec connects nil standard streams to /dev/null.
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(30 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-tick.C:
			if c, err := Dial(path); !errors.Is(err, ErrOffline) {
				return c, err
			}
		case <-exited:
			// Concurrent invocations may have raced to the lock.
			if c, err := Dial(path); err == nil {
				return c, nil
			}
			return nil, errors.New("后台服务启动失败，请用 daemon 子命令检查")
		case <-deadline.C:
			return nil, errors.New("等待后台服务启动超时")
		}
	}
}
