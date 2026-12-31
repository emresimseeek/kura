package buildworker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/buildproto"
)

const (
	defaultFreeCheckInterval = 2 * time.Second
	miseUnusedAge            = 30 * 24 * time.Hour
	metaDirName              = ".kura-meta"
	diskStateFile            = "disk_state.json"
	maxDiskStateBytes        = 4 << 20
	cleanTargetPercent       = 80
)

// cleanMode says why the volume is cleaned.
type cleanMode int

const (
	// cleanLimit removes expired copies and enforces the size limit.
	cleanLimit cleanMode = iota
	// cleanFree also makes room until the volume has its minimum of free space.
	cleanFree
	// cleanAll removes everything that can be built or downloaded again and is not in use.
	cleanAll
)

type cacheTarget struct {
	rel       string
	chmodDirs bool
}

// cacheTargets are ordered biggest-benefit/cheapest-refill first, relative to each project home.
var cacheTargets = []cacheTarget{
	// Tier A: build/extracted/http caches (cheapest to regenerate).
	{rel: ".cache/go-build", chmodDirs: false},
	{rel: ".cache/cargo/registry/src", chmodDirs: false},
	{rel: ".cache/cargo/git/checkouts", chmodDirs: false},
	{rel: ".cache/npm", chmodDirs: false},
	{rel: ".cache/pip", chmodDirs: false},
	{rel: ".cache/uv", chmodDirs: false},
	{rel: ".local/share/pnpm/store", chmodDirs: false},
	{rel: ".bun/install/cache", chmodDirs: false},
	{rel: ".gradle/caches", chmodDirs: false},
	{rel: ".m2/repository", chmodDirs: false},
	// Tier B: downloaded module/crate archives (Go mod cache uses read-only dirs).
	{rel: ".cache/go/pkg/mod", chmodDirs: true},
	{rel: ".cache/cargo/registry/cache", chmodDirs: false},
	// Tier C: mise remote metadata and downloaded archives.
	{rel: ".cache/mise", chmodDirs: false},
	{rel: ".local/share/mise/downloads", chmodDirs: false},
}

type diskState struct {
	CopyUsed    map[string]int64 `json:"copy_used,omitempty"`
	MiseUsed    map[string]int64 `json:"mise_used,omitempty"`
	ProjectUsed map[string]int64 `json:"project_used,omitempty"`
}

func newDiskState() diskState {
	return diskState{
		CopyUsed:    map[string]int64{},
		MiseUsed:    map[string]int64{},
		ProjectUsed: map[string]int64{},
	}
}

func copyKey(projectID, workKey string) string {
	return projectID + "/" + workKey
}

func projectTmpKey(projectID, tmpName string) string {
	return projectID + "/" + tmpName
}

func miseToolKey(projectID, toolName, version string) string {
	return projectID + "/" + toolName + "/" + version
}

func sortCopyRefs(refs []buildproto.BuildCopyRef) {
	sort.Slice(refs, func(i, j int) bool {
		if refs[i].ProjectID != refs[j].ProjectID {
			return refs[i].ProjectID < refs[j].ProjectID
		}
		return refs[i].WorkKey < refs[j].WorkKey
	})
}

func (w *Worker) diskStatePath() string {
	return filepath.Join(w.dir, metaDirName, diskStateFile)
}

func (w *Worker) loadDiskState() diskState {
	ds := newDiskState()
	root, err := os.OpenRoot(w.dir)
	if err != nil {
		return ds
	}
	defer root.Close()
	rel := path.Join(metaDirName, diskStateFile)
	st, err := root.Lstat(rel)
	if err != nil || st.Mode()&os.ModeSymlink != 0 || !st.Mode().IsRegular() || st.Size() > maxDiskStateBytes {
		return ds
	}
	raw, err := root.ReadFile(rel)
	if err != nil {
		return ds
	}
	var parsed diskState
	if json.Unmarshal(raw, &parsed) != nil {
		return ds
	}
	if parsed.CopyUsed != nil {
		ds.CopyUsed = parsed.CopyUsed
	}
	if parsed.MiseUsed != nil {
		ds.MiseUsed = parsed.MiseUsed
	}
	if parsed.ProjectUsed != nil {
		ds.ProjectUsed = parsed.ProjectUsed
	}
	return ds
}

func (w *Worker) saveDiskStateLocked() {
	metaDir := filepath.Join(w.dir, metaDirName)
	if err := os.MkdirAll(metaDir, 0o700); err != nil {
		return
	}
	if st, err := os.Lstat(metaDir); err != nil || st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
		return
	}
	raw, err := json.Marshal(w.diskMeta)
	if err != nil {
		return
	}
	tmp, err := os.CreateTemp(metaDir, ".disk-state-*")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		return
	}
	if _, err := tmp.Write(raw); err != nil {
		return
	}
	if err := tmp.Sync(); err != nil {
		return
	}
	if err := tmp.Close(); err != nil {
		return
	}
	if err := os.Rename(tmpName, w.diskStatePath()); err != nil {
		return
	}
	ok = true
}

