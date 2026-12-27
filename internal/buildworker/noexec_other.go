//go:build !linux

package buildworker

func tmpMountedNoexec() bool {
	return false
}
