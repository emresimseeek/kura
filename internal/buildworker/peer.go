package buildworker

import (
	"bytes"
	"errors"
	"strconv"
)

const maxPeerWalkDepth = 128

// parseProcStatPPid extracts state and parent PID from /proc/<pid>/stat.
// The comm field may contain spaces and parentheses, so we scan from the last ')'.
func parseProcStatPPid(raw []byte) (state byte, ppid int, err error) {
	idx := bytes.LastIndexByte(raw, ')')
	if idx < 0 || idx+2 >= len(raw) {
		return 0, 0, errors.New("malformed proc stat")
	}
	fields := bytes.Fields(raw[idx+2:])
	if len(fields) < 2 || len(fields[0]) == 0 {
		return 0, 0, errors.New("malformed proc stat fields")
	}
	ppid, err = strconv.Atoi(string(fields[1]))
	if err != nil {
		return 0, 0, err
	}
	return fields[0][0], ppid, nil
}

// peerAllowed accepts peers from another PID namespace (pid 0), the worker itself
// (in-process tests), and processes that do not descend from the worker.
// Unreadable ancestors fail closed so a exiting build child cannot slip through.
func peerAllowed(peerPID, selfPID int, readPPid func(pid int) (int, error)) bool {
	if peerPID == 0 || peerPID == selfPID {
		return true
	}
	if peerPID < 0 {
		return false
	}
	cur := peerPID
	seen := map[int]bool{}
	for range maxPeerWalkDepth {
		if seen[cur] {
			return false
		}
		seen[cur] = true
		ppid, err := readPPid(cur)
		if err != nil {
			return false
		}
		if ppid == selfPID {
			return false
		}
		if ppid <= 1 {
			return true
		}
		cur = ppid
	}
	return false
}