func (w *Worker) touchCopy(projectID, workKey string) {
	if buildproto.ValidateProjectID(projectID) != nil || buildproto.ValidateWorkKey(workKey) != nil {
		return
	}
	nowMS := w.now().UnixMilli()
	w.mu.Lock()
	w.diskMeta.CopyUsed[copyKey(projectID, workKey)] = nowMS
	w.diskMeta.ProjectUsed[projectID] = nowMS
	w.saveDiskStateLocked()
	w.mu.Unlock()
}

func (w *Worker) dropCopyMeta(projectID, workKey string) {
	ck := copyKey(projectID, workKey)
	w.mu.Lock()
	if _, ok := w.diskMeta.CopyUsed[ck]; ok {
		delete(w.diskMeta.CopyUsed, ck)
		w.saveDiskStateLocked()
	}
	w.mu.Unlock()
}

// EffectiveMinFreeBytes delegates to buildproto.EffectiveMinFreeBytes.
func EffectiveMinFreeBytes(totalBytes uint64, manualGB int) uint64 {
	return buildproto.EffectiveMinFreeBytes(totalBytes, manualGB)
}

func formatNotEnoughSpace(freeBytes, needBytes uint64) string {
	return fmt.Sprintf("not enough disk space on the builder: %.1f GB free, %.1f GB needed",
		float64(freeBytes)/(1<<30), float64(needBytes)/(1<<30))
}

func formatOverDoubleLimit(usedBytes, limitBytes int64) string {
	return fmt.Sprintf("not enough disk space on the builder: %.1f GB used, %.1f GB limit (exceeded twice the limit)",
		float64(usedBytes)/(1<<30), float64(limitBytes)/(1<<30))
}

// freeLow reports whether the volume has less than its minimum of free space.
func (w *Worker) freeLow() bool {
	free, total, err := w.statfsFn(w.dir)
	return err == nil && total > 0 && free < EffectiveMinFreeBytes(total, w.minFreeGB())
}

func (w *Worker) limitBytes() int64 {
	w.mu.Lock()
	gb := w.buildDiskLimitGB
	w.mu.Unlock()
	if gb <= 0 {
		gb = buildproto.DefaultBuildDiskLimitGB
	}
	return int64(gb) << 30
}

func (w *Worker) copyMaxAge() time.Duration {
	w.mu.Lock()
	hrs := w.buildCopyHours
	w.mu.Unlock()
	if hrs <= 0 {
		hrs = buildproto.DefaultBuildCopyHours
	}
	return time.Duration(hrs) * time.Hour
}

func (w *Worker) minFreeGB() int {
	w.mu.Lock()
	gb := w.minFreeGBVal
	w.mu.Unlock()
	return gb
}

func (w *Worker) applyLimits(limitGB, copyHours, minFreeGB int, hasBusy bool, busyCopies []buildproto.BuildCopyRef) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if limitGB >= 1 && limitGB <= buildproto.MaxBuildDiskLimitGB {
		w.buildDiskLimitGB = limitGB
		// Only apply minFreeGB from runners that also send build_disk_limit_gb,
		// so explicit 0 resets back to automatic mode without breaking old callers.
		if minFreeGB >= 0 && minFreeGB <= buildproto.MaxMinFreeGB {
			w.minFreeGBVal = minFreeGB
		}
	} else if minFreeGB >= 1 && minFreeGB <= buildproto.MaxMinFreeGB {
		w.minFreeGBVal = minFreeGB
	}
	if copyHours >= 1 && copyHours <= buildproto.MaxBuildCopyHours {
		w.buildCopyHours = copyHours
	}
	if hasBusy {
		next := make(map[string]bool, len(busyCopies))
		for _, ref := range busyCopies {
			if buildproto.ValidateProjectID(ref.ProjectID) == nil && buildproto.ValidateWorkKey(ref.WorkKey) == nil {
				next[copyKey(ref.ProjectID, ref.WorkKey)] = true
			}
		}
		w.busyCopies = next
		w.hasBusyKeys = true
	}
}

func (w *Worker) protectedCopiesLocked(extraProtect buildproto.BuildCopyRef) map[string]bool {
	out := map[string]bool{}
	for _, ar := range w.active {
		if ar.projectID != "" && ar.workKey != "" {
			out[copyKey(ar.projectID, ar.workKey)] = true
		}
	}
	for _, ar := range w.apps {
		if ar.projectID != "" && ar.workKey != "" {
			out[copyKey(ar.projectID, ar.workKey)] = true
		}
	}
	for _, br := range w.browsers {
		if br.projectID != "" && br.workKey != "" {
			out[copyKey(br.projectID, br.workKey)] = true
		}
	}
	for _, ref := range w.starting {
		if ref.ProjectID != "" && ref.WorkKey != "" {
			out[copyKey(ref.ProjectID, ref.WorkKey)] = true
		}
	}
	if extraProtect.ProjectID != "" && extraProtect.WorkKey != "" {
		out[copyKey(extraProtect.ProjectID, extraProtect.WorkKey)] = true
	}
	return out
}

