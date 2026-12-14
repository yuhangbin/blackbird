//go:build !darwin || !cgo

package menubar

import "errors"

func FinderLaunch() bool { return false }
func Run(Options) error  { return errors.New("状态栏需要 macOS 和 cgo") }
