//go:build windows

package runner

const supported = false

func diskSpaceBytes(string) (freeBytes, totalBytes uint64, err error) {
	return 0, 0, nil
}