func (w *Worker) hasProjectBuildLocked(projectID string, extraProtect buildproto.BuildCopyRef) bool {
	for _, ar := range w.active {
		if ar.projectID == projectID {
			return true
		}
	}
	startingCount := 0
	for id, ref := range w.starting {
		if w.startingApps[id] {
			continue
		}
		if ref.ProjectID == projectID {
			startingCount++
		}
	}
	if startingCount > 1 {
		return true
	}
	// A sole starting build calling cleanVolume before it begins may clean its own project caches.
	if startingCount == 1 && extraProtect.ProjectID != projectID {
		return true
	}
	return false
}

func (w *Worker) isProjectBusyLocked(projectID string, extraProtect buildproto.BuildCopyRef) bool {
	if w.hasProjectBuildLocked(projectID, extraProtect) {
		return true
	}
	for _, ar := range w.apps {
		if ar.projectID == projectID {
			return true
		}
	}
	for _, br := range w.browsers {
		if br.projectID == projectID {
			return true
		}
	}
	for id := range w.startingApps {
		if ref, ok := w.starting[id]; ok && ref.ProjectID == projectID {
			return true
		}
	}
	return false
}

func (w *Worker) registerActiveTmp(key string) {
	w.mu.Lock()
	w.activeTmp[key] = true
	w.mu.Unlock()
}

func (w *Worker) unregisterActiveTmp(key string) {
	w.mu.Lock()
	delete(w.activeTmp, key)
	w.mu.Unlock()
}

