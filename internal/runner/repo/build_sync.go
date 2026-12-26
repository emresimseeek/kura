package repo

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/emresimseeek/kura/internal/buildproto"
)

// TreeEntry describes one file or symlink in a runner worktree snapshot.
type TreeEntry struct {
	Mode string
	OID  string
}

func (m *Manager) snapshotIndexPath(repoName, worktreeKey string) (string, error) {
	dir := filepath.Join(m.SyncDir, "snap-idx")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if st, err := os.Lstat(dir); err != nil {
		return "", err
	} else if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
		return "", fmt.Errorf("%w: snap-idx is not a real directory", ErrTamperedWorktree)
	}
	sum := sha256.Sum256([]byte(repoName + "\x00" + worktreeKey))
	p := filepath.Join(dir, hex.EncodeToString(sum[:])+".idx")
	if st, err := os.Lstat(p); err == nil && st.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("%w: snapshot index is a symlink", ErrTamperedWorktree)
	}
	return p, nil
}

// RemoveSnapshotIndex deletes the cached snapshot index and any stale index lock
// for (repoName, worktreeKey).
func (m *Manager) RemoveSnapshotIndex(repoName, worktreeKey string) {
	if repoName == "" || worktreeKey == "" {
		return
	}
	if ValidateRepoName(repoName) == nil {
		unlock := m.lockRepo(repoName)
		defer unlock()
	}
	m.removeSnapshotIndex(repoName, worktreeKey)
}

func (m *Manager) removeSnapshotIndex(repoName, worktreeKey string) {
	if repoName == "" || worktreeKey == "" {
		return
	}
	sum := sha256.Sum256([]byte(repoName + "\x00" + worktreeKey))
	base := filepath.Join(m.SyncDir, "snap-idx", hex.EncodeToString(sum[:])+".idx")
	_ = os.Remove(base)
	_ = os.Remove(base + ".lock")
}

