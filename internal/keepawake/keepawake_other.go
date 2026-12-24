//go:build !windows && !darwin && !linux

package keepawake

type noopDriver struct{}

func newPlatformDriver() platformDriver { return noopDriver{} }
func (noopDriver) Enable() error        { return nil }
func (noopDriver) Disable() error       { return nil }
func (noopDriver) Close() error         { return nil }