func listProjects(root *os.Root) []string {
	entries, err := readRootDir(root, "projects")
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		name := e.Name()
		if buildproto.ValidateProjectID(name) != nil || e.Type()&os.ModeSymlink != 0 || !e.IsDir() {
			continue
		}
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func (w *Worker) projectsByAge(root *os.Root) []string {
	projects := listProjects(root)
	w.mu.Lock()
	used := make(map[string]int64, len(projects))
	for _, pid := range projects {
		used[pid] = w.diskMeta.ProjectUsed[pid]
	}
	w.mu.Unlock()
	sort.Slice(projects, func(i, j int) bool {
		if used[projects[i]] != used[projects[j]] {
			return used[projects[i]] < used[projects[j]]
		}
		return projects[i] < projects[j]
	})
	return projects
}

// cleanVolume enforces build_copy_hours and build_disk_limit_gb across all projects
// together (cleaning down to 80% of the limit). Idle projects' caches and unused mise
// tools are cleaned oldest-used project first; a busy project's caches wait until its
// running builds finish. Returns the removed build copy references.
func (w *Worker) cleanVolume(ctx context.Context, extraProtect buildproto.BuildCopyRef, mode cleanMode) []buildproto.BuildCopyRef {
	if ctx.Err() != nil {
		return nil
	}
	w.cleanMu.Lock()
	defer w.cleanMu.Unlock()

	root, err := os.OpenRoot(w.dir)
	if err != nil {
		return nil
	}
	defer root.Close()

	sizeFn := w.sizeFn
	if sizeFn == nil {
		sizeFn = dirSizeCtx
	}
	limit := w.limitBytes()
	target := (limit * cleanTargetPercent) / 100
	now := w.now()
	nowMS := now.UnixMilli()
	ageCutoff := now.Add(-w.copyMaxAge()).UnixMilli()

	// Seed any existing project, copy, or mise tool lacking metadata without reading mtime.
	w.seedMissingMeta(root, nowMS)

	var removed []buildproto.BuildCopyRef
	removedSet := map[string]bool{}

	// Step 0: always remove build copies older than build_copy_hours (excluding running ones).
	expired := w.listCopyCandidates(root, extraProtect, ageCutoff, true)
	for _, c := range expired {
		if ctx.Err() != nil {
			return removed
		}
		if !w.tryReserveCopyRemoval(c.ref, extraProtect) {
			continue
		}
		copyRel := path.Join("projects", c.ref.ProjectID, "builds", c.ref.WorkKey)
		rmErr := removeTreeNoFollow(ctx, root, copyRel, true)
		w.releaseCopyRemoval(c.ref)
		if rmErr == nil {
			removed = append(removed, c.ref)
			removedSet[copyKey(c.ref.ProjectID, c.ref.WorkKey)] = true
			w.dropCopyMeta(c.ref.ProjectID, c.ref.WorkKey)
		}
	}

	used := sizeFn(ctx, w.dir)
	if ctx.Err() != nil {
		return removed
	}
	if used <= limit {
		// Below the limit only free space or an explicit request asks for more.
		target = limit
		if mode == cleanLimit || (mode == cleanFree && !w.freeLow()) {
			w.diskUsed.Store(used)
			return removed
		}
	}

	// Step 1: remove leftovers in root tmp and each project's tmp belonging to no active run.
	if freed := w.cleanTmpLeftovers(ctx, root, sizeFn); freed > 0 {
		used = max(0, used-freed)
	}

	// Step 2: finished copies across all projects, oldest last use first.
	// Step 3: idle copies (issues that still have a job, no running build), oldest last use first.
	needMore := func() bool {
		return mode == cleanAll || used > target || (mode == cleanFree && w.freeLow())
	}

	if needMore() {
		finished, idle := w.partitionCopyCandidates(root, extraProtect, removedSet)
		for _, group := range [][]copyCandidate{finished, idle} {
			for _, c := range group {
				if !needMore() || ctx.Err() != nil {
					break
				}
				if !w.tryReserveCopyRemoval(c.ref, extraProtect) {
					continue
				}
				copyRel := path.Join("projects", c.ref.ProjectID, "builds", c.ref.WorkKey)
				copySz := sizeFn(ctx, filepath.Join(w.dir, filepath.FromSlash(copyRel)))
				rmErr := removeTreeNoFollow(ctx, root, copyRel, true)
				w.releaseCopyRemoval(c.ref)
				if rmErr == nil {
					removed = append(removed, c.ref)
					removedSet[copyKey(c.ref.ProjectID, c.ref.WorkKey)] = true
					w.dropCopyMeta(c.ref.ProjectID, c.ref.WorkKey)
					used = max(0, used-copySz)
				}
			}
		}
	}

	if !needMore() || ctx.Err() != nil {
		w.diskUsed.Store(used)
		return removed
	}

	// Steps 4 to 6: clear caches and 30-day unused mise tools of idle projects
	// (oldest-used project first). Running and starting builds hold back new starts
	// until caches can be cleaned; kept apps and open browsers only protect their own
	// project's caches and defer cleanup until they end.
	w.mu.Lock()
	w.cleaning = true
	w.mu.Unlock()

	var deferredByBuild, deferredByApp bool
	used, deferredByBuild, deferredByApp = w.cleanCachesAndMiseLocked(ctx, root, sizeFn, used, target, mode, now, extraProtect)
	keepDrain := deferredByBuild && needMore()
	keepPending := deferredByApp && needMore()
	if keepDrain {
		w.log.Info("holding back new builds to clean busy project caches", "used_bytes", used, "limit_bytes", limit)
	} else if keepPending {
		w.log.Info("deferring project cache cleanup until app or browser ends", "used_bytes", used, "limit_bytes", limit)
	}
	w.finishCleanPassLocked(keepDrain, keepPending, mode)
	w.diskUsed.Store(used)
	return removed
}

func (w *Worker) finishCleanPassLocked(keepDrain, keepPending bool, mode cleanMode) {
	w.mu.Lock()
	w.cleaning = false
	if keepDrain {
		w.drainForClean = true
		w.drainMode = max(w.drainMode, mode)
	} else {
		w.drainForClean = false
		w.drainMode = cleanLimit
	}
	if keepPending {
		w.cleanPending = true
		w.cleanPendingMode = max(w.cleanPendingMode, mode)
	} else if mode >= w.cleanPendingMode {
		w.cleanPending = false
		w.cleanPendingMode = cleanLimit
	}
	close(w.cleanDoneCh)
	w.cleanDoneCh = make(chan struct{})
	w.mu.Unlock()
}

// maybeDrainClean runs pending cache cleanup once busy builds finish.
func (w *Worker) maybeDrainClean(ctx context.Context) {
	w.drainClean(ctx, false)
}

// maybeCleanDeferred also runs cache cleanup that was deferred only for a kept app or open browser.
func (w *Worker) maybeCleanDeferred(ctx context.Context) {
	w.drainClean(ctx, true)
}

func (w *Worker) drainClean(ctx context.Context, includePending bool) {
	// cleanMu comes first so the end of another cleanup cannot let builds start
	// while this one still removes caches.
	w.cleanMu.Lock()
	defer w.cleanMu.Unlock()
	w.mu.Lock()
	wasDrain := w.drainForClean
	wasPending := w.cleanPending
	if !wasDrain && !(includePending && wasPending) {
		w.mu.Unlock()
		return
	}
	w.cleaning = true
	mode := w.drainMode
	if wasPending && w.cleanPendingMode > mode {
		mode = w.cleanPendingMode
	}
	w.mu.Unlock()

	root, err := os.OpenRoot(w.dir)
	if err != nil {
		w.finishCleanPassLocked(wasDrain, wasPending, mode)
		return
	}
	defer root.Close()
	sizeFn := w.sizeFn
	if sizeFn == nil {
		sizeFn = dirSizeCtx
	}
	target := (w.limitBytes() * cleanTargetPercent) / 100
	used := sizeFn(ctx, w.dir)
	if ctx.Err() != nil {
		w.finishCleanPassLocked(wasDrain, wasPending, mode)
		return
	}
	var deferredByBuild, deferredByApp bool
	used, deferredByBuild, deferredByApp = w.cleanCachesAndMiseLocked(ctx, root, sizeFn, used, target, mode, w.now(), buildproto.BuildCopyRef{})
	needMore := mode == cleanAll || used > target || (mode == cleanFree && w.freeLow())
	w.finishCleanPassLocked(deferredByBuild && needMore, deferredByApp && needMore, mode)
	w.diskUsed.Store(used)
}

func (w *Worker) cleanCachesAndMiseLocked(ctx context.Context, root *os.Root, sizeFn func(context.Context, string) int64, used, target int64, mode cleanMode, now time.Time, extraProtect buildproto.BuildCopyRef) (int64, bool, bool) {
	needMore := func() bool {
		return mode == cleanAll || used > target || (mode == cleanFree && w.freeLow())
	}

	// Step 4: own homes of idle jobs, oldest used first. Only the next job of one issue uses such
	// a home, so it goes before the caches that all jobs of a project use.
	for _, pid := range w.projectsByAge(root) {
		if !needMore() || ctx.Err() != nil {
			break
		}
		if !buildproto.IsOwnHomeID(pid) {
			continue
		}
		w.mu.Lock()
		busy := w.isProjectBusyLocked(pid, extraProtect) || pid == extraProtect.ProjectID
		w.mu.Unlock()
		if busy {
			continue
		}
		size := w.ownHomeSize(ctx, sizeFn, pid)
		if err := w.deleteHome(ctx, root, pid); err != nil {
			w.log.Warn("could not remove own build home", "project_id", pid, "err", err)
			continue
		}
		used = max(0, used-size)
	}

	projects := w.projectsByAge(root)
	var idleProjects []string
	deferredByBuild := false
	deferredByApp := false
	w.mu.Lock()
	for _, pid := range projects {
		if w.isProjectBusyLocked(pid, extraProtect) {
			if w.hasProjectBuildLocked(pid, extraProtect) {
				deferredByBuild = true
			} else {
				deferredByApp = true
			}
			continue
		}
		idleProjects = append(idleProjects, pid)
	}
	w.mu.Unlock()

	// Step 5: caches of idle projects, oldest-used project first, tier order within each project.
	for _, pid := range idleProjects {
		if !needMore() || ctx.Err() != nil {
			break
		}
		projRel := path.Join("projects", pid)
		for _, ct := range cacheTargets {
			if !needMore() || ctx.Err() != nil {
				break
			}
			rel := path.Join(projRel, ct.rel)
			full := filepath.Join(w.dir, filepath.FromSlash(rel))
			before := sizeFn(ctx, full)
			if before == 0 {
				if _, err := root.Lstat(rel); err != nil {
					continue
				}
			}
			if err := clearDirNoFollow(ctx, root, rel, ct.chmodDirs); err == nil {
				after := sizeFn(ctx, full)
				freed := max(int64(0), before-after)
				used = max(0, used-freed)
			}
		}

		if !needMore() || ctx.Err() != nil {
			break
		}

		// Caches of tools not listed above. Nothing needed to start lives directly
		// in .cache except the tool dirs for go and cargo.
		cacheRel := path.Join(projRel, ".cache")
		if entries, err := readRootDir(root, cacheRel); err == nil {
			for _, e := range entries {
				if !needMore() || ctx.Err() != nil {
					break
				}
				if n := e.Name(); n == "go" || n == "cargo" {
					continue
				}
				rel := path.Join(cacheRel, e.Name())
				before := sizeFn(ctx, filepath.Join(w.dir, filepath.FromSlash(rel)))
				if err := removeTreeNoFollow(ctx, root, rel, true); err == nil {
					used = max(0, used-before)
				}
			}
		}
	}

	if !needMore() || ctx.Err() != nil {
		return used, deferredByBuild, deferredByApp
	}

	// Step 6: installed mise tools not used for 30 days across idle projects,
	// oldest-used project first, then oldest tool last use first.
	cutoff := now.Add(-miseUnusedAge).UnixMilli()
	for _, pid := range idleProjects {
		if !needMore() || ctx.Err() != nil {
			break
		}
		tools := w.listUnusedMiseTools(root, pid, cutoff)
		for _, tool := range tools {
			if !needMore() || ctx.Err() != nil {
				break
			}
			full := filepath.Join(w.dir, filepath.FromSlash(tool.rel))
			before := sizeFn(ctx, full)
			if err := removeTreeNoFollow(ctx, root, tool.rel, true); err == nil {
				w.mu.Lock()
				delete(w.diskMeta.MiseUsed, tool.id)
				w.saveDiskStateLocked()
				w.mu.Unlock()
				pruneMiseAliases(root, tool.toolDir, tool.version)
				used = max(0, used-before)
			}
		}
	}
	return used, deferredByBuild, deferredByApp
}

type copyCandidate struct {
	ref      buildproto.BuildCopyRef
	lastUsed int64
}

func (w *Worker) seedMissingMeta(root *os.Root, nowMS int64) {
	projects := listProjects(root)
	changed := false
	w.mu.Lock()
	for _, pid := range projects {
		if _, ok := w.diskMeta.ProjectUsed[pid]; !ok {
			w.diskMeta.ProjectUsed[pid] = nowMS
			changed = true
		}
		if entries, err := readRootDir(root, path.Join("projects", pid, "builds")); err == nil {
			for _, e := range entries {
				wk := e.Name()
				if buildproto.ValidateWorkKey(wk) != nil || e.Type()&os.ModeSymlink != 0 || !e.IsDir() {
					continue
				}
				ck := copyKey(pid, wk)
				if _, ok := w.diskMeta.CopyUsed[ck]; !ok {
					w.diskMeta.CopyUsed[ck] = nowMS
					changed = true
				}
			}
		}
		for _, id := range scanMiseToolIDs(root, pid) {
			if _, ok := w.diskMeta.MiseUsed[id]; !ok {
				w.diskMeta.MiseUsed[id] = nowMS
				changed = true
			}
		}
	}
	if changed {
		w.saveDiskStateLocked()
	}
	w.mu.Unlock()
}

func (w *Worker) listCopyCandidates(root *os.Root, extraProtect buildproto.BuildCopyRef, ageCutoff int64, onlyExpired bool) []copyCandidate {
	projects := listProjects(root)
	w.mu.Lock()
	defer w.mu.Unlock()
	protected := w.protectedCopiesLocked(extraProtect)
	var out []copyCandidate
	for _, pid := range projects {
		entries, err := readRootDir(root, path.Join("projects", pid, "builds"))
		if err != nil {
			continue
		}
		for _, e := range entries {
			wk := e.Name()
			if buildproto.ValidateWorkKey(wk) != nil || e.Type()&os.ModeSymlink != 0 || !e.IsDir() {
				continue
			}
			ck := copyKey(pid, wk)
			if protected[ck] || w.removing[ck] {
				continue
			}
			lastUsed := w.diskMeta.CopyUsed[ck]
			if onlyExpired && (lastUsed <= 0 || lastUsed > ageCutoff) {
				continue
			}
			out = append(out, copyCandidate{ref: buildproto.BuildCopyRef{ProjectID: pid, WorkKey: wk}, lastUsed: lastUsed})
		}
	}
	sortCopyCandidates(out)
	return out
}

func (w *Worker) partitionCopyCandidates(root *os.Root, extraProtect buildproto.BuildCopyRef, skip map[string]bool) (finished, idle []copyCandidate) {
	projects := listProjects(root)
	w.mu.Lock()
	defer w.mu.Unlock()
	protected := w.protectedCopiesLocked(extraProtect)
	for _, pid := range projects {
		entries, err := readRootDir(root, path.Join("projects", pid, "builds"))
		if err != nil {
			continue
		}
		for _, e := range entries {
			wk := e.Name()
			if buildproto.ValidateWorkKey(wk) != nil || e.Type()&os.ModeSymlink != 0 || !e.IsDir() {
				continue
			}
			ck := copyKey(pid, wk)
			if protected[ck] || w.removing[ck] || skip[ck] {
				continue
			}
			cand := copyCandidate{ref: buildproto.BuildCopyRef{ProjectID: pid, WorkKey: wk}, lastUsed: w.diskMeta.CopyUsed[ck]}
			// Without a busy-copy snapshot from the runner, treat unknown copies conservatively as idle.
			if !w.hasBusyKeys || w.busyCopies[ck] {
				idle = append(idle, cand)
			} else {
				finished = append(finished, cand)
			}
		}
	}
	sortCopyCandidates(finished)
	sortCopyCandidates(idle)
	return finished, idle
}

func sortCopyCandidates(list []copyCandidate) {
	sort.Slice(list, func(i, j int) bool {
		if list[i].lastUsed != list[j].lastUsed {
			return list[i].lastUsed < list[j].lastUsed
		}
		if list[i].ref.ProjectID != list[j].ref.ProjectID {
			return list[i].ref.ProjectID < list[j].ref.ProjectID
		}
		return list[i].ref.WorkKey < list[j].ref.WorkKey
	})
}

func (w *Worker) tryReserveCopyRemoval(ref, extraProtect buildproto.BuildCopyRef) bool {
	ck := copyKey(ref.ProjectID, ref.WorkKey)
	w.mu.Lock()
	defer w.mu.Unlock()
	protected := w.protectedCopiesLocked(extraProtect)
	if protected[ck] || w.removing[ck] {
		return false
	}
	w.removing[ck] = true
	return true
}

func (w *Worker) releaseCopyRemoval(ref buildproto.BuildCopyRef) {
	ck := copyKey(ref.ProjectID, ref.WorkKey)
	w.mu.Lock()
	delete(w.removing, ck)
	close(w.removeDoneCh)
	w.removeDoneCh = make(chan struct{})
	w.mu.Unlock()
}

func (w *Worker) cleanTmpLeftovers(ctx context.Context, root *os.Root, sizeFn func(context.Context, string) int64) int64 {
	var freed int64
	cleanDir := func(tmpRel, keyPrefix string) {
		entries, err := readRootDir(root, tmpRel)
		if err != nil {
			return
		}
		for _, e := range entries {
			if ctx.Err() != nil {
				return
			}
			name := e.Name()
			key := name
			if keyPrefix != "" {
				key = projectTmpKey(keyPrefix, name)
			}
			w.mu.Lock()
			busy := w.activeTmp[key]
			w.mu.Unlock()
			if busy {
				continue
			}
			rel := path.Join(tmpRel, name)
			sz := sizeFn(ctx, filepath.Join(w.dir, filepath.FromSlash(rel)))
			if err := removeTreeNoFollow(ctx, root, rel, true); err == nil {
				freed += sz
			}
		}
	}
	cleanDir("tmp", "")
	for _, pid := range listProjects(root) {
		if ctx.Err() != nil {
			break
		}
		cleanDir(path.Join("projects", pid, "tmp"), pid)
	}
	return freed
}

type miseToolCandidate struct {
	id       string
	toolDir  string
	version  string
	rel      string
	lastUsed int64
}

func scanMiseToolIDs(root *os.Root, projectID string) []string {
	installsRel := path.Join("projects", projectID, ".local", "share", "mise", "installs")
	tools, err := readRootDir(root, installsRel)
	if err != nil {
		return nil
	}
	var out []string
	for _, t := range tools {
		if t.Type()&os.ModeSymlink != 0 || !t.IsDir() {
			continue
		}
		toolName := t.Name()
		if toolName == "" || strings.HasPrefix(toolName, ".") {
			continue
		}
		toolRel := path.Join(installsRel, toolName)
		vers, err := readRootDir(root, toolRel)
		if err != nil {
			continue
		}
		for _, v := range vers {
			if v.Type()&os.ModeSymlink != 0 || !v.IsDir() {
				continue
			}
			vName := v.Name()
			if vName == "" || strings.HasPrefix(vName, ".") {
				continue
			}
			out = append(out, miseToolKey(projectID, toolName, vName))
		}
	}
	return out
}

func (w *Worker) listUnusedMiseTools(root *os.Root, projectID string, cutoff int64) []miseToolCandidate {
	ids := scanMiseToolIDs(root, projectID)
	if len(ids) == 0 {
		return nil
	}
	installsRel := path.Join("projects", projectID, ".local", "share", "mise", "installs")
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []miseToolCandidate
	for _, id := range ids {
		lastUsed, ok := w.diskMeta.MiseUsed[id]
		if !ok || lastUsed <= 0 || lastUsed > cutoff {
			continue
		}
		_, rest, ok := strings.Cut(id, "/")
		if !ok {
			continue
		}
		toolName, ver, ok := strings.Cut(rest, "/")
		if !ok {
			continue
		}
		out = append(out, miseToolCandidate{
			id:       id,
			toolDir:  path.Join(installsRel, toolName),
			version:  ver,
			rel:      path.Join(installsRel, toolName, ver),
			lastUsed: lastUsed,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].lastUsed != out[j].lastUsed {
			return out[i].lastUsed < out[j].lastUsed
		}
		return out[i].id < out[j].id
	})
	return out
}

func (w *Worker) touchMiseTools(projectID, setupCmd, command string) {
	if buildproto.ValidateProjectID(projectID) != nil {
		return
	}
	root, err := os.OpenRoot(w.dir)
	if err != nil {
		return
	}
	defer root.Close()
	ids := scanMiseToolIDs(root, projectID)
	if len(ids) == 0 {
		return
	}
	lowerText := strings.ToLower(setupCmd + " " + command)
	nowMS := w.now().UnixMilli()
	changed := false
	w.mu.Lock()
	for _, id := range ids {
		if _, ok := w.diskMeta.MiseUsed[id]; !ok {
			w.diskMeta.MiseUsed[id] = nowMS
			changed = true
			continue
		}
		_, rest, ok := strings.Cut(id, "/")
		if !ok {
			continue
		}
		toolName, _, _ := strings.Cut(rest, "/")
		if toolName != "" && containsToolWord(lowerText, strings.ToLower(toolName)) {
			w.diskMeta.MiseUsed[id] = nowMS
			changed = true
		}
	}
	if changed {
		w.saveDiskStateLocked()
	}
	w.mu.Unlock()
}

func containsToolWord(text, tool string) bool {
	if tool == "" || !strings.Contains(text, tool) {
		return false
	}
	idx := 0
	for {
		pos := strings.Index(text[idx:], tool)
		if pos < 0 {
			return false
		}
		start := idx + pos
		end := start + len(tool)
		leftOK := start == 0 || !isIdentChar(text[start-1])
		rightOK := end == len(text) || !isIdentChar(text[end])
		if leftOK && rightOK {
			return true
		}
		idx = start + 1
	}
}

func isIdentChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '_' || b == '-'
}