func removeStaleSnapshotIndexLock(idxFile string) error {
	lockPath := idxFile + ".lock"
	st, err := os.Lstat(lockPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: snapshot index lock is a symlink", ErrTamperedWorktree)
	}
	if err := os.Remove(lockPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// SnapshotWorktree stages non-ignored files from worktreeKey using the runner's
// bare repository and a persistent per-worktree index, never touching worktree/.git.
func (m *Manager) SnapshotWorktree(ctx context.Context, repoName, worktreeKey string) (string, map[string]TreeEntry, error) {
	if err := ValidateRepoName(repoName); err != nil {
		return "", nil, err
	}
	wtPath, err := m.WorktreePath(worktreeKey)
	if err != nil {
		return "", nil, err
	}
	if wtRoot, err := m.openWorktreeRoot(worktreeKey); err != nil {
		return "", nil, err
	} else {
		_ = wtRoot.Close()
	}
	unlock := m.lockRepo(repoName)
	defer unlock()

	repoPath, err := m.repoPath(repoName)
	if err != nil {
		return "", nil, err
	}
	if err := m.checkNoSymlinkChain(m.ReposDir, repoPath); err != nil {
		return "", nil, err
	}
	if err := m.sanitizeBareRepo(repoPath); err != nil {
		return "", nil, err
	}
	idxFile, err := m.snapshotIndexPath(repoName, worktreeKey)
	if err != nil {
		return "", nil, err
	}
	// Because repo-op is held across processes, any leftover .lock file is stale.
	if err := removeStaleSnapshotIndexLock(idxFile); err != nil {
		return "", nil, err
	}

	opts := gitOpts{
		gitDir:    repoPath,
		workTree:  wtPath,
		indexFile: idxFile,
		dir:       wtPath,
		emptyHome: m.emptyHome,
	}
	stage := func() (string, error) {
		// Drop entries that became ignored since the last snapshot while keeping
		// unchanged stat-cached entries intact.
		if _, err := os.Lstat(idxFile); err == nil {
			ignRaw, _, code, ignErr := m.gitRunBytes(ctx, opts, "ls-files", "-c", "-i", "--exclude-standard", "-z")
			if ignErr == nil && code == 0 && len(ignRaw) > 0 {
				rmOpts := opts
				rmOpts.stdin = string(ignRaw)
				if _, _, err := m.gitRun(ctx, rmOpts, "update-index", "--force-remove", "-z", "--stdin"); err != nil {
					return "", err
				}
			}
		}
		if _, _, err := m.gitRun(ctx, opts, "add", "--all", "--", "."); err != nil {
			return "", err
		}
		treeOut, _, err := m.gitRun(ctx, opts, "write-tree")
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(treeOut), nil
	}

	treeOID, err := stage()
	if err != nil {
		// Retry once from a clean index in case a previous run left it corrupt or locked.
		_ = os.Remove(idxFile)
		if rmErr := removeStaleSnapshotIndexLock(idxFile); rmErr != nil {
			return "", nil, rmErr
		}
		treeOID, err = stage()
		if err != nil {
			return "", nil, err
		}
	}
	if !isHexOID(treeOID) {
		return "", nil, errors.New("unexpected snapshot tree id")
	}
	raw, err := m.readTreeEntries(ctx, repoPath, treeOID)
	if err != nil {
		return "", nil, err
	}
	out := make(map[string]TreeEntry, len(raw))
	for rel, ent := range raw {
		if !isSafeRelTreePath(rel) || !buildproto.IsSafeRelPath(rel) {
			continue
		}
		if ent.mode != "100644" && ent.mode != "100755" && ent.mode != "120000" {
			continue
		}
		out[rel] = TreeEntry{Mode: ent.mode, OID: ent.oid}
	}
	return treeOID, out, nil
}

// BlobReader streams blobs from one persistent `git cat-file --batch` process.
type BlobReader struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Reader
	stderr bytes.Buffer
	closed bool
}

// OpenBlobReader starts a single `git cat-file --batch` process for repoName.
func (m *Manager) OpenBlobReader(ctx context.Context, repoName string) (*BlobReader, error) {
	if err := ValidateRepoName(repoName); err != nil {
		return nil, err
	}
	repoPath, err := m.repoPath(repoName)
	if err != nil {
		return nil, err
	}
	if err := m.checkNoSymlinkChain(m.ReposDir, repoPath); err != nil {
		return nil, err
	}
	if err := m.sanitizeBareRepo(repoPath); err != nil {
		return nil, err
	}
	gitBin := m.gitPath
	if gitBin == "" {
		gitBin = "git"
	}
	cmd := exec.CommandContext(ctx, gitBin, "--git-dir="+repoPath, "cat-file", "--batch")
	configureProc(cmd)
	cmd.Env = buildGitEnv(gitOpts{gitDir: repoPath, emptyHome: m.emptyHome})
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stdin.Close()
		return nil, err
	}
	br := &BlobReader{
		cmd:    cmd,
		stdin:  stdin,
		stdout: bufio.NewReaderSize(stdout, 64<<10),
	}
	cmd.Stderr = &br.stderr
	if err := cmd.Start(); err != nil {
		stdin.Close()
		stdout.Close()
		return nil, err
	}
	return br, nil
}

