//go:build !darwin || !cgo

package systemproxy

type native struct{}

func (native) read(string) (service, error) { return service{}, ErrUnsupported }
func (native) change(change) error          { return ErrUnsupported }