func pruneMiseAliases(root *os.Root, toolRel, removedVer string) {
	entries, err := readRootDir(root, toolRel)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.Type()&os.ModeSymlink == 0 {
			continue
		}
		linkRel := path.Join(toolRel, e.Name())
		target, err := root.Readlink(linkRel)
		if err != nil {
			continue
		}
		if path.Base(target) == removedVer {
			_ = root.Remove(linkRel)
		}
	}
	if rem, err := readRootDir(root, toolRel); err == nil && len(rem) == 0 {
		_ = root.Remove(toolRel)
	}
}

func readRootDir(root *os.Root, rel string) ([]os.DirEntry, error) {
	st, err := root.Lstat(rel)
	if err != nil {
		return nil, err
	}
	if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
		return nil, fmt.Errorf("%s is not a real directory", rel)
	}
	f, err := root.Open(rel)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.ReadDir(-1)
}

// clearDirNoFollow removes every child under rel inside root without following
// symlinks or removing rel itself.
func clearDirNoFollow(ctx context.Context, root *os.Root, rel string, chmodDirs bool) error {
	st, err := root.Lstat(rel)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return root.Remove(rel)
	}
	if !st.IsDir() {
		return root.Remove(rel)
	}
	if chmodDirs {
		_ = root.Chmod(rel, 0o700)
	}
	entries, err := readRootDir(root, rel)
	if err != nil {
		return err
	}
	var firstErr error
	for _, e := range entries {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := removeTreeNoFollow(ctx, root, path.Join(rel, e.Name()), chmodDirs); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// removeTreeNoFollow deletes rel inside root without ever following symlinks.
// When chmodDirs is true, directories that refuse it are made writable first
// (required for Go's read-only module cache).
func removeTreeNoFollow(ctx context.Context, root *os.Root, rel string, chmodDirs bool) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// The fast way first: it does not walk the path again for every file.
	if err := root.RemoveAll(rel); err == nil {
		return nil
	}
	return removeTreeSlow(ctx, root, rel, chmodDirs)
}

