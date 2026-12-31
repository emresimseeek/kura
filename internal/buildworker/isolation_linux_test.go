//go:build linux

package buildworker

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/buildproto"
	"golang.org/x/sys/unix"
)

func testMainExtra(args []string) bool {
	if len(args) < 1 {
		return false
	}
	switch args[0] {
	case "test-dial":
		if len(args) != 2 {
			os.Exit(2)
		}
		conn, err := net.Dial("unix", args[1])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		defer conn.Close()
		writeErr := buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgList})
		var resp buildproto.WorkerMsg
		if err := buildproto.ReadFrame(conn, &resp); err != nil {
			if writeErr != nil {
				fmt.Fprintf(os.Stderr, "write failed: %v; read failed: %v\n", writeErr, err)
			} else {
				fmt.Fprintln(os.Stderr, err)
			}
			os.Exit(1)
		}
		fmt.Printf("%s:%s\n", resp.Type, resp.Error)
		os.Exit(0)
	case "test-daemon":
		// Args: test-daemon <ready-fifo>
		if len(args) != 2 {
			os.Exit(2)
		}
		if _, err := unix.Setsid(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		f, err := os.OpenFile(args[1], os.O_WRONLY, 0)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		_, _ = fmt.Fprintf(f, "%d\n", os.Getpid())
		_ = f.Close()
		_ = os.Stdin.Close()
		_ = os.Stdout.Close()
		_ = os.Stderr.Close()
		select {}
	case "test-wait-fifo":
		// Args: test-wait-fifo <release-fifo>
		if len(args) != 2 {
			os.Exit(2)
		}
		data, err := os.ReadFile(args[1])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Print(string(data))
		os.Exit(0)
	case "test-exit-now":
		os.Exit(0)
	case "test-spawn-zombies":
		// Args: test-spawn-zombies <count> <pids-fifo>
		// Starts <count> children, waits without reaping until each is a zombie,
		// writes their PIDs, and exits so the subreaper inherits them as zombies.
		if len(args) != 3 {
			os.Exit(2)
		}
		n, err := strconv.Atoi(args[1])
		if err != nil || n <= 0 {
			fmt.Fprintln(os.Stderr, "bad count")
			os.Exit(2)
		}
		exe, err := os.Executable()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		pids := make([]int, 0, n)
		for range n {
			cmd := exec.Command(exe, "test-exit-now")
			if err := cmd.Start(); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			waitLeaderExit(cmd.Process.Pid)
			pids = append(pids, cmd.Process.Pid)
		}
		f, err := os.OpenFile(args[2], os.O_WRONLY, 0)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		for _, pid := range pids {
			_, _ = fmt.Fprintf(f, "%d\n", pid)
		}
		_ = f.Close()
		os.Exit(0)
	case "test-spawn-orphan":
		// Args: test-spawn-orphan <pid-fifo> <child-exit-fifo>
		// Starts a child waiting on <child-exit-fifo>, writes its PID, and exits
		// immediately so the subreaper inherits the living child.
		if len(args) != 3 {
			os.Exit(2)
		}
		exe, err := os.Executable()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		cmd := exec.Command(exe, "test-wait-fifo", args[2])
		if err := cmd.Start(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		f, err := os.OpenFile(args[1], os.O_WRONLY, 0)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		_, _ = fmt.Fprintf(f, "%d\n", cmd.Process.Pid)
		_ = f.Close()
		os.Exit(0)
	}
	return false
}

