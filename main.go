package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"blackbird/internal/core"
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
	settings, err := core.Load(*file)
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGHUP)
	session := new(core.ConnectionSession)
	defer func() {
		cancel()
		session.Stop()
	}()
	app := tui.New(ctx, settings, session, *file, *listen)
	_, err = tea.NewProgram(app, tea.WithContext(ctx)).Run()
	return err
}
