//go:build linux

package buildworker

import (
	"net"
	"os"

	"golang.org/x/sys/unix"
)

func allowPeer(conn net.Conn) bool {
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return false
	}
	rc, err := uc.SyscallConn()
	if err != nil {
		return false
	}
	var ucred *unix.Ucred
	var optErr error
	if err := rc.Control(func(fd uintptr) {
		ucred, optErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil || optErr != nil || ucred == nil {
		return false
	}
	return peerAllowed(int(ucred.Pid), os.Getpid(), func(pid int) (int, error) {
		_, ppid, err := readProcStat(pid)
		return ppid, err
	})
}