func makeOutsideTmpWorkDir(t *testing.T) string {
	t.Helper()
	// Keep the build volume outside /tmp so Landlock's /tmp grant never covers projects/.
	d, err := os.MkdirTemp("/var/tmp", "kura-bw-test-*")
	if err != nil {
		if tmp := os.TempDir(); !isSameOrParent("/tmp", tmp) {
			d, err = os.MkdirTemp(tmp, "kura-bw-test-*")
		}
	}
	if err != nil {
		t.Fatalf("create work dir outside /tmp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(d) })
	return d
}

func runWorkerBuild(t *testing.T, sock string, msg buildproto.WorkerMsg) (buildproto.WorkerMsg, string) {
	t.Helper()
	conn := dialWorker(t, sock)
	defer conn.Close()
	if err := buildproto.WriteFrame(conn, msg); err != nil {
		t.Fatalf("send run: %v", err)
	}
	if err := buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgRunStart, ID: msg.ID}); err != nil {
		t.Fatalf("send run_start: %v", err)
	}
	var out strings.Builder
	for {
		var m buildproto.WorkerMsg
		if err := buildproto.ReadFrame(conn, &m); err != nil {
			t.Fatalf("read frame: %v", err)
		}
		switch m.Type {
		case buildproto.MsgOutput:
			out.Write(m.Data)
		case buildproto.MsgDone, buildproto.MsgError:
			return m, out.String()
		}
	}
}

