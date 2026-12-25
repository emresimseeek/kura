//go:build darwin

package program

import (
	"bufio"
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestDarwinStopKillsSetsidChildInTree(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "setsid.pid")
	script := filepath.Join(dir, "run.sh")
	body := `#!/bin/sh
/usr/bin/perl -MPOSIX -e 'my $pid = fork(); if ($pid == 0) { POSIX::setsid(); close(STDIN); close(STDOUT); close(STDERR); exec("sleep", "120"); } open(my $fh, ">", $ARGV[0]); print $fh "$pid\n"; close($fh); $|=1; print "ready\n"; sleep 120;' "$1"
`
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	p, err := StartProcess(context.Background(), script, []string{pidFile}, dir, baseEnv(nil))
	if err != nil {
		t.Fatalf("StartProcess: %v", err)
	}
	line, err := bufio.NewReader(p.Stdout).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "ready" {
		p.Stop(0)
		_ = p.Wait()
		t.Fatalf("expected ready, got %q err=%v stderr=%s", line, err, p.Stderr.String())
	}
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		p.Stop(0)
		_ = p.Wait()
		t.Fatalf("read setsid pid: %v", err)
	}
	child, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		p.Stop(0)
		_ = p.Wait()
		t.Fatalf("parse setsid pid %q: %v", string(raw), err)
	}
	t.Cleanup(func() { _ = syscall.Kill(child, syscall.SIGKILL) })

	// Watch child exit via kqueue before Stop so zombie reaping latency cannot flake kill(0).
	childExited := make(chan struct{})
	go func() {
		waitLeaderExit(child)
		close(childExited)
	}()

	p.Stop(200 * time.Millisecond)
	_ = p.Wait()
	select {
	case <-childExited:
	case <-t.Context().Done():
		t.Fatalf("expected setsid child %d to exit on Stop", child)
	}
}