func removeTreeSlow(ctx context.Context, root *os.Root, rel string, chmodDirs bool) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	st, err := root.Lstat(rel)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
		return root.Remove(rel)
	}
	if chmodDirs {
		_ = root.Chmod(rel, 0o700)
	}
	f, err := root.Open(rel)
	if err != nil {
		return err
	}
	entries, readErr := f.ReadDir(-1)
	_ = f.Close()
	if readErr != nil {
		return readErr
	}
	var firstErr error
	for _, e := range entries {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := removeTreeSlow(ctx, root, path.Join(rel, e.Name()), chmodDirs); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if err := root.Remove(rel); err != nil && !errors.Is(err, os.ErrNotExist) && firstErr == nil {
		firstErr = err
	}
	return firstErr
}

func (w *Worker) removeBuildCopy(projectID, workKey string) error {
	if err := buildproto.ValidateProjectID(projectID); err != nil {
		return err
	}
	if err := buildproto.ValidateWorkKey(workKey); err != nil {
		return err
	}
	projRoot, err := w.openProjectRoot(projectID, false)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			w.dropCopyMeta(projectID, workKey)
			return nil
		}
		return err
	}
	defer projRoot.Close()
	buildsRoot, err := openSubdirRoot(projRoot, "builds", false)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			w.dropCopyMeta(projectID, workKey)
			return nil
		}
		return err
	}
	defer buildsRoot.Close()
	if err := removeTreeNoFollow(context.Background(), buildsRoot, workKey, true); err != nil {
		return err
	}
	w.dropCopyMeta(projectID, workKey)
	return nil
}

