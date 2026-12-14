//go:build !darwin || !cgo

package systemproxy

import "os"

func platformPrepare() (*os.File, error)                     { return nil, ErrUnsupported }
func platformActivate(*os.File) error                        { return ErrUnsupported }
func PrepareTunnel() (*os.File, func() error, func(), error) { return nil, nil, nil, ErrUnsupported }
