//go:build windows

package runner

const supported = false

func diskFreeBytes(string) (uint64, error) {
	return 0, nil
}
