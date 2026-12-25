//go:build !windows

package buildproxy

import "syscall"

const platformSupported = true

func setSocketUmask() func() {
	old := syscall.Umask(0o077)
	return func() { syscall.Umask(old) }
}
