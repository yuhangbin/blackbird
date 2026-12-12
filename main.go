package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"blackbird/internal/core"
	"blackbird/internal/georules"
	"blackbird/internal/systemproxy"
	"blackbird/internal/tui"
	tea "charm.land/bubbletea/v2"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "blackbird:", err)
		os.Exit(1)
	}
}
func run() (err error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	dir = filepath.Join(dir, "blackbird")
	file := flag.String("config", filepath.Join(dir, "settings.json"), "配置文件路径")
	listen := flag.String("listen", core.DefaultListen, "本地 HTTP / HTTPS CONNECT / SOCKS5 回环地址")
	flag.Parse()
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
	manager := systemproxy.NewClient(dir)
	if flag.NArg() != 0 {
		if flag.NArg() != 1 || flag.Arg(0) != "restore-proxy" {
			return errors.New("用法 blackbird [-config 路径] [-listen 地址] [restore-proxy | helper install | helper status | helper uninstall]")
		}
		if err = manager.Recover(); err == nil {
			fmt.Println("系统代理检查完成，无待恢复配置")
		}
		return err
	}
	recoveryErr := manager.Recover()
	settings, err := core.Load(*file)
	if err != nil {
		return errors.Join(err, recoveryErr)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGHUP)
	lists := georules.Open(filepath.Join(filepath.Dir(*file), "rules"))
	session := core.NewConnectionSession(lists)
	defer func() {
		cancel()
		if restoreErr := manager.Close(); restoreErr != nil {
			err = errors.Join(err, fmt.Errorf("请运行 blackbird restore-proxy 重试 · %w", restoreErr))
		}
		session.Stop()
	}()
	app := tui.New(ctx, settings, session, *file, *listen)
	app.SetSystemProxy(manager, recoveryErr)
	_, err = tea.NewProgram(app, tea.WithContext(ctx)).Run()
	return err
}
