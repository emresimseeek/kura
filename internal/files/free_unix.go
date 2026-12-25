//go:build unix

package files

import (
	"os"
	"syscall"
)

// FreeBytes reports the space available to the current user on the store's volume.
func (s *Store) FreeBytes() (uint64, error) {
	free, _, err := freeSpace(s.dir)
	return free, err
}

func freeSpace(dir string) (free, total uint64, err error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return 0, 0, err
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, 0, err
	}
	return uint64(st.Bavail) * uint64(st.Bsize), uint64(st.Blocks) * uint64(st.Bsize), nil
}
