//go:build windows

package program

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

const platformSupported = true

// platformBaseEnv lists Windows system variables required by native CLIs
// without forwarding secrets, runner tokens, or git tokens.
var platformBaseEnv = []string{
	"USERPROFILE",
	"APPDATA",
	"LOCALAPPDATA",
	"TEMP",
	"TMP",
	"SYSTEMROOT",
	"WINDIR",
	"COMSPEC",
	"PATHEXT",
	"PROGRAMFILES",
	"PROGRAMFILES(X86)",
	"PROGRAMDATA",
	"USERNAME",
	"USERDOMAIN",
	"HOMEDRIVE",
	"HOMEPATH",
	"SYSTEMDRIVE",
	"ALLUSERSPROFILE",
	"PUBLIC",
	"OS",
	"NUMBER_OF_PROCESSORS",
	"PROCESSOR_ARCHITECTURE",
}

type procEntry struct{}

type osProcHandle interface {
	waitLeader(pid int)
	signalGraceful(pid int, walled bool, initPID int)
	killTree(pid int, preDesc []procEntry)
	wait() (int, error)
}

type winProc struct {
	mu      sync.Mutex
	job     windows.Handle
	process windows.Handle
	pid     uint32
	closed  bool
}

func startOSProcess(execName string, execArgs []string, execDir string, execEnv []string, stdinR, stdoutW, stderrW, infoW *os.File) (osProcHandle, int, error) {
	if infoW != nil {
		return nil, 0, errors.New("outer sandbox wall is not supported on Windows")
	}
	resolved, err := exec.LookPath(execName)
	if err != nil {
		return nil, 0, err
	}
	ext := strings.ToLower(filepath.Ext(resolved))
	if ext == ".cmd" || ext == ".bat" {
		return nil, 0, fmt.Errorf("refusing to run batch wrapper %s on Windows; install the native executable with kura runner install", resolved)
	}
	appPtr, err := windows.UTF16PtrFromString(resolved)
	if err != nil {
		return nil, 0, err
	}
	cmdline := windows.ComposeCommandLine(append([]string{resolved}, execArgs...))
	cmdPtr, err := windows.UTF16PtrFromString(cmdline)
	if err != nil {
		return nil, 0, err
	}
	var dirPtr *uint16
	if execDir != "" {
		dirPtr, err = windows.UTF16PtrFromString(execDir)
		if err != nil {
			return nil, 0, err
		}
	}
	envBlock := buildWindowsEnvBlock(execEnv)
	var envPtr *uint16
	if len(envBlock) > 0 {
		envPtr = &envBlock[0]
	}

	job, err := createKillOnCloseJob()
	if err != nil {
		return nil, 0, err
	}

	stdinH := windows.Handle(stdinR.Fd())
	stdoutH := windows.Handle(stdoutW.Fd())
	stderrH := windows.Handle(stderrW.Fd())
	for _, h := range []windows.Handle{stdinH, stdoutH, stderrH} {
		if err := windows.SetHandleInformation(h, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
			_ = windows.CloseHandle(job)
			return nil, 0, fmt.Errorf("set inheritable stdio handle: %w", err)
		}
	}
	attrList, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		_ = windows.CloseHandle(job)
		return nil, 0, fmt.Errorf("allocate process attribute list: %w", err)
	}
	defer attrList.Delete()
	handles := []windows.Handle{stdinH, stdoutH, stderrH}
	if err := attrList.Update(
		windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST,
		unsafe.Pointer(&handles[0]),
		uintptr(len(handles))*unsafe.Sizeof(handles[0]),
	); err != nil {
		_ = windows.CloseHandle(job)
		return nil, 0, fmt.Errorf("update stdio handle list: %w", err)
	}

	var si windows.StartupInfoEx
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Flags = windows.STARTF_USESTDHANDLES
	si.StdInput = stdinH
	si.StdOutput = stdoutH
	si.StdErr = stderrH
	si.ProcThreadAttributeList = attrList.List()

	const creationFlags = windows.CREATE_SUSPENDED |
		windows.CREATE_UNICODE_ENVIRONMENT |
		windows.CREATE_NEW_PROCESS_GROUP |
		windows.CREATE_NO_WINDOW |
		windows.EXTENDED_STARTUPINFO_PRESENT

	var pi windows.ProcessInformation
	if err := windows.CreateProcess(appPtr, cmdPtr, nil, nil, true, creationFlags, envPtr, dirPtr, &si.StartupInfo, &pi); err != nil {
		_ = windows.CloseHandle(job)
		return nil, 0, err
	}

	// Assign to the kill-on-close Job Object BEFORE resuming the main thread so no child can escape.
	if err := windows.AssignProcessToJobObject(job, pi.Process); err != nil {
		_ = windows.TerminateProcess(pi.Process, 1)
		_ = windows.CloseHandle(pi.Thread)
		_ = windows.CloseHandle(pi.Process)
		_ = windows.CloseHandle(job)
		return nil, 0, fmt.Errorf("assign process to job object: %w", err)
	}
	if _, err := windows.ResumeThread(pi.Thread); err != nil {
		_ = windows.TerminateJobObject(job, 1)
		_ = windows.CloseHandle(pi.Thread)
		_ = windows.CloseHandle(pi.Process)
		_ = windows.CloseHandle(job)
		return nil, 0, fmt.Errorf("resume process thread: %w", err)
	}
	_ = windows.CloseHandle(pi.Thread)

	return &winProc{
		job:     job,
		process: pi.Process,
		pid:     pi.ProcessId,
	}, int(pi.ProcessId), nil
}

