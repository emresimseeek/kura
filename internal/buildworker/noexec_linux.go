//go:build linux

package buildworker

import "golang.org/x/sys/unix"

func tmpMountedNoexec() bool {
	var st unix.Statfs_t
	if err := unix.Statfs("/tmp", &st); err != nil {
		return false
	}
	return st.Flags&unix.ST_NOEXEC != 0
}
