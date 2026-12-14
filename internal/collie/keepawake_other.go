//go:build !windows && !linux

package collie

type noopKeepAwake struct{}

func newPlatformKeepAwake() keepAwakeBackend { return noopKeepAwake{} }
func (noopKeepAwake) Acquire() error         { return nil }
func (noopKeepAwake) Release()               {}