// createKillOnCloseJob creates an unnamed Job Object whose handle closure kills
// every process assigned to it and all of its descendants. BREAKAWAY_OK is left off
// so child processes cannot escape the job.
func createKillOnCloseJob() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, fmt.Errorf("create job object: %w", err)
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	); err != nil {
		_ = windows.CloseHandle(job)
		return 0, fmt.Errorf("configure kill-on-close job object: %w", err)
	}
	return job, nil
}

// buildWindowsEnvBlock deduplicates keys case-insensitively (last wins), sorts them
// case-insensitively, and encodes a double-NUL-terminated UTF-16 environment block.
func buildWindowsEnvBlock(env []string) []uint16 {
	byKey := make(map[string]string, len(env))
	for _, kv := range env {
		if strings.ContainsRune(kv, 0) {
			continue
		}
		k, _, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			continue
		}
		byKey[strings.ToUpper(k)] = kv
	}
	keys := make([]string, 0, len(byKey))
	for k := range byKey {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []uint16
	for _, k := range keys {
		out = append(out, utf16.Encode([]rune(byKey[k]))...)
		out = append(out, 0)
	}
	out = append(out, 0)
	return out
}

func (w *winProc) waitLeader(_ int) {
	w.mu.Lock()
	h := w.process
	closed := w.closed
	w.mu.Unlock()
	if closed || h == 0 {
		return
	}
	_, _ = windows.WaitForSingleObject(h, windows.INFINITE)
}

func (w *winProc) signalGraceful(_ int, _ bool, _ int) {
	// Stdin is already closed by Process.Stop; if the leader does not exit within
	// the grace window, killTree terminates the entire Job Object.
}

func (w *winProc) killTree(_ int, _ []procEntry) {
	w.mu.Lock()
	job := w.job
	w.job = 0
	w.mu.Unlock()
	if job != 0 {
		_ = windows.TerminateJobObject(job, 1)
		_ = windows.CloseHandle(job)
	}
}

func (w *winProc) wait() (int, error) {
	w.mu.Lock()
	h := w.process
	job := w.job
	w.mu.Unlock()
	if h != 0 {
		_, _ = windows.WaitForSingleObject(h, windows.INFINITE)
	}
	if job != 0 {
		w.killTree(0, nil)
	}
	var code uint32
	var exitErr error
	if h != 0 {
		if err := windows.GetExitCodeProcess(h, &code); err == nil && code != 0 {
			exitErr = fmt.Errorf("exit status %d", code)
		}
	}
	w.mu.Lock()
	if !w.closed && w.process != 0 {
		_ = windows.CloseHandle(w.process)
		w.process = 0
		w.closed = true
	}
	w.mu.Unlock()
	return int(code), exitErr
}

func signalGroup(_ int, _ bool) error {
	return ErrUnsupported
}

func waitLeaderExit(_ int) {}

func captureDescendants(_ int) []procEntry { return nil }

func killTree(_ int, _ []procEntry) {}

func signalWallChildren(_, _ int) bool { return false }
