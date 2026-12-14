//go:build darwin && cgo

package menubar

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"blackbird/internal/core"
	"blackbird/internal/daemon"
)

func TestHelperAvailableBeforeDaemon(t *testing.T) {
	menu := present(daemon.Status{}, core.Settings{}, nil, &meter{}, measurements{})
	var actions []string
	for _, item := range menu.Items {
		if item.Title == "辅助服务" {
			for _, child := range item.Children {
				actions = append(actions, child.Action)
			}
		}
	}
	if strings.Join(actions, ",") != "helper-status,helper-install,helper-uninstall" {
		t.Fatal(actions)
	}
}

func TestTerminalCommandArguments(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "Blackbird's app")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"helper", "install"}, {"helper", "uninstall"}, {"-config", "Bob's `date` $(pwd)"}} {
		command := filepath.Join(dir, "launcher.command")
		if err := os.WriteFile(command, []byte(terminalScript(exe, args...)), 0700); err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command(command).CombinedOutput()
		if err != nil || string(out) != strings.Join(args, "\n")+"\n" {
			t.Fatalf("arguments %q: %s, %v", args, out, err)
		}
		if _, err := os.Stat(command); !os.IsNotExist(err) {
			t.Fatal("launcher script not cleaned up")
		}
	}
}
