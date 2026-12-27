package buildworker

import (
	"fmt"
	"strings"
	"sync"
)

const maxNoexecTailBytes = 16 << 10

func (w *Worker) isTmpNoexec() bool {
	if w.tmpNoexecFn != nil {
		return w.tmpNoexecFn()
	}
	return tmpMountedNoexec()
}

func tmpNoexecHint(tmpNoexec bool, exitCode int, output, runTmpDir string) string {
	if !tmpNoexec || exitCode == 0 || runTmpDir == "" {
		return ""
	}
	for _, line := range strings.Split(output, "\n") {
		low := strings.ToLower(line)
		if !strings.Contains(low, "permission denied") || !hasRootTmpPath(low) {
			continue
		}
		isExec := exitCode == 126 ||
			strings.Contains(low, "fork/exec") ||
			strings.Contains(low, "execve") ||
			strings.Contains(low, "cannot execute") ||
			strings.Contains(low, "bad interpreter") ||
			strings.Contains(low, "spawn")
		if isExec {
			return fmt.Sprintf("\nhint: /tmp cannot run programs (noexec) in this build; put executables in %s ($TMPDIR) or the build copy instead\n", runTmpDir)
		}
	}
	return ""
}

func hasRootTmpPath(s string) bool {
	idx := 0
	for {
		pos := strings.Index(s[idx:], "/tmp/")
		if pos < 0 {
			return false
		}
		abs := idx + pos
		if abs == 0 || !isPathPrefixChar(s[abs-1]) {
			return true
		}
		idx = abs + 1
	}
}

func isPathPrefixChar(b byte) bool {
	return (b >= 'a' && b <= 'z') ||
		(b >= 'A' && b <= 'Z') ||
		(b >= '0' && b <= '9') ||
		b == '/' || b == '.' || b == '_' || b == '-' || b == '+' || b == '~' || b == '@'
}

type noexecTail struct {
	mu   sync.Mutex
	data []byte
}

func (t *noexecTail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.data = append(t.data, p...)
	if len(t.data) > maxNoexecTailBytes {
		t.data = t.data[len(t.data)-maxNoexecTailBytes:]
	}
	return len(p), nil
}

func (t *noexecTail) Reset() {
	t.mu.Lock()
	t.data = t.data[:0]
	t.mu.Unlock()
}

func (t *noexecTail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.data)
}
