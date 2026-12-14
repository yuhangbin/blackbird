// Package utun is the privileged, Darwin-specific part of the TUN backend.
// It accepts no paths, addresses, interface names or commands from the client.
package utun

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const control = 2 // SYSPROTO_CONTROL
const ifName = 2  // UTUN_OPT_IFNAME

func Open() (*os.File, error) {
	fd, err := unix.Socket(unix.AF_SYSTEM, unix.SOCK_DGRAM, control)
	if err != nil {
		return nil, fmt.Errorf("打开 utun 控制套接字: %w", err)
	}
	unix.CloseOnExec(fd)
	fail := func(e error) (*os.File, error) { unix.Close(fd); return nil, e }
	var ctl unix.CtlInfo
	copy(ctl.Name[:], "com.apple.net.utun_control")
	if err := unix.IoctlCtlInfo(fd, &ctl); err != nil {
		return fail(err)
	}
	if err := unix.Connect(fd, &unix.SockaddrCtl{ID: ctl.Id}); err != nil {
		return fail(fmt.Errorf("创建 utun: %w", err))
	}
	name, err := unix.GetsockoptString(fd, control, ifName)
	if err != nil {
		return fail(err)
	}
	if !strings.HasPrefix(name, "utun") {
		return fail(fmt.Errorf("无效的 utun 接口"))
	}
	return os.NewFile(uintptr(fd), name), nil
}

// Routes point only at this freshly allocated interface. Darwin removes
// interface routes when the last socket reference goes away, including on
// process death. Do not replace the existing default or edit persistent DNS.
func Activate(file *os.File) error {
	name := file.Name()
	ctx, cancel := context.WithTimeout(context.Background(), 7*time.Second)
	defer cancel()
	for _, args := range [][]string{
		{"/sbin/ifconfig", name, "inet", "198.18.0.1", "198.18.0.2", "netmask", "255.255.255.252", "mtu", "1500", "up"},
		{"/sbin/ifconfig", name, "inet6", "fd7a:bb1d:7e01::1", "prefixlen", "126", "alias"},
		{"/sbin/route", "-n", "add", "-inet", "-net", "0.0.0.0/1", "-interface", name},
		{"/sbin/route", "-n", "add", "-inet", "-net", "128.0.0.0/1", "-interface", name},
		{"/sbin/route", "-n", "add", "-inet6", "-net", "::/1", "-interface", name},
		{"/sbin/route", "-n", "add", "-inet6", "-net", "8000::/1", "-interface", name},
	} {
		cmd := exec.CommandContext(ctx, args[0], args[1:]...)
		cmd.Env = []string{"LC_ALL=C", "PATH=/usr/bin:/bin:/usr/sbin:/sbin"}
		out, err := cmd.CombinedOutput()
		if err != nil || strings.Contains(string(out), "File exists") {
			return fmt.Errorf("配置 %s 失败 (%v) · %s · 请检查其他 VPN", name, err, strings.TrimSpace(string(out)))
		}
	}
	return nil
}
