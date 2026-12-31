//go:build linux

package buildworker

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/unix"
)

const accessDirOnly = uint64(unix.LANDLOCK_ACCESS_FS_READ_DIR |
	unix.LANDLOCK_ACCESS_FS_REMOVE_DIR |
	unix.LANDLOCK_ACCESS_FS_REMOVE_FILE |
	unix.LANDLOCK_ACCESS_FS_MAKE_CHAR |
	unix.LANDLOCK_ACCESS_FS_MAKE_DIR |
	unix.LANDLOCK_ACCESS_FS_MAKE_REG |
	unix.LANDLOCK_ACCESS_FS_MAKE_SOCK |
	unix.LANDLOCK_ACCESS_FS_MAKE_FIFO |
	unix.LANDLOCK_ACCESS_FS_MAKE_BLOCK |
	unix.LANDLOCK_ACCESS_FS_MAKE_SYM |
	unix.LANDLOCK_ACCESS_FS_REFER)

func probeLandlock() (int, error) {
	abi, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if errno != 0 {
		return 0, fmt.Errorf("landlock is not enabled in this kernel (%v); set KURA_BUILD_UNCONFINED=true to run builds without filesystem isolation", errno)
	}
	if int(abi) < 1 {
		return 0, errors.New("landlock is not enabled in this kernel; set KURA_BUILD_UNCONFINED=true to run builds without filesystem isolation")
	}
	return int(abi), nil
}

// ExecCommand applies Landlock filesystem and scope rules for one project and
// replaces itself with the requested command (used by the hidden kura build-exec subcommand).
func ExecCommand(args []string) error {
	fs := flag.NewFlagSet("build-exec", flag.ContinueOnError)
	projDir := fs.String("project-dir", "", "project home directory")
	tmpDir := fs.String("tmp-dir", "", "per-run temp directory")
	buildDir := fs.String("build-dir", "", "isolated build copy directory inside project-dir/builds")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cmdArgs := fs.Args()
	if len(cmdArgs) == 0 {
		return errors.New("missing command to execute")
	}
	if err := checkRealAbsDir(*projDir, "project-dir"); err != nil {
		return err
	}
	if err := checkRealAbsDir(*tmpDir, "tmp-dir"); err != nil {
		return err
	}
	if *buildDir != "" {
		if err := checkRealAbsDir(*buildDir, "build-dir"); err != nil {
			return err
		}
		buildsRoot := filepath.Clean(filepath.Join(*projDir, "builds"))
		cleanBuild := filepath.Clean(*buildDir)
		if filepath.Dir(cleanBuild) != buildsRoot {
			return errors.New("invalid build-dir: must be directly inside project-dir/builds")
		}
	}
	bin, err := exec.LookPath(cmdArgs[0])
	if err != nil {
		return err
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if err := applyLandlock(*projDir, *tmpDir, *buildDir); err != nil {
		return err
	}
	return unix.Exec(bin, cmdArgs, os.Environ())
}

func checkRealAbsDir(p, label string) error {
	if p == "" || !filepath.IsAbs(p) || filepath.Clean(p) != p {
		return fmt.Errorf("invalid %s: must be a clean absolute path", label)
	}
	st, err := os.Lstat(p)
	if err != nil {
		return fmt.Errorf("invalid %s: %w", label, err)
	}
	if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
		return fmt.Errorf("invalid %s: must be a real directory", label)
	}
	return nil
}

