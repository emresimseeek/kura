//go:build unix

package program

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"syscall"
)

func fakeLeaderObeysChildIgnores() int {
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM)
	child := exec.Command(os.Args[0])
	child.Env = append(os.Environ(), "KURA_TEST_FAKE_PROGRAM=stubborn-child")
	child.Stdout = os.Stdout
	if err := child.Start(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Println("ready")
	<-sig
	return 0
}

func fakeNormalExitBgChild() int {
	child := exec.Command(os.Args[0])
	child.Env = append(os.Environ(), "KURA_TEST_FAKE_PROGRAM=stubborn-child")
	child.Stdout = os.Stdout
	if err := child.Start(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Println("ready")
	buf := make([]byte, 1)
	_, _ = os.Stdin.Read(buf)
	return 0
}

func fakeSetsidOrphan() int {
	child := exec.Command(os.Args[0])
	child.Env = append(os.Environ(), "KURA_TEST_FAKE_PROGRAM=stubborn-child")
	child.Stdout = os.Stdout
	child.Stderr = os.Stderr
	child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := child.Start(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if pidFile := os.Getenv("KURA_TEST_CHILD_PID"); pidFile != "" {
		_ = os.WriteFile(pidFile, []byte(strconv.Itoa(child.Process.Pid)), 0o600)
	}
	fmt.Println("ready")
	return 0
}

func killPID(pid int) {
	if pid > 0 {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
}

func makeFIFO(path string) error {
	return syscall.Mkfifo(path, 0o600)
}

func releaseFIFO(path string) error {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, _ = f.Write([]byte("x"))
	return f.Close()
}
