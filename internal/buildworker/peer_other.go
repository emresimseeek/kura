//go:build !linux

package buildworker

import "net"

func allowPeer(_ net.Conn) bool {
	return true
}