func applyLandlock(projDir, tmpDir, buildDir string) error {
	abi, err := probeLandlock()
	if err != nil {
		return err
	}
	handledFS := uint64(unix.LANDLOCK_ACCESS_FS_EXECUTE |
		unix.LANDLOCK_ACCESS_FS_WRITE_FILE |
		unix.LANDLOCK_ACCESS_FS_READ_FILE |
		unix.LANDLOCK_ACCESS_FS_READ_DIR |
		unix.LANDLOCK_ACCESS_FS_REMOVE_DIR |
		unix.LANDLOCK_ACCESS_FS_REMOVE_FILE |
		unix.LANDLOCK_ACCESS_FS_MAKE_CHAR |
		unix.LANDLOCK_ACCESS_FS_MAKE_DIR |
		unix.LANDLOCK_ACCESS_FS_MAKE_REG |
		unix.LANDLOCK_ACCESS_FS_MAKE_SOCK |
		unix.LANDLOCK_ACCESS_FS_MAKE_FIFO |
		unix.LANDLOCK_ACCESS_FS_MAKE_BLOCK |
		unix.LANDLOCK_ACCESS_FS_MAKE_SYM)
	if abi >= 2 {
		handledFS |= unix.LANDLOCK_ACCESS_FS_REFER
	}
	if abi >= 3 {
		handledFS |= unix.LANDLOCK_ACCESS_FS_TRUNCATE
	}
	if abi >= 5 {
		handledFS |= unix.LANDLOCK_ACCESS_FS_IOCTL_DEV
	}

	// Pass only the prefix of landlock_ruleset_attr defined by the running ABI.
	// handledAccessNet stays 0 because tests need localhost and Landlock only filters ports.
	attr := struct {
		handledAccessFS  uint64
		handledAccessNet uint64
		scoped           uint64
	}{
		handledAccessFS: handledFS,
	}
	attrSize := uintptr(8)
	if abi >= 4 {
		attrSize = 16
	}
	if abi >= 6 {
		attrSize = 24
		attr.scoped = unix.LANDLOCK_SCOPE_ABSTRACT_UNIX_SOCKET | unix.LANDLOCK_SCOPE_SIGNAL
	}

	fd, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, uintptr(unsafe.Pointer(&attr)), attrSize, 0)
	if errno != 0 {
		return fmt.Errorf("create landlock ruleset: %w", errno)
	}
	rulesetFD := int(fd)
	closed := false
	defer func() {
		if !closed {
			_ = unix.Close(rulesetFD)
		}
	}()

	readExec := uint64(unix.LANDLOCK_ACCESS_FS_EXECUTE | unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_READ_DIR)
	for _, p := range []string{"/usr", "/bin", "/sbin", "/lib", "/lib32", "/lib64", "/libx32", "/etc", "/opt"} {
		if err := addLandlockPathRule(rulesetFD, p, readExec, handledFS, true, false); err != nil {
			return err
		}
	}

	readOnly := uint64(unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_READ_DIR)
	for _, p := range []string{"/proc", "/sys"} {
		if err := addLandlockPathRule(rulesetFD, p, readOnly, handledFS, true, false); err != nil {
			return err
		}
	}

	if err := addLandlockPathRule(rulesetFD, "/dev", unix.LANDLOCK_ACCESS_FS_READ_DIR, handledFS, true, false); err != nil {
		return err
	}
	devRW := uint64(unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_WRITE_FILE | unix.LANDLOCK_ACCESS_FS_TRUNCATE | unix.LANDLOCK_ACCESS_FS_IOCTL_DEV)
	for _, p := range []string{"/dev/null", "/dev/zero", "/dev/full", "/dev/random", "/dev/urandom", "/dev/tty", "/dev/ptmx"} {
		if err := addLandlockPathRule(rulesetFD, p, devRW, handledFS, true, false); err != nil {
			return err
		}
	}
	if err := addLandlockPathRule(rulesetFD, "/dev/pts", devRW|unix.LANDLOCK_ACCESS_FS_READ_DIR, handledFS, true, false); err != nil {
		return err
	}
	// Browsers and Python multiprocessing use POSIX shared memory under /dev/shm.
	shmRW := handledFS &^ (unix.LANDLOCK_ACCESS_FS_EXECUTE | unix.LANDLOCK_ACCESS_FS_MAKE_CHAR | unix.LANDLOCK_ACCESS_FS_MAKE_BLOCK | unix.LANDLOCK_ACCESS_FS_IOCTL_DEV)
	if err := addLandlockPathRule(rulesetFD, "/dev/shm", shmRW, handledFS, true, false); err != nil {
		return err
	}

	rw := handledFS &^ (unix.LANDLOCK_ACCESS_FS_MAKE_CHAR | unix.LANDLOCK_ACCESS_FS_MAKE_BLOCK | unix.LANDLOCK_ACCESS_FS_IOCTL_DEV)
	if buildDir != "" {
		// Isolate review builds from sibling build copies and sibling run temp dirs
		// while preserving access to the project's shared caches and tools.
		if err := addLandlockPathRule(rulesetFD, buildDir, rw, handledFS, false, true); err != nil {
			return err
		}
		if err := addLandlockPathRule(rulesetFD, tmpDir, rw, handledFS, false, true); err != nil {
			return err
		}
		entries, err := os.ReadDir(projDir)
		if err != nil {
			return fmt.Errorf("read %s for landlock: %w", projDir, err)
		}
		for _, e := range entries {
			name := e.Name()
			if name == "builds" || name == "tmp" || e.Type()&os.ModeSymlink != 0 {
				continue
			}
			if err := addLandlockEntryRule(rulesetFD, filepath.Join(projDir, name), rw, handledFS); err != nil {
				return err
			}
		}
	} else {
		if err := addLandlockPathRule(rulesetFD, projDir, rw, handledFS, false, true); err != nil {
			return err
		}
		if tmpDir != projDir {
			if err := addLandlockPathRule(rulesetFD, tmpDir, rw, handledFS, false, true); err != nil {
				return err
			}
		}
	}
	// Never widen access to /tmp if the build volume itself sits under /tmp.
	if !isSameOrParent("/tmp", projDir) && !isSameOrParent("/tmp", tmpDir) {
		if err := addLandlockPathRule(rulesetFD, "/tmp", rw, handledFS, true, false); err != nil {
			return err
		}
	}

	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("prctl PR_SET_NO_NEW_PRIVS: %w", err)
	}
	if _, _, errno := unix.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF, uintptr(rulesetFD), 0, 0); errno != 0 {
		return fmt.Errorf("landlock restrict self: %w", errno)
	}
	_ = unix.Close(rulesetFD)
	closed = true
	return nil
}