func readPIDFromFIFO(t *testing.T, fifoPath string) int {
	t.Helper()
	f, err := os.Open(fifoPath)
	if err != nil {
		t.Fatalf("open fifo %s: %v", fifoPath, err)
	}
	defer f.Close()
	line, err := bufio.NewReader(f).ReadString('\n')
	if err != nil {
		t.Fatalf("read fifo %s: %v", fifoPath, err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || pid <= 0 {
		t.Fatalf("bad pid %q from %s: %v", line, fifoPath, err)
	}
	return pid
}

func requireLandlock(t *testing.T) {
	t.Helper()
	if abi, err := probeLandlock(); err != nil {
		t.Fatalf("landlock unavailable in test container: %v", err)
	} else {
		t.Logf("landlock ABI %d", abi)
	}
}

func TestLandlockProjectIsolationAndSocketPeerCred(t *testing.T) {
	requireLandlock(t)
	base := makeOutsideTmpWorkDir(t)
	workDir := filepath.Join(base, "work")
	sockDir := filepath.Join(base, "sock")
	if err := os.MkdirAll(sockDir, 0o700); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(sockDir, "b.sock")
	ready := make(chan struct{})
	w, err := New(Options{
		Dir:          workDir,
		Socket:       sock,
		DiskInterval: time.Hour,
		Ready:        ready,
		Statfs:       func(string) (uint64, uint64, error) { return 20 << 30, 50 << 30, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("worker exited before ready: %v", err)
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// Copy test binary into /tmp only if exec helper wouldn't be readable; on Linux
	// go test binaries live under /tmp which Landlock allows when workDir is outside /tmp.
	if !strings.HasPrefix(exe, "/tmp/") {
		tmpExe := filepath.Join(t.TempDir(), "bw-test")
		data, err := os.ReadFile(exe)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(tmpExe, data, 0o755); err != nil {
			t.Fatal(err)
		}
		exe = tmpExe
	}

	// Project A creates a build copy, cache entry, and mise shim.
	respA, outA := runWorkerBuild(t, sock, buildproto.WorkerMsg{
		Type:       buildproto.MsgRun,
		Protocol:   buildproto.ProtocolVersion,
		ID:         "run-a",
		ProjectID:  "proj-a",
		WorkKey:    "KUR-1",
		Command:    `echo top-secret > secret.txt && mkdir -p "$GOCACHE" "$HOME/.local/share/mise/shims" && echo ok > "$GOCACHE/item" && echo shim > "$HOME/.local/share/mise/shims/tool"`,
		TimeoutSec: 30,
		FullSync:   true,
	})
	if respA.Type != buildproto.MsgDone || respA.ExitCode != 0 {
		t.Fatalf("run-a failed: %+v out=%q", respA, outA)
	}

	projA := filepath.Join(workDir, "projects", "proj-a")
	projB := filepath.Join(workDir, "projects", "proj-b")
	if !pathExists(filepath.Join(projA, "builds", "KUR-1", "secret.txt")) {
		t.Fatal("expected project A secret.txt to exist")
	}

	// Verify build_setup also runs under Landlock.
	setupResp, setupOut := runWorkerBuild(t, sock, buildproto.WorkerMsg{
		Type:       buildproto.MsgRun,
		Protocol:   buildproto.ProtocolVersion,
		ID:         "run-b-setup",
		ProjectID:  "proj-b",
		WorkKey:    "KUR-1",
		SetupCmd:   fmt.Sprintf(`! cat %q/builds/KUR-1/secret.txt && ! ls %q`, projA, workDir),
		Command:    `echo setup-ok`,
		TimeoutSec: 30,
		FullSync:   true,
	})
	if setupResp.Type != buildproto.MsgDone || setupResp.ExitCode != 0 || !strings.Contains(setupOut, "setup-ok") {
		t.Fatalf("build_setup isolation failed: %+v out=%q", setupResp, setupOut)
	}

	// Project B tries every forbidden path and the worker socket, plus normal build work.
	script := fmt.Sprintf(`
set -e
! cat %[1]q/builds/KUR-1/secret.txt 2>/dev/null
! (echo bad > %[1]q/.cache/go-build/poison) 2>/dev/null
! (echo bad > %[1]q/.local/share/mise/shims/poison) 2>/dev/null
! ls %[2]q 2>/dev/null
! ls %[2]q/projects 2>/dev/null
! ls %[3]q 2>/dev/null
sock_res=$(%[4]q test-dial %[5]q 2>&1 || true)
case "$sock_res" in
  error:*forbidden*|*"permission denied"*|*"operation not permitted"*) ;;
  *) echo "SOCKET_ALLOWED:$sock_res"; exit 1 ;;
esac
# Normal build operations inside project B and system paths must work.
test "$HOME" = %[6]q
mkdir -p sub1 sub2 "$GOCACHE"
echo hello > sub1/f.txt
truncate -s 2 sub1/f.txt
mv sub1/f.txt sub2/f.txt
echo cache > "$GOCACHE/ok"
echo tmp > "$TMPDIR/ok"
echo null > /dev/null
head -c 4 /dev/zero > /dev/null
cat /proc/self/stat > /dev/null
if [ -d /dev/shm ]; then
  echo shm > /dev/shm/kura-ll-test-$$
  test "$(cat /dev/shm/kura-ll-test-$$)" = shm
  rm /dev/shm/kura-ll-test-$$
fi
echo all-isolated
`, projA, workDir, sockDir, exe, sock, projB)

	respB, outB := runWorkerBuild(t, sock, buildproto.WorkerMsg{
		Type:       buildproto.MsgRun,
		Protocol:   buildproto.ProtocolVersion,
		ID:         "run-b",
		ProjectID:  "proj-b",
		WorkKey:    "KUR-1",
		Command:    script,
		TimeoutSec: 30,
		FullSync:   true,
	})
	if respB.Type != buildproto.MsgDone || respB.ExitCode != 0 || !strings.Contains(outB, "all-isolated") {
		t.Fatalf("run-b isolation check failed: %+v out=%q", respB, outB)
	}
	// Verify project A's files were not touched.
	if pathExists(filepath.Join(projA, ".cache", "go-build", "poison")) || pathExists(filepath.Join(projA, ".local", "share", "mise", "shims", "poison")) {
		t.Fatal("project B modified project A cache or tools")
	}

	// Verify localhost TCP works (network stays open for tests).
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	accepted := make(chan struct{}, 1)
	go func() {
		c, err := ln.Accept()
		if err == nil {
			_ = c.Close()
			accepted <- struct{}{}
		}
	}()
	// Connect from inside the sandbox using Go's stdlib via exec? Test binary's test-dial only speaks unix,
	// so verify TCP via shell /dev/tcp only if bash exists, else python3.
	if _, err := exec.LookPath("python3"); err == nil {
		host, port, _ := net.SplitHostPort(ln.Addr().String())
		netResp, netOut := runWorkerBuild(t, sock, buildproto.WorkerMsg{
			Type:       buildproto.MsgRun,
			Protocol:   buildproto.ProtocolVersion,
			ID:         "run-b-net",
			ProjectID:  "proj-b",
			WorkKey:    "KUR-1",
			Command:    fmt.Sprintf(`python3 -c 'import socket; s=socket.create_connection((%q,%s)); s.close(); print("tcp-ok")'`, host, port),
			TimeoutSec: 30,
			FullSync:   true,
		})
		if netResp.Type != buildproto.MsgDone || netResp.ExitCode != 0 || !strings.Contains(netOut, "tcp-ok") {
			t.Fatalf("localhost TCP failed: %+v out=%q", netResp, netOut)
		}
		<-accepted
	}

	cancel()
	<-done
}

func TestLandlockIsolateCopyBlocksSiblingBuildAndTemp(t *testing.T) {
	requireLandlock(t)
	base := makeOutsideTmpWorkDir(t)
	workDir := filepath.Join(base, "work")
	sock := shortSockPath(t)
	ready := make(chan struct{})
	w, err := New(Options{
		Dir:          workDir,
		Socket:       sock,
		DiskInterval: time.Hour,
		Ready:        ready,
		Statfs:       func(string) (uint64, uint64, error) { return 20 << 30, 50 << 30, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("worker exited before ready: %v", err)
	}

	// Author creates a build copy and shared cache file.
	respA, outA := runWorkerBuild(t, sock, buildproto.WorkerMsg{
		Type:       buildproto.MsgRun,
		Protocol:   buildproto.ProtocolVersion,
		ID:         "author-run",
		ProjectID:  "proj-a",
		WorkKey:    "KUR-1",
		Command:    `echo author-secret > secret.txt && mkdir -p "$GOCACHE" && echo shared > "$GOCACHE/item"`,
		TimeoutSec: 30,
		FullSync:   true,
	})
	if respA.Type != buildproto.MsgDone || respA.ExitCode != 0 {
		t.Fatalf("author-run failed: %+v out=%q", respA, outA)
	}
	projA := filepath.Join(workDir, "projects", "proj-a")
	otherTmpDir := filepath.Join(projA, "tmp", "run-other")
	if err := os.MkdirAll(otherTmpDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(otherTmpDir, "other.txt"), []byte("other-tmp"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Isolated review build can use its own copy, its own tmpdir, and shared caches,
	// cannot read/write the author's copy or sibling tmpdir, and sends no sync-back frames.
	conn := dialWorker(t, sock)
	defer conn.Close()
	if err := buildproto.WriteFrame(conn, buildproto.WorkerMsg{
		Type:        buildproto.MsgRun,
		Protocol:    buildproto.ProtocolVersion,
		ID:          "review-run",
		ProjectID:   "proj-a",
		WorkKey:     "KUR-1-review",
		Command:     fmt.Sprintf(`echo rev > rev.txt && echo tmp > "$TMPDIR/t.txt" && cat "$GOCACHE/item" && (cat ../KUR-1/secret.txt && echo BAD_READ_AUTHOR || true) && (echo evil > ../KUR-1/pwn.txt && echo BAD_WRITE_AUTHOR || true) && (ls .. && echo BAD_LIST_BUILDS || true) && (cat %q && echo BAD_READ_TMP || true)`, filepath.Join(otherTmpDir, "other.txt")),
		TimeoutSec:  30,
		FullSync:    true,
		IsolateCopy: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgRunStart, ID: "review-run"}); err != nil {
		t.Fatal(err)
	}
	var (
		revOut  strings.Builder
		sawSync bool
		revDone buildproto.WorkerMsg
	)
	for {
		var m buildproto.WorkerMsg
		if err := buildproto.ReadFrame(conn, &m); err != nil {
			t.Fatalf("read review-run: %v", err)
		}
		if m.Type == buildproto.MsgOutput {
			revOut.Write(m.Data)
		}
		if m.Type == buildproto.MsgSyncStart || m.Type == buildproto.MsgFileStart {
			sawSync = true
		}
		if m.Type == buildproto.MsgDone || m.Type == buildproto.MsgError {
			revDone = m
			break
		}
	}
	outStr := revOut.String()
	if revDone.Type != buildproto.MsgDone || revDone.ExitCode != 0 {
		t.Fatalf("review-run failed: %+v out=%q", revDone, outStr)
	}
	if !strings.Contains(outStr, "shared") {
		t.Fatalf("expected shared cache readable in isolated review build, got %q", outStr)
	}
	for _, forbid := range []string{"author-secret", "BAD_READ_AUTHOR", "BAD_WRITE_AUTHOR", "BAD_LIST_BUILDS", "other-tmp", "BAD_READ_TMP"} {
		if strings.Contains(outStr, forbid) {
			t.Fatalf("isolated review build leaked or escaped (%s): %q", forbid, outStr)
		}
	}
	if sawSync {
		t.Fatal("expected isolated review build to skip sync-back frames")
	}
	if pathExists(filepath.Join(projA, "builds", "KUR-1", "pwn.txt")) {
		t.Fatal("review build wrote into author build copy")
	}

	cancel()
	<-done
}

func TestSocketPeerCredRefusesDescendant(t *testing.T) {
	base := makeOutsideTmpWorkDir(t)
	sock := filepath.Join(base, "b.sock")
	ready := make(chan struct{})
	w, err := New(Options{
		Dir:          filepath.Join(base, "work"),
		Socket:       sock,
		DiskInterval: time.Hour,
		Unconfined:   true,
		Ready:        ready,
		Statfs:       func(string) (uint64, uint64, error) { return 20 << 30, 50 << 30, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()
	<-ready

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	resp, out := runWorkerBuild(t, sock, buildproto.WorkerMsg{
		Type:       buildproto.MsgRun,
		Protocol:   buildproto.ProtocolVersion,
		ID:         "peer-check",
		ProjectID:  "proj-a",
		WorkKey:    "KUR-1",
		Command:    fmt.Sprintf(`%q test-dial %q`, exe, sock),
		TimeoutSec: 30,
		FullSync:   true,
	})
	if resp.Type != buildproto.MsgDone || resp.ExitCode != 0 || strings.TrimSpace(out) != "error:forbidden peer" {
		t.Fatalf("expected SO_PEERCRED refusal, got resp=%+v out=%q", resp, out)
	}
	cancel()
	<-done
}

func TestSetsidChildKilledWhileOtherRunSurvives(t *testing.T) {
	requireLandlock(t)
	base := makeOutsideTmpWorkDir(t)
	workDir := filepath.Join(base, "work")
	sock := filepath.Join(base, "b.sock")
	ready := make(chan struct{})
	w, err := New(Options{
		Dir:          workDir,
		Socket:       sock,
		DiskInterval: time.Hour,
		Ready:        ready,
		Statfs:       func(string) (uint64, uint64, error) { return 20 << 30, 50 << 30, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()
	<-ready

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(exe, "/tmp/") {
		tmpExe := filepath.Join(t.TempDir(), "bw-test")
		data, err := os.ReadFile(exe)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(tmpExe, data, 0o755); err != nil {
			t.Fatal(err)
		}
		exe = tmpExe
	}

	// Keep FIFOs outside builds/KUR-1 so FullSync pruning does not remove them.
	projA := filepath.Join(workDir, "projects", "proj-a")
	projB := filepath.Join(workDir, "projects", "proj-b")
	fifosA := filepath.Join(projA, "fifos")
	fifosB := filepath.Join(projB, "fifos")
	for _, p := range []string{fifosA, fifosB} {
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	fifoA := filepath.Join(fifosA, "ready.fifo")
	relA := filepath.Join(fifosA, "release.fifo")
	fifoB := filepath.Join(fifosB, "ready.fifo")
	relB := filepath.Join(fifosB, "release.fifo")
	for _, fp := range []string{fifoA, relA, fifoB, relB} {
		if err := unix.Mkfifo(fp, 0o600); err != nil {
			t.Fatalf("mkfifo %s: %v", fp, err)
		}
	}

	releaseRun := func(relPath string) {
		rf, err := os.OpenFile(relPath, os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = rf.WriteString("go\n")
		_ = rf.Close()
	}

	// Start Run B (stays open waiting on release.fifo after spawning its own setsid daemon).
	bDone := make(chan buildproto.WorkerMsg, 1)
	bOutCh := make(chan string, 1)
	go func() {
		resp, out := runWorkerBuild(t, sock, buildproto.WorkerMsg{
			Type:       buildproto.MsgRun,
			Protocol:   buildproto.ProtocolVersion,
			ID:         "run-b",
			ProjectID:  "proj-b",
			WorkKey:    "KUR-1",
			Command:    fmt.Sprintf(`%q test-daemon %q & exec %q test-wait-fifo %q`, exe, fifoB, exe, relB),
			TimeoutSec: 30,
			FullSync:   true,
		})
		bDone <- resp
		bOutCh <- out
	}()
	pidB := readPIDFromFIFO(t, fifoB)

	// Start Run A: spawns its own setsid daemon and waits on relA until test confirms daemon PID.
	aDone := make(chan buildproto.WorkerMsg, 1)
	aOutCh := make(chan string, 1)
	go func() {
		resp, out := runWorkerBuild(t, sock, buildproto.WorkerMsg{
			Type:       buildproto.MsgRun,
			Protocol:   buildproto.ProtocolVersion,
			ID:         "run-a",
			ProjectID:  "proj-a",
			WorkKey:    "KUR-1",
			Command:    fmt.Sprintf(`%q test-daemon %q & exec %q test-wait-fifo %q`, exe, fifoA, exe, relA),
			TimeoutSec: 30,
			FullSync:   true,
		})
		aDone <- resp
		aOutCh <- out
	}()
	pidA := readPIDFromFIFO(t, fifoA)
	if err := unix.Kill(pidA, 0); err != nil {
		t.Fatalf("expected run-a setsid child %d alive before end, got %v", pidA, err)
	}
	releaseRun(relA)

	respA := <-aDone
	outA := <-aOutCh
	if respA.Type != buildproto.MsgDone || respA.ExitCode != 0 {
		t.Fatalf("run-a failed: %+v out=%q", respA, outA)
	}

	// Run A's setsid child must already be killed and reaped when Run A returns.
	if err := unix.Kill(pidA, 0); !errors.Is(err, unix.ESRCH) {
		t.Fatalf("expected run-a setsid child %d gone (ESRCH), got %v", pidA, err)
	}
	// Run B's setsid child must still be running untouched.
	if err := unix.Kill(pidB, 0); err != nil {
		t.Fatalf("expected run-b setsid child %d still alive, got %v", pidB, err)
	}

	// Release Run B and confirm its setsid child is killed and reaped when Run B ends.
	releaseRun(relB)

	respB := <-bDone
	outB := <-bOutCh
	if respB.Type != buildproto.MsgDone || respB.ExitCode != 0 || !strings.Contains(outB, "go") {
		t.Fatalf("run-b failed: %+v out=%q", respB, outB)
	}
	if err := unix.Kill(pidB, 0); !errors.Is(err, unix.ESRCH) {
		t.Fatalf("expected run-b setsid child %d gone (ESRCH), got %v", pidB, err)
	}

	// Also verify canceling a run kills its setsid child.
	fifoC := filepath.Join(fifosA, "ready-c.fifo")
	relC := filepath.Join(fifosA, "release-c.fifo")
	for _, fp := range []string{fifoC, relC} {
		if err := unix.Mkfifo(fp, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	connC := dialWorker(t, sock)
	defer connC.Close()
	_ = buildproto.WriteFrame(connC, buildproto.WorkerMsg{
		Type:       buildproto.MsgRun,
		Protocol:   buildproto.ProtocolVersion,
		ID:         "run-c",
		ProjectID:  "proj-a",
		WorkKey:    "KUR-1",
		Command:    fmt.Sprintf(`%q test-daemon %q & exec %q test-wait-fifo %q`, exe, fifoC, exe, relC),
		TimeoutSec: 30,
		FullSync:   true,
	})
	_ = buildproto.WriteFrame(connC, buildproto.WorkerMsg{Type: buildproto.MsgRunStart, ID: "run-c"})
	pidC := readPIDFromFIFO(t, fifoC)
	_ = buildproto.WriteFrame(connC, buildproto.WorkerMsg{Type: buildproto.MsgCancel, ID: "run-c"})
	var respC buildproto.WorkerMsg
	for {
		if err := buildproto.ReadFrame(connC, &respC); err != nil {
			t.Fatalf("read run-c: %v", err)
		}
		if respC.Type == buildproto.MsgDone || respC.Type == buildproto.MsgError {
			break
		}
	}
	if respC.Type != buildproto.MsgDone || !respC.Canceled {
		t.Fatalf("expected run-c canceled, got %+v", respC)
	}
	if err := unix.Kill(pidC, 0); !errors.Is(err, unix.ESRCH) {
		t.Fatalf("expected canceled run-c setsid child %d gone (ESRCH), got %v", pidC, err)
	}

	cancel()
	<-done
}

func TestReparentedZombiesReapedDuringRun(t *testing.T) {
	base := t.TempDir()
	workDir := filepath.Join(base, "work")
	sock := shortSockPath(t)
	ready := make(chan struct{})
	var reapedMu sync.Mutex
	reaped := map[int]bool{}
	reapedCh := make(chan struct{}, 1)
	w, err := New(Options{
		Dir:          workDir,
		Socket:       sock,
		DiskInterval: time.Hour,
		Unconfined:   true,
		Ready:        ready,
		Statfs:       func(string) (uint64, uint64, error) { return 20 << 30, 50 << 30, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	w.onZombieReaped = func(pid int) {
		reapedMu.Lock()
		reaped[pid] = true
		reapedMu.Unlock()
		select {
		case reapedCh <- struct{}{}:
		default:
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()
	<-ready

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	fifoDir := filepath.Join(base, "fifos")
	if err := os.MkdirAll(fifoDir, 0o700); err != nil {
		t.Fatal(err)
	}
	mkFIFO := func(name string) string {
		p := filepath.Join(fifoDir, name)
		if err := unix.Mkfifo(p, 0o600); err != nil {
			t.Fatalf("mkfifo %s: %v", p, err)
		}
		return p
	}
	fifoA := mkFIFO("daemon-a.fifo")
	relA := mkFIFO("rel-a.fifo")
	fifoB := mkFIFO("daemon-b.fifo")
	relB := mkFIFO("rel-b.fifo")
	pidsZ := mkFIFO("zombies.fifo")
	pidO := mkFIFO("orphan.fifo")
	parentDoneO := mkFIFO("orphan-parent-done.fifo")
	goO := mkFIFO("orphan-go.fifo")

	writeFIFO := func(p, body string) {
		t.Helper()
		f, err := os.OpenFile(p, os.O_WRONLY, 0)
		if err != nil {
			t.Fatalf("open fifo %s: %v", p, err)
		}
		_, _ = f.WriteString(body)
		_ = f.Close()
	}
	readAllPIDs := func(p string, want int) []int {
		t.Helper()
		f, err := os.Open(p)
		if err != nil {
			t.Fatalf("open fifo %s: %v", p, err)
		}
		defer f.Close()
		var pids []int
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			pid, err := strconv.Atoi(strings.TrimSpace(sc.Text()))
			if err != nil || pid <= 0 {
				t.Fatalf("bad pid %q from %s: %v", sc.Text(), p, err)
			}
			pids = append(pids, pid)
		}
		if err := sc.Err(); err != nil {
			t.Fatalf("scan %s: %v", p, err)
		}
		if len(pids) != want {
			t.Fatalf("got %d pids from %s, want %d", len(pids), p, want)
		}
		return pids
	}

	bDone := make(chan buildproto.WorkerMsg, 1)
	go func() {
		resp, _ := runWorkerBuild(t, sock, buildproto.WorkerMsg{
			Type:       buildproto.MsgRun,
			Protocol:   buildproto.ProtocolVersion,
			ID:         "run-b",
			ProjectID:  "proj-b",
			WorkKey:    "KUR-1",
			Command:    fmt.Sprintf(`%q test-daemon %q & %q test-wait-fifo %q; exit 23`, exe, fifoB, exe, relB),
			TimeoutSec: 30,
			FullSync:   true,
		})
		bDone <- resp
	}()
	daemonB := readPIDFromFIFO(t, fifoB)

	aDone := make(chan buildproto.WorkerMsg, 1)
	go func() {
		resp, _ := runWorkerBuild(t, sock, buildproto.WorkerMsg{
			Type:      buildproto.MsgRun,
			Protocol:  buildproto.ProtocolVersion,
			ID:        "run-a",
			ProjectID: "proj-a",
			WorkKey:   "KUR-1",
			Command: fmt.Sprintf(`%q test-daemon %q & %q test-spawn-zombies 3 %q && %q test-spawn-orphan %q %q && echo done > %q && %q test-wait-fifo %q; exit 17`,
				exe, fifoA, exe, pidsZ, exe, pidO, goO, parentDoneO, exe, relA),
			TimeoutSec: 30,
			FullSync:   true,
		})
		aDone <- resp
	}()
	daemonA := readPIDFromFIFO(t, fifoA)
	zombiePIDs := readAllPIDs(pidsZ, 3)
	orphanPID := readPIDFromFIFO(t, pidO)
	// Waiting for parent-done guarantees test-spawn-orphan has exited so orphanPID
	// is already reparented to the worker while still alive.
	if _, err := os.ReadFile(parentDoneO); err != nil {
		t.Fatalf("read %s: %v", parentDoneO, err)
	}
	if err := unix.Kill(orphanPID, 0); err != nil {
		t.Fatalf("expected living reparented orphan %d alive, got %v", orphanPID, err)
	}
	writeFIFO(goO, "exit\n")

	wantReaped := append(zombiePIDs, orphanPID)
	waitCtx, waitCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer waitCancel()
	for {
		allDone := true
		reapedMu.Lock()
		for _, pid := range wantReaped {
			if !reaped[pid] {
				allDone = false
				break
			}
		}
		reapedMu.Unlock()
		if allDone {
			break
		}
		select {
		case <-reapedCh:
		case <-waitCtx.Done():
			reapedMu.Lock()
			got := make(map[int]bool, len(reaped))
			for k, v := range reaped {
				got[k] = v
			}
			reapedMu.Unlock()
			t.Fatalf("timed out waiting for reparented zombies %v to be reaped while build runs (saw %v)", wantReaped, got)
		}
	}

	// Both builds must still be running, all ended grandchildren must be gone,
	// and both living daemons must remain untouched.
	select {
	case resp := <-aDone:
		t.Fatalf("run-a ended before release: %+v", resp)
	default:
	}
	select {
	case resp := <-bDone:
		t.Fatalf("run-b ended before release: %+v", resp)
	default:
	}
	for _, pid := range wantReaped {
		if err := unix.Kill(pid, 0); !errors.Is(err, unix.ESRCH) {
			t.Fatalf("expected reparented grandchild %d gone (ESRCH) while build runs, got %v", pid, err)
		}
	}
	if err := unix.Kill(daemonA, 0); err != nil {
		t.Fatalf("expected run-a daemon %d still alive, got %v", daemonA, err)
	}
	if err := unix.Kill(daemonB, 0); err != nil {
		t.Fatalf("expected run-b daemon %d still alive, got %v", daemonB, err)
	}

	writeFIFO(relA, "go\n")
	respA := <-aDone
	if respA.Type != buildproto.MsgDone || respA.ExitCode != 17 {
		t.Fatalf("expected run-a done with exit code 17, got %+v", respA)
	}
	if err := unix.Kill(daemonA, 0); !errors.Is(err, unix.ESRCH) {
		t.Fatalf("expected run-a daemon %d gone (ESRCH) after exit, got %v", daemonA, err)
	}
	if err := unix.Kill(daemonB, 0); err != nil {
		t.Fatalf("expected run-b daemon %d still alive after run-a exited, got %v", daemonB, err)
	}

	writeFIFO(relB, "go\n")
	respB := <-bDone
	if respB.Type != buildproto.MsgDone || respB.ExitCode != 23 {
		t.Fatalf("expected run-b done with exit code 23, got %+v", respB)
	}
	if err := unix.Kill(daemonB, 0); !errors.Is(err, unix.ESRCH) {
		t.Fatalf("expected run-b daemon %d gone (ESRCH) after exit, got %v", daemonB, err)
	}

	cancel()
	<-done
}
