package repo

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/emresimseeek/kura/internal/buildproto"
)

// TreeEntry describes one file or symlink in a runner worktree snapshot.
type TreeEntry struct {
	Mode string
	OID  string
}

// SnapshotWorktree stages tracked and non-ignored files from worktreeKey using
// the runner's bare repository and a temporary index, never touching worktree/.git.
func (m *Manager) SnapshotWorktree(ctx context.Context, repoName, worktreeKey string) (string, map[string]TreeEntry, error) {
	if err := ValidateRepoName(repoName); err != nil {
		return "", nil, err
	}
	wtPath, err := m.WorktreePath(worktreeKey)
	if err != nil {
		return "", nil, err
	}
	unlock := m.lockRepo(repoName)
	defer unlock()

	repoPath, err := m.repoPath(repoName)
	if err != nil {
		return "", nil, err
	}
	if err := m.sanitizeBareRepo(repoPath); err != nil {
		return "", nil, err
	}
	idxFile, err := m.newTempIndex()
	if err != nil {
		return "", nil, err
	}
	defer os.Remove(idxFile)

	opts := gitOpts{
		gitDir:    repoPath,
		workTree:  wtPath,
		indexFile: idxFile,
		dir:       wtPath,
		emptyHome: m.emptyHome,
	}
	if _, _, err := m.gitRun(ctx, opts, "add", "--all", "--", "."); err != nil {
		return "", nil, err
	}
	treeOut, _, err := m.gitRun(ctx, opts, "write-tree")
	if err != nil {
		return "", nil, err
	}
	treeOID := strings.TrimSpace(treeOut)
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

// ReadBlob reads one blob object from the runner's bare repository with a hard cap.
func (m *Manager) ReadBlob(ctx context.Context, repoName, oid string, maxBytes int64) ([]byte, error) {
	if err := ValidateRepoName(repoName); err != nil {
		return nil, err
	}
	if !isHexOID(oid) {
		return nil, errors.New("invalid blob oid")
	}
	repoPath, err := m.repoPath(repoName)
	if err != nil {
		return nil, err
	}
	sizeRaw, _, err := m.gitRun(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome}, "cat-file", "-s", oid)
	if err != nil {
		return nil, err
	}
	var size int64
	if _, err := fmt.Sscanf(strings.TrimSpace(sizeRaw), "%d", &size); err != nil || size < 0 || size > maxBytes {
		return nil, fmt.Errorf("blob %s exceeds size limit (%d bytes)", oid, maxBytes)
	}
	data, stderr, _, err := m.gitRunBytes(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome}, "cat-file", "-p", oid)
	if err != nil {
		return nil, fmt.Errorf("git cat-file: %w: %s", err, strings.TrimSpace(stderr))
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("blob %s exceeds size limit", oid)
	}
	return data, nil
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
	repoPath, err := m.repoPath(repoName)
	if err != nil {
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
// from the build worker into worktreeKey, treating the input as hostile.
func (m *Manager) WriteBuildFile(worktreeKey string, ent buildproto.FileEntry, data []byte) error {
	wtPath, err := m.WorktreePath(worktreeKey)
	if err != nil {
		return err
	}
	if !isSafeRelTreePath(ent.Path) || !buildproto.IsSafeRelPath(ent.Path) {
		return fmt.Errorf("unsafe path %q from build worker", ent.Path)
	}
	if err := ensureNoSymlinkParents(wtPath, ent.Path); err != nil {
		return err
	}
	dst := filepath.Join(wtPath, filepath.FromSlash(ent.Path))
	if ent.Mode == "120000" {
		if err := buildproto.ValidateSymlinkTarget(ent.Path, ent.Target); err != nil {
			return err
		}
		if st, err := os.Lstat(dst); err == nil && st.IsDir() {
			if err := os.RemoveAll(dst); err != nil {
				return err
			}
		} else {
			_ = os.Remove(dst)
		}
		return os.Symlink(ent.Target, dst)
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
	if st, err := os.Lstat(dst); err == nil && st.IsDir() {
		if err := os.RemoveAll(dst); err != nil {
			return err
		}
	}
	return writeFileAtomic(dst, data, mode)
}

// DeleteBuildPath removes a non-directory path deleted during a build run.
func (m *Manager) DeleteBuildPath(worktreeKey, rel string) error {
	wtPath, err := m.WorktreePath(worktreeKey)
	if err != nil {
		return err
	}
	if !isSafeRelTreePath(rel) || !buildproto.IsSafeRelPath(rel) {
		return fmt.Errorf("unsafe delete path %q", rel)
	}
	if err := ensureNoSymlinkParents(wtPath, rel); err != nil {
		return err
	}
	dst := filepath.Join(wtPath, filepath.FromSlash(rel))
	st, err := os.Lstat(dst)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if st.IsDir() {
		return nil
	}
	if err := os.Remove(dst); err != nil {
		return err
	}
	pruneEmptyParents(wtPath, filepath.Dir(dst))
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
