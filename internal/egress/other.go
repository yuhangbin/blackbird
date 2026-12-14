//go:build !darwin

package egress

import (
	"errors"
	"net"
)

func configure(*net.Dialer) {}
func Refresh() error        { return errors.New("TUN 仅支持 macOS") }
func Reset()                {}
