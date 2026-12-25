//go:build windows

package runner

import (
	"fmt"
	"path/filepath"

	"golang.org/x/sys/windows"
)

const supported = true

func diskSpaceBytes(path string) (freeBytes, totalBytes uint64, err error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return 0, 0, err
	}
	p, err := windows.UTF16PtrFromString(abs)
	if err != nil {
		return 0, 0, err
	}
	var freeAvail, total, totalFree uint64
	if err := windows.GetDiskFreeSpaceEx(p, &freeAvail, &total, &totalFree); err != nil {
		return 0, 0, fmt.Errorf("disk free space for %s: %w", abs, err)
	}
	return freeAvail, total, nil
}
