//go:build unix

package store

import (
	"crypto/tls"
	"net"
	"syscall"
)

// waiting reports whether something can be read from an idle connection. The
// server sends nothing unasked, except when it ends the connection.
func waiting(c net.Conn) bool {
	if t, ok := c.(*tls.Conn); ok {
		c = t.NetConn()
	}
	s, ok := c.(syscall.Conn)
	if !ok {
		return true
	}
	raw, err := s.SyscallConn()
	if err != nil {
		return true
	}
	found := true
	// Not raw.Read, which waits for a read that the driver left behind.
	err = raw.Control(func(fd uintptr) {
		_, _, err := syscall.Recvfrom(int(fd), make([]byte, 1), syscall.MSG_PEEK)
		found = err != syscall.EAGAIN && err != syscall.EINTR
	})
	return err != nil || found
}