// Read reads one blob by object ID, enforcing maxBytes before allocating.
func (b *BlobReader) Read(oid string, maxBytes int64) ([]byte, error) {
	if b == nil || b.closed {
		return nil, errors.New("blob reader is closed")
	}
	if !isHexOID(oid) {
		return nil, errors.New("invalid blob oid")
	}
	if _, err := io.WriteString(b.stdin, oid+"\n"); err != nil {
		return nil, err
	}
	hdr, err := b.stdout.ReadString('\n')
	if err != nil {
		return nil, fmt.Errorf("git cat-file --batch: %w: %s", err, strings.TrimSpace(b.stderr.String()))
	}
	fields := strings.Fields(hdr)
	if len(fields) == 2 && fields[1] == "missing" {
		return nil, fmt.Errorf("blob %s not found", oid)
	}
	if len(fields) != 3 {
		return nil, fmt.Errorf("unexpected cat-file header: %q", strings.TrimSpace(hdr))
	}
	if fields[1] != "blob" {
		return nil, fmt.Errorf("object %s is %s, not blob", oid, fields[1])
	}
	size, err := strconv.ParseInt(fields[2], 10, 64)
	if err != nil || size < 0 || size > maxBytes {
		return nil, fmt.Errorf("blob %s exceeds size limit (%d bytes)", oid, maxBytes)
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(b.stdout, data); err != nil {
		return nil, err
	}
	if nl, err := b.stdout.ReadByte(); err != nil || nl != '\n' {
		return nil, errors.New("malformed cat-file batch record")
	}
	return data, nil
}

// Close closes stdin and waits for the `git cat-file --batch` process to exit.
func (b *BlobReader) Close() error {
	if b == nil || b.closed {
		return nil
	}
	b.closed = true
	_ = b.stdin.Close()
	return b.cmd.Wait()
}

// ReadBlob reads one blob object from the runner's bare repository with a single
// `git cat-file --batch` process and a hard size cap.
func (m *Manager) ReadBlob(ctx context.Context, repoName, oid string, maxBytes int64) ([]byte, error) {
	br, err := m.OpenBlobReader(ctx, repoName)
	if err != nil {
		return nil, err
	}
	data, readErr := br.Read(oid, maxBytes)
	closeErr := br.Close()
	if readErr != nil {
		return nil, readErr
	}
	if closeErr != nil {
		return nil, closeErr
	}
	return data, nil
}

// HashBlob computes the git blob object ID for data using repoName's object format.
func (m *Manager) HashBlob(repoName string, data []byte) (string, error) {
	repoPath, err := m.repoPath(repoName)
	if err != nil {
		return "", err
	}
	objFmt := detectObjectFormat(filepath.Join(repoPath, "config"))
	hdr := fmt.Sprintf("blob %d\x00", len(data))
	if objFmt == "sha256" {
		h := sha256.New()
		h.Write([]byte(hdr))
		h.Write(data)
		return hex.EncodeToString(h.Sum(nil)), nil
	}
	h := sha1.New()
	h.Write([]byte(hdr))
	h.Write(data)
	return hex.EncodeToString(h.Sum(nil)), nil
}

// CheckIgnored uses git check-ignore against the runner's bare repository and
// the worktree's .gitignore to decide which paths must not be synced back.
func (m *Manager) CheckIgnored(ctx context.Context, repoName, worktreeKey string, paths []string) (map[string]bool, error) {
	ignored := make(map[string]bool)
	if len(paths) == 0 {
		return ignored, nil
	}
	if err := ValidateRepoName(repoName); err != nil {
		return nil, err
	}
	wtPath, err := m.WorktreePath(worktreeKey)
	if err != nil {
		return nil, err
	}
	if wtRoot, err := m.openWorktreeRoot(worktreeKey); err != nil {
		return nil, err
	} else {
		_ = wtRoot.Close()
	}
	unlock := m.lockRepo(repoName)
	defer unlock()
	repoPath, err := m.repoPath(repoName)
	if err != nil {
		return nil, err
	}
	if err := m.checkNoSymlinkChain(m.ReposDir, repoPath); err != nil {
		return nil, err
	}
	if err := m.sanitizeBareRepo(repoPath); err != nil {
		return nil, err
	}
	var stdin strings.Builder
	for _, p := range paths {
		if !buildproto.IsSafeRelPath(p) {
			ignored[p] = true
			continue
		}
		stdin.WriteString(p)
		stdin.WriteByte(0)
	}
	raw, _, code, err := m.gitRunBytes(ctx, gitOpts{
		gitDir:    repoPath,
		workTree:  wtPath,
		dir:       wtPath,
		stdin:     stdin.String(),
		emptyHome: m.emptyHome,
	}, "check-ignore", "--no-index", "-z", "--stdin")
	// git check-ignore exits 0 when matches exist, 1 when none match.
	if err != nil && code != 0 && code != 1 {
		return nil, err
	}
	for _, rec := range bytes.Split(raw, []byte{0}) {
		if len(rec) > 0 {
			ignored[string(rec)] = true
		}
	}
	return ignored, nil
}

// WriteBuildFile applies one regular file or safe relative symlink coming back
// from the build worker into worktreeKey through os.Root, treating the input as hostile.
func (m *Manager) WriteBuildFile(worktreeKey string, ent buildproto.FileEntry, data []byte) error {
	if !isSafeRelTreePath(ent.Path) || !buildproto.IsSafeRelPath(ent.Path) {
		return fmt.Errorf("unsafe path %q from build worker", ent.Path)
	}
	wtRoot, err := m.openWorktreeRoot(worktreeKey)
	if err != nil {
		return err
	}
	defer wtRoot.Close()
	if err := ensureNoSymlinkParentsRoot(wtRoot, ent.Path); err != nil {
		return err
	}
	if err := ensureDirNoSymlinkRoot(wtRoot, path.Dir(ent.Path)); err != nil {
		return err
	}
	if ent.Mode == "120000" {
		if err := buildproto.ValidateSymlinkTarget(ent.Path, ent.Target); err != nil {
			return err
		}
		if st, err := wtRoot.Lstat(ent.Path); err == nil && st.Mode()&os.ModeSymlink == 0 && st.IsDir() {
			if err := removeTreeNoFollow(wtRoot, ent.Path); err != nil {
				return err
			}
		} else if err := removeInRoot(wtRoot, ent.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if testBeforeRootWrite != nil {
			testBeforeRootWrite(ent.Path)
		}
		return wtRoot.Symlink(ent.Target, ent.Path)
	}
	if ent.Mode != "100644" && ent.Mode != "100755" {
		return fmt.Errorf("unsupported file mode %q", ent.Mode)
	}
	if int64(len(data)) > buildproto.MaxSyncOutFileBytes {
		return fmt.Errorf("file %q exceeds size cap", ent.Path)
	}
	mode := os.FileMode(0o644)
	if ent.Mode == "100755" {
		mode = 0o755
	}
	if st, err := wtRoot.Lstat(ent.Path); err == nil && st.Mode()&os.ModeSymlink == 0 && st.IsDir() {
		if err := removeTreeNoFollow(wtRoot, ent.Path); err != nil {
			return err
		}
	}
	return writeFileAtomicInRoot(wtRoot, ent.Path, data, mode)
}

// DeleteBuildPath removes a non-directory path deleted during a build run through os.Root.
func (m *Manager) DeleteBuildPath(worktreeKey, rel string) error {
	if !isSafeRelTreePath(rel) || !buildproto.IsSafeRelPath(rel) {
		return fmt.Errorf("unsafe delete path %q", rel)
	}
	wtRoot, err := m.openWorktreeRoot(worktreeKey)
	if err != nil {
		return err
	}
	defer wtRoot.Close()
	if err := ensureNoSymlinkParentsRoot(wtRoot, rel); err != nil {
		return err
	}
	st, err := wtRoot.Lstat(rel)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if st.Mode()&os.ModeSymlink == 0 && st.IsDir() {
		return nil
	}
	if err := removeInRoot(wtRoot, rel); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	pruneEmptyParentsRoot(wtRoot, path.Dir(rel))
	return nil
}

// ComputeSetupHash hashes build_setup together with lockfile OIDs from a snapshot.
func ComputeSetupHash(setupCmd string, entries map[string]TreeEntry) string {
	locks := map[string]string{}
	for rel, ent := range entries {
		if buildproto.LockFileNames[path.Base(rel)] {
			locks[rel] = ent.OID
		}
	}
	return buildproto.SetupHash(setupCmd, locks)
}