func addLandlockPathRule(rulesetFD int, p string, access, handledFS uint64, optional, noFollow bool) error {
	flags := unix.O_PATH | unix.O_CLOEXEC
	if noFollow {
		flags |= unix.O_NOFOLLOW
	}
	fd, err := unix.Open(p, flags, 0)
	if err != nil {
		if optional && (errors.Is(err, unix.ENOENT) || errors.Is(err, unix.ENOTDIR)) {
			return nil
		}
		return fmt.Errorf("open %s for landlock: %w", p, err)
	}
	defer unix.Close(fd)

	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return fmt.Errorf("fstat %s for landlock: %w", p, err)
	}
	if noFollow && st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return fmt.Errorf("invalid %s: must be a real directory", p)
	}
	mask := access & handledFS
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		mask &^= accessDirOnly
	}
	if mask == 0 {
		return nil
	}
	rule := unix.LandlockPathBeneathAttr{
		Allowed_access: mask,
		Parent_fd:      int32(fd),
	}
	if _, _, errno := unix.Syscall6(
		unix.SYS_LANDLOCK_ADD_RULE,
		uintptr(rulesetFD),
		uintptr(unix.LANDLOCK_RULE_PATH_BENEATH),
		uintptr(unsafe.Pointer(&rule)),
		0, 0, 0,
	); errno != 0 {
		return fmt.Errorf("landlock add rule %s: %w", p, errno)
	}
	return nil
}

func addLandlockEntryRule(rulesetFD int, p string, access, handledFS uint64) error {
	fd, err := unix.Open(p, unix.O_PATH|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		if errors.Is(err, unix.ENOENT) || errors.Is(err, unix.ENOTDIR) || errors.Is(err, unix.ELOOP) {
			return nil
		}
		return fmt.Errorf("open %s for landlock: %w", p, err)
	}
	defer unix.Close(fd)

	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return fmt.Errorf("fstat %s for landlock: %w", p, err)
	}
	mask := access & handledFS
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		mask &^= accessDirOnly
	}
	if mask == 0 {
		return nil
	}
	rule := unix.LandlockPathBeneathAttr{
		Allowed_access: mask,
		Parent_fd:      int32(fd),
	}
	if _, _, errno := unix.Syscall6(
		unix.SYS_LANDLOCK_ADD_RULE,
		uintptr(rulesetFD),
		uintptr(unix.LANDLOCK_RULE_PATH_BENEATH),
		uintptr(unsafe.Pointer(&rule)),
		0, 0, 0,
	); errno != 0 {
		return fmt.Errorf("landlock add rule %s: %w", p, errno)
	}
	return nil
}

func isSameOrParent(parent, child string) bool {
	rp, err := filepath.EvalSymlinks(parent)
	if err != nil {
		rp = filepath.Clean(parent)
	}
	rc, err := filepath.EvalSymlinks(child)
	if err != nil {
		rc = filepath.Clean(child)
	}
	if rp == "/" {
		return true
	}
	return rc == rp || strings.HasPrefix(rc, rp+"/")
}
