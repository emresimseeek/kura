package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/buildproto"
	"github.com/emresimseeek/kura/internal/runner/repo"
)

const ownerLockWaitInterval = 20 * time.Millisecond

func waitOwnerLock(ctx context.Context, tableLockPath, lockPath string, shared bool) (*repo.FileLock, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		fl, ok, err := repo.AcquireOwnerLock(tableLockPath, lockPath, shared)
		if err != nil {
			return nil, err
		}
		if ok {
			return fl, nil
		}
		timer := time.NewTimer(ownerLockWaitInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

func waitSharedFileLock(ctx context.Context, lockPath string) (*repo.FileLock, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		fl, ok, err := repo.TryLockFileShared(lockPath)
		if err != nil {
			return nil, err
		}
		if ok {
			return fl, nil
		}
		timer := time.NewTimer(ownerLockWaitInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

func locksDir(stateDir string) string {
	return filepath.Join(stateDir, "locks")
}

func ownerTableLockPath(stateDir string) string {
	return filepath.Join(locksDir(stateDir), "owner-table.lock")
}

func stateFileLockPath(stateDir, name string) string {
	return filepath.Join(locksDir(stateDir), "state-"+name+".lock")
}

func jobLockPath(stateDir, jobID string) string {
	return filepath.Join(locksDir(stateDir), "job-"+repo.LockKeyHash(jobID)+".lock")
}

func issueLockPath(stateDir, issueKey string) string {
	return filepath.Join(locksDir(stateDir), "issue-"+repo.LockKeyHash(issueKey)+".lock")
}

func wtLockPath(stateDir, wtKey string) string {
	return filepath.Join(locksDir(stateDir), "wt-"+repo.LockKeyHash(wtKey)+".lock")
}

func repoUseLockPath(stateDir, repoName string) string {
	return filepath.Join(locksDir(stateDir), "repo-use-"+repo.LockKeyHash(repoName)+".lock")
}

func repoGCLockPath(stateDir, repoName string) string {
	return filepath.Join(locksDir(stateDir), "repo-gc-"+repo.LockKeyHash(repoName)+".lock")
}

func projLockPath(stateDir, projID string) string {
	return filepath.Join(locksDir(stateDir), "proj-"+repo.LockKeyHash(projID)+".lock")
}

func codexPendingLockPath(stateDir string) string {
	return filepath.Join(locksDir(stateDir), "codex-pending.lock")
}

func codexLockPath(stateDir, dir string) string {
	return filepath.Join(locksDir(stateDir), "codex-"+repo.LockKeyHash(filepath.Clean(dir))+".lock")
}

func copyLockKey(projectID, workKey string) string {
	return repo.LockKeyHash(projectID + "\x00" + workKey)
}

func copyLockPath(stateDir, projectID, workKey string) string {
	return filepath.Join(locksDir(stateDir), "copy-"+copyLockKey(projectID, workKey)+".lock")
}

func procLockPath(stateDir, instance string) string {
	return filepath.Join(locksDir(stateDir), "proc-"+repo.LockKeyHash(instance)+".lock")
}

func copyOwnersDir(stateDir string) string {
	return filepath.Join(stateDir, "copy-owners")
}

func copyOwnerPath(stateDir, projectID, workKey string) string {
	return filepath.Join(copyOwnersDir(stateDir), copyLockKey(projectID, workKey)+".json")
}

func writeCopyOwner(stateDir, projectID, workKey string) (string, error) {
	p := copyOwnerPath(stateDir, projectID, workKey)
	raw, err := json.Marshal(buildproto.BuildCopyRef{ProjectID: projectID, WorkKey: workKey})
	if err != nil {
		return "", err
	}
	if err := writeFileAtomic(p, raw, 0o600); err != nil {
		return "", err
	}
	return p, nil
}

func removeCopyOwner(path string) {
	if path != "" {
		_ = os.Remove(path)
	}
}

// slotPool coordinates a fixed maximum number of concurrent slots across all
// runner processes sharing one state directory.
type slotPool struct {
	dir          string
	dispatchLock string
	maxSlots     int
}

func newSlotPool(stateDir, name string, maxSlots int) *slotPool {
	if stateDir == "" || maxSlots <= 0 {
		return nil
	}
	return &slotPool{
		dir:          filepath.Join(locksDir(stateDir), name+"-slots"),
		dispatchLock: filepath.Join(locksDir(stateDir), name+"-dispatch.lock"),
		maxSlots:     maxSlots,
	}
}

// tryAcquire holds one slot lock when fewer than limit slots are currently held
// across all processes. Counting all slots under dispatchLock keeps lowering
// limit from starting new work while old higher-numbered slots are still busy.
func (p *slotPool) tryAcquire(limit int) (*repo.FileLock, int, bool) {
	if p == nil || limit <= 0 {
		return nil, -1, false
	}
	if limit > p.maxSlots {
		limit = p.maxSlots
	}
	dl, err := repo.LockFile(p.dispatchLock)
	if err != nil {
		return nil, -1, false
	}
	defer dl.Unlock()

	busy := 0
	var cand *repo.FileLock
	candIdx := -1
	for i := range p.maxSlots {
		fl, ok, err := repo.TryLockFile(filepath.Join(p.dir, fmt.Sprintf("slot-%d.lock", i)))
		if err != nil {
			cand.Unlock()
			return nil, -1, false
		}
		if !ok {
			busy++
			continue
		}
		if cand == nil {
			cand = fl
			candIdx = i
		} else {
			fl.Unlock()
		}
	}
	if busy < limit && cand != nil {
		return cand, candIdx, true
	}
	cand.Unlock()
	return nil, -1, false
}

func readWorktreesState(stateDir string) (map[string]worktreeRecord, error) {
	var out map[string]worktreeRecord
	err := repo.WithFileLock(stateFileLockPath(stateDir, "worktrees"), func() error {
		var loadErr error
		out, loadErr = loadWorktrees(stateDir)
		return loadErr
	})
	return out, err
}

func updateWorktreesState(stateDir string, fn func(map[string]worktreeRecord) bool) (map[string]worktreeRecord, error) {
	var out map[string]worktreeRecord
	err := repo.WithFileLock(stateFileLockPath(stateDir, "worktrees"), func() error {
		cur, loadErr := loadWorktrees(stateDir)
		if errors.Is(loadErr, errWorktreesInvalidJSON) {
			// Move damaged JSON aside under the lock so subsequent updates heal instead of failing forever.
			backup := worktreesPath(stateDir) + ".corrupt"
			_ = os.Remove(backup)
			_ = os.Rename(worktreesPath(stateDir), backup)
			cur = make(map[string]worktreeRecord)
		} else if loadErr != nil && !os.IsNotExist(loadErr) {
			return loadErr
		}
		if cur == nil {
			cur = make(map[string]worktreeRecord)
		}
		changed := fn(cur)
		out = cur
		if !changed {
			return nil
		}
		return saveWorktrees(stateDir, cur)
	})
	return out, err
}

func readBuildCopiesState(stateDir string) (map[string]buildCopyState, error) {
	var out map[string]buildCopyState
	err := repo.WithFileLock(stateFileLockPath(stateDir, "build-copies"), func() error {
		out = loadBuildCopies(stateDir)
		return nil
	})
	return out, err
}

func updateBuildCopiesState(stateDir string, fn func(map[string]buildCopyState) bool) (map[string]buildCopyState, error) {
	var out map[string]buildCopyState
	err := repo.WithFileLock(stateFileLockPath(stateDir, "build-copies"), func() error {
		cur := loadBuildCopies(stateDir)
		changed := fn(cur)
		out = cur
		if !changed {
			return nil
		}
		return saveBuildCopies(stateDir, cur)
	})
	return out, err
}

func buildCopiesPath(stateDir string) string {
	return filepath.Join(stateDir, "build_copies.json")
}

func loadBuildCopies(stateDir string) map[string]buildCopyState {
	raw, err := readFileNoSymlink(buildCopiesPath(stateDir), 8<<20)
	if err != nil {
		return map[string]buildCopyState{}
	}
	var st map[string]buildCopyState
	if json.Unmarshal(raw, &st) != nil || st == nil {
		return map[string]buildCopyState{}
	}
	return st
}

func saveBuildCopies(stateDir string, st map[string]buildCopyState) error {
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return writeFileAtomic(buildCopiesPath(stateDir), raw, 0o600)
}

func mergeSeenIDs(diskIDs, memIDs []string) []string {
	if len(diskIDs) == 0 && len(memIDs) == 0 {
		return nil
	}
	out := make([]string, 0, len(diskIDs)+len(memIDs))
	for _, id := range diskIDs {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	for _, id := range memIDs {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	if len(out) > maxSeenCleanIDs {
		out = out[len(out)-maxSeenCleanIDs:]
	}
	return out
}

func mergeDiskSettingsState(disk, mem diskSettingsState) diskSettingsState {
	out := disk
	if mem.HasRemote {
		out.HasRemote = true
		out.Remote = mem.Remote
	}
	out.SeenCleanIDs = mergeSeenIDs(disk.SeenCleanIDs, mem.SeenCleanIDs)
	out.SeenCheckIDs = mergeSeenIDs(disk.SeenCheckIDs, mem.SeenCheckIDs)
	return out
}

func readDiskSettingsStateLockedErr(stateDir string) (diskSettingsState, error) {
	var out diskSettingsState
	err := repo.WithFileLock(stateFileLockPath(stateDir, "disk-settings"), func() error {
		var loadErr error
		out, loadErr = loadDiskSettingsStateErr(stateDir)
		return loadErr
	})
	return out, err
}

func readDiskSettingsStateLocked(stateDir string) diskSettingsState {
	st, err := readDiskSettingsStateLockedErr(stateDir)
	if err != nil {
		return loadDiskSettingsState(stateDir)
	}
	return st
}

func updateDiskSettingsStateWithFallback(stateDir string, mem diskSettingsState, memDirty bool, fn func(*diskSettingsState) bool) (diskSettingsState, bool, error) {
	var out diskSettingsState
	var dirty bool
	var saveErr error
	lockErr := repo.WithFileLock(stateFileLockPath(stateDir, "disk-settings"), func() error {
		st, loadErr := loadDiskSettingsStateErr(stateDir)
		if loadErr != nil {
			st = mem
			dirty = true
		} else if memDirty {
			st = mergeDiskSettingsState(st, mem)
			dirty = true
		}
		changed := fn(&st)
		out = st
		if !changed && !dirty {
			return nil
		}
		if err := saveDiskSettingsState(stateDir, st); err != nil {
			dirty = true
			saveErr = err
			return err
		}
		dirty = false
		return nil
	})
	if lockErr != nil && saveErr == nil {
		// The lock itself failed (for example, on a full disk). Apply the change
		// in memory so limits stay active and clean/check requests still run once.
		st := mem
		fn(&st)
		return st, true, lockErr
	}
	return out, dirty, lockErr
}

func updateDiskSettingsState(stateDir string, fn func(*diskSettingsState) bool) (diskSettingsState, error) {
	st, _, err := updateDiskSettingsStateWithFallback(stateDir, diskSettingsState{}, false, fn)
	return st, err
}

func readRepoGCStateLocked(stateDir string) map[string]int64 {
	var out map[string]int64
	err := repo.WithFileLock(stateFileLockPath(stateDir, "repo-gc"), func() error {
		out = loadRepoGCState(stateDir)
		return nil
	})
	if err != nil {
		return loadRepoGCState(stateDir)
	}
	return out
}

func updateRepoGCState(stateDir string, fn func(map[string]int64) bool) (map[string]int64, error) {
	var out map[string]int64
	err := repo.WithFileLock(stateFileLockPath(stateDir, "repo-gc"), func() error {
		st := loadRepoGCState(stateDir)
		changed := fn(st)
		out = st
		if !changed {
			return nil
		}
		return saveRepoGCState(stateDir, st)
	})
	return out, err
}

// isLiveCopyOwners scans state/copy-owners/ and returns every build copy whose
// owner lock is currently held by a living process. Stale owner files left behind
// by crashed processes are removed under the owner lock.
func listLiveCopyOwners(stateDir string) []buildproto.BuildCopyRef {
	dir := copyOwnersDir(stateDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	tbl := ownerTableLockPath(stateDir)
	var out []buildproto.BuildCopyRef
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		p := filepath.Join(dir, e.Name())
		raw, err := readFileNoSymlink(p, 4<<10)
		if err != nil {
			continue
		}
		var ref buildproto.BuildCopyRef
		if json.Unmarshal(raw, &ref) != nil || buildproto.ValidateProjectID(ref.ProjectID) != nil || buildproto.ValidateWorkKey(ref.WorkKey) != nil {
			continue
		}
		busy, lockErr := repo.WithCleanOwnerLock(tbl, copyLockPath(stateDir, ref.ProjectID, ref.WorkKey), func() error {
			// If we acquired the lock, the file belongs to a dead process; re-check existence inside the lock.
			if curRaw, err := readFileNoSymlink(p, 4<<10); err == nil {
				var curRef buildproto.BuildCopyRef
				if json.Unmarshal(curRaw, &curRef) == nil && curRef == ref {
					_ = os.Remove(p)
				}
			}
			return nil
		})
		if lockErr == nil && busy {
			out = append(out, ref)
		}
	}
	return out
}
