//go:build windows

package program

import (
	"bufio"
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

func waitWindowsPIDGone(pid uint32, timeout time.Duration) bool {
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, pid)
	if err != nil {
		return true
	}
	defer windows.CloseHandle(h)
	ms := uint32(timeout / time.Millisecond)
	event, _ := windows.WaitForSingleObject(h, ms)
	return event == windows.WAIT_OBJECT_0
}

func TestWindowsJobObjectKillsTreeOnStop(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child.pid")
	psScript := filepath.Join(dir, "tree.ps1")
	body := `$p = Start-Process -FilePath "powershell.exe" -ArgumentList "-NoProfile","-Command","Start-Sleep -Seconds 120" -WindowStyle Hidden -PassThru
Set-Content -Path $args[0] -Value $p.Id
Write-Output "ready"
Start-Sleep -Seconds 120
`
	if err := os.WriteFile(psScript, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := StartProcess(context.Background(), "powershell.exe", []string{"-NoProfile", "-ExecutionPolicy", "Bypass", "-File", psScript, pidFile}, dir, baseEnv(nil))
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
		t.Fatalf("read child pid: %v", err)
	}
	childPID, err := strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 32)
	if err != nil {
		p.Stop(0)
		_ = p.Wait()
		t.Fatalf("parse child pid %q: %v", string(raw), err)
	}

	p.Stop(0)
	_ = p.Wait()
	if !waitWindowsPIDGone(uint32(childPID), 5*time.Second) {
		t.Fatalf("grandchild PID %d survived Stop", childPID)
	}
}

func TestWindowsJobObjectKillOnClose(t *testing.T) {
	job, err := createKillOnCloseJob()
	if err != nil {
		t.Fatalf("createKillOnCloseJob: %v", err)
	}
	app, err := windows.UTF16PtrFromString(`C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`)
	if err != nil {
		_ = windows.CloseHandle(job)
		t.Fatal(err)
	}
	cmdStr := windows.ComposeCommandLine([]string{
		`C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`,
		"-NoProfile", "-Command", "Start-Sleep -Seconds 120",
	})
	cmdPtr, err := windows.UTF16PtrFromString(cmdStr)
	if err != nil {
		_ = windows.CloseHandle(job)
		t.Fatal(err)
	}
	var si windows.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi windows.ProcessInformation
	if err := windows.CreateProcess(app, cmdPtr, nil, nil, false, windows.CREATE_SUSPENDED|windows.CREATE_NO_WINDOW, nil, nil, &si, &pi); err != nil {
		_ = windows.CloseHandle(job)
		t.Fatalf("CreateProcess: %v", err)
	}
	defer windows.CloseHandle(pi.Process)
	if err := windows.AssignProcessToJobObject(job, pi.Process); err != nil {
		_ = windows.TerminateProcess(pi.Process, 1)
		_ = windows.CloseHandle(pi.Thread)
		_ = windows.CloseHandle(job)
		t.Fatalf("AssignProcessToJobObject: %v", err)
	}
	if _, err := windows.ResumeThread(pi.Thread); err != nil {
		_ = windows.CloseHandle(pi.Thread)
		_ = windows.CloseHandle(job)
		t.Fatalf("ResumeThread: %v", err)
	}
	_ = windows.CloseHandle(pi.Thread)

	// Closing the job handle alone must terminate the child process.
	if err := windows.CloseHandle(job); err != nil {
		t.Fatalf("CloseHandle(job): %v", err)
	}
	if !waitWindowsPIDGone(pi.ProcessId, 5*time.Second) {
		_ = windows.TerminateProcess(pi.Process, 1)
		t.Fatalf("process %d survived job handle close", pi.ProcessId)
	}
}

func TestWindowsBuildEnvBlockCaseInsensitiveSort(t *testing.T) {
	block := buildWindowsEnvBlock([]string{
		"Path=C:\\old",
		"ZEBRA=1",
		"path=C:\\new",
		"alpha=ok",
	})
	if len(block) < 2 || block[len(block)-1] != 0 || block[len(block)-2] != 0 {
		t.Fatalf("missing double-NUL terminator: %v", block)
	}
	parts := strings.Split(strings.TrimSuffix(string(utf16.Decode(block)), "\x00\x00"), "\x00")
	want := []string{"alpha=ok", "path=C:\\new", "ZEBRA=1"}
	if len(parts) != len(want) {
		t.Fatalf("got %v want %v", parts, want)
	}
	for i := range want {
		if parts[i] != want[i] {
			t.Fatalf("entry %d: got %q want %q", i, parts[i], want[i])
		}
	}
}
