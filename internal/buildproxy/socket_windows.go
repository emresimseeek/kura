//go:build windows

package buildproxy

const platformSupported = false

func setSocketUmask() func() { return func() {} }
