//go:build !darwin && !linux

package systemproxy

import "os"

func lock(*os.File) error { return ErrUnsupported }
