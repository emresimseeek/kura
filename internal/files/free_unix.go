//go:build unix

package files

import (
	"os"
	"syscall"
)

// FreeBytes reports the space available to the current user on the store's volume.
func (s *Store) FreeBytes() (uint64, error) {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return 0, err
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(s.dir, &st); err != nil {
		return 0, err
	}
	return uint64(st.Bavail) * uint64(st.Bsize), nil
}
