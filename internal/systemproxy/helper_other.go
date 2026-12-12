//go:build !darwin || !cgo

package systemproxy

func platformState() helperState     { return unbundled }
func platformRegister(bool) error    { return ErrUnsupported }
func platformOpenSettings()          {}
func platformConnect() (link, error) { return nil, ErrUnsupported }
