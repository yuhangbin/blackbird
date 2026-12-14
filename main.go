package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"blackbird/internal/core"
	"blackbird/internal/daemon"
	"blackbird/internal/menubar"
	"blackbird/internal/systemproxy"
	"blackbird/internal/tui"
	tea "charm.land/bubbletea/v2"
)

var version, buildNumber = "dev", "0"

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "blackbird:", err)
		os.Exit(1)
	}
}

func run() error {
	if len(os.Args) == 2 && (os.Args[1] == "--version" || os.Args[1] == "-version") {
		fmt.Printf("Blackbird %s (%s)\n", version, buildNumber)
		return nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	dir = filepath.Join(dir, "blackbird")
	file := flag.String("config", filepath.Join(dir, "settings.json"), "配置文件路径")
	listen := flag.String("listen", core.DefaultListen, "本地 HTTP / HTTPS CONNECT / SOCKS5 回环地址")
	const usage = "用法 blackbird [-config 路径] [-listen 地址] [menubar | status | stop | daemon | restore-proxy | helper install | helper status | helper uninstall]"
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), usage)
		fmt.Fprintln(flag.CommandLine.Output(), "不带子命令时启动或重新打开后台服务的界面。q 返回后台，Q 完全退出。")
		flag.PrintDefaults()
	}
	args := os.Args[1:]
	if menubar.FinderLaunch() && (len(args) == 0 || strings.HasPrefix(args[0], "-psn_")) {
		args = []string{"menubar"}
	}
	if len(args) > 0 && (args[0] == "menubar" || args[0] == "status" || args[0] == "stop" || args[0] == "daemon") {
		args = append(args[1:], args[0])
	}
	if err := flag.CommandLine.Parse(args); err != nil {
		return err
	}
	if flag.Arg(0) == "helper" {
		if flag.NArg() != 2 {
			return errors.New("用法 blackbird helper install | status | uninstall")
		}
		message, e := systemproxy.HelperCommand(flag.Arg(1))
		if e == nil {
			fmt.Println(message)
		}
		return e
	}
	if flag.NArg() > 1 {
		return errors.New(usage)
	}
	if flag.Arg(0) == "restore-proxy" {
		manager := systemproxy.NewClient(dir)
		if err = manager.Recover(); err == nil {
			fmt.Println("系统代理检查完成，无待恢复配置")
		}
		return err
	}

	abs, err := filepath.Abs(*file)
	if err != nil {
		return err
	}
	path, err := daemon.SocketPath(abs)
	if err != nil {
		return err
	}
	switch flag.Arg(0) {
	case "menubar":
		return menubar.Run(menubar.Options{Socket: path, File: abs, Listen: *listen})
	case "daemon":
		ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGHUP, os.Interrupt, syscall.SIGTERM)
		defer cancel()
		service, err := daemon.New(abs, *listen, dir)
		if err != nil {
			return err
		}
		err = service.Serve(ctx, path)
		if errors.Is(err, daemon.ErrRunning) {
			fmt.Println("Blackbird 后台服务已在运行")
			return nil
		}
		return err
	case "status", "stop":
		c, err := daemon.Dial(path)
		if errors.Is(err, daemon.ErrOffline) {
			fmt.Println("Blackbird 后台服务未运行")
			return nil
		}
		if err != nil {
			return err
		}
		defer c.Close()
		if flag.Arg(0) == "stop" {
			return stop(c)
		}
		status, err := c.Inspect()
		if err != nil {
			return err
		}
		printStatus(status)
		return nil
	case "":
		c, err := daemon.Open(path, abs, *listen)
		if err != nil {
			return err
		}
		defer c.Close()
		var explicit string
		flag.Visit(func(f *flag.Flag) {
			if f.Name == "listen" {
				explicit = *listen
			}
		})
		return console(c, explicit)
	default:
		return errors.New(usage)
	}
}

func console(c *daemon.Client, listen string) error {
	initial, err := c.Attach(listen)
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGHUP, os.Interrupt, syscall.SIGTERM)
	defer cancel()
	go func() {
		select {
		case <-c.Done():
			cancel()
		case <-ctx.Done():
		}
	}()
	app := tui.NewConsole(ctx, c, initial)
	_, err = tea.NewProgram(app, tea.WithContext(ctx), tea.WithoutSignalHandler()).Run()
	if ctx.Err() != nil {
		select {
		case <-c.Done():
			fmt.Println("Blackbird 后台服务已断开")
		default:
		}
		return nil
	}
	if err != nil {
		return err
	}
	if app.ShutdownRequested() {
		return stop(c)
	}
	fmt.Println("Blackbird 正在后台运行 · 再次启动可打开界面 · stop 可完全退出")
	return nil
}

func stop(c *daemon.Client) error {
	if err := c.Shutdown(); err != nil {
		return err
	}
	fmt.Println("Blackbird 后台服务已停止")
	return nil
}

func printStatus(st daemon.Status) {
	fmt.Printf("Blackbird 后台运行中 · PID %d\n", st.PID)
	proxy := st.Proxy
	if proxy.Listening {
		fmt.Printf("本地监听  %s · HTTP / SOCKS5 · %s\n", proxy.Address, proxy.Uptime.Truncate(time.Second))
	} else {
		fmt.Printf("本地监听  未启动 · %s\n", st.Listen)
	}
	mode := map[core.ProxyMode]string{core.Global: "全局", core.Rules: "规则", core.DirectMode: "直连"}[st.Mode]
	node := st.Node
	if st.Mode == core.DirectMode {
		node = "无需节点"
	} else if node == "" {
		node = "未选择"
	}
	fmt.Printf("代理模式  %s · %s\n", mode, node)
	if proxy.Listening && st.Mode != core.DirectMode {
		fmt.Println("远端状态 ", proxy.Remote)
	}
	fmt.Println("系统代理 ", st.System.Detail)
	if proxy.TUN != "" {
		fmt.Printf("TUN       %s · TCP + DNS · 已拒绝 UDP %d\n", proxy.TUN, proxy.UDPBlocked)
	} else {
		fmt.Println("TUN       关闭")
	}
	if proxy.TUNError != "" {
		fmt.Println("TUN 错误 ", proxy.TUNError)
	}
	fmt.Printf("活跃连接  %d · PROXY %d · DIRECT %d\n", proxy.Active, proxy.Proxied, proxy.Direct)
	fmt.Printf("累计流量  ↑ %s · ↓ %s\n", tui.Traffic(proxy.Uploaded), tui.Traffic(proxy.Downloaded))
	if proxy.LastError != "" {
		fmt.Println("最近错误 ", proxy.LastError)
	}
	if st.Recovery != "" {
		fmt.Println("代理恢复 ", st.Recovery)
	}
}