func (w *Worker) drainSyncFrames(conn io.Reader, deadlineSetter interface{ SetReadDeadline(time.Time) error }) {
	_ = deadlineSetter.SetReadDeadline(time.Now().Add(2 * time.Second))
	defer func() { _ = deadlineSetter.SetReadDeadline(time.Time{}) }()
	maxFrames := buildproto.MaxSyncInFiles*4 + buildproto.MaxDeletedFiles + 1024
	for range maxFrames {
		var msg buildproto.WorkerMsg
		if err := buildproto.ReadFrame(conn, &msg); err != nil {
			return
		}
		if msg.Type == buildproto.MsgRunStart {
			return
		}
	}
}

func (w *Worker) ownHomeSize(ctx context.Context, sizeFn func(context.Context, string) int64, projectID string) int64 {
	return sizeFn(ctx, filepath.Join(w.projects, projectID))
}

// deleteHome removes a build home with its copies and tools. The caller keeps builds of
// that home from starting.
func (w *Worker) deleteHome(ctx context.Context, root *os.Root, projectID string) error {
	if err := removeTreeNoFollow(ctx, root, path.Join("projects", projectID), true); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	prefix := projectID + "/"
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.diskMeta.ProjectUsed, projectID)
	for _, used := range []map[string]int64{w.diskMeta.CopyUsed, w.diskMeta.MiseUsed} {
		for key := range used {
			if strings.HasPrefix(key, prefix) {
				delete(used, key)
			}
		}
	}
	w.saveDiskStateLocked()
	return nil
}

// removeOwnHome removes the home that the jobs of one issue had for themselves. The home of a
// project is never removed as a whole.
func (w *Worker) removeOwnHome(ctx context.Context, projectID string) error {
	if !buildproto.IsOwnHomeID(projectID) {
		return errors.New("not an own build home")
	}
	key := copyKey(projectID, "")
	w.mu.Lock()
	if w.isProjectBusyLocked(projectID, buildproto.BuildCopyRef{}) || w.removing[key] {
		w.mu.Unlock()
		return errors.New("build home is in use")
	}
	w.removing[key] = true
	w.mu.Unlock()
	defer w.releaseCopyRemoval(buildproto.BuildCopyRef{ProjectID: projectID})
	root, err := os.OpenRoot(w.dir)
	if err != nil {
		return err
	}
	defer root.Close()
	return w.deleteHome(ctx, root, projectID)
}
