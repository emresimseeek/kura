//go:build !linux

package buildworker

import "errors"

var errLandlockUnsupported = errors.New("landlock is not supported on this platform; set KURA_BUILD_UNCONFINED=true to run builds without filesystem isolation")

func probeLandlock() (int, error) {
	return 0, errLandlockUnsupported
}

// ExecCommand refuses to run builds without Landlock on non-Linux platforms.
func ExecCommand(_ []string) error {
	return errLandlockUnsupported
}
