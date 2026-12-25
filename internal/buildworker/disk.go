package buildworker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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

// cacheTargets are ordered biggest-benefit/cheapest-refill first.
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
	CopyUsed map[string]int64 `json:"copy_used,omitempty"`
	MiseUsed map[string]int64 `json:"mise_used,omitempty"`
}

func newDiskState() diskState {
	return diskState{
		CopyUsed: map[string]int64{},
		MiseUsed: map[string]int64{},
	}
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

func (w *Worker) touchCopy(workKey string) {
	if buildproto.ValidateWorkKey(workKey) != nil {
		return
	}
	nowMS := w.now().UnixMilli()
	w.mu.Lock()
	w.diskMeta.CopyUsed[workKey] = nowMS
	w.saveDiskStateLocked()
	w.mu.Unlock()
}

func (w *Worker) dropCopyMeta(workKey string) {
	w.mu.Lock()
	if _, ok := w.diskMeta.CopyUsed[workKey]; ok {
		delete(w.diskMeta.CopyUsed, workKey)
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

func (w *Worker) applyLimits(limitGB, copyHours, minFreeGB int, hasBusy bool, busyKeys []string) {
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
		next := make(map[string]bool, len(busyKeys))
		for _, k := range busyKeys {
			if buildproto.ValidateWorkKey(k) == nil {
				next[k] = true
			}
		}
		w.busyKeys = next
		w.hasBusyKeys = true
	}
}

func (w *Worker) protectedKeysLocked(extraProtect string) map[string]bool {
	out := map[string]bool{}
	for _, ar := range w.active {
		if ar.workKey != "" {
			out[ar.workKey] = true
		}
	}
	for _, wk := range w.starting {
		if wk != "" {
			out[wk] = true
		}
	}
	if extraProtect != "" {
		out[extraProtect] = true
	}
	return out
}

func (w *Worker) runTmpName(runID string) string {
	sum := sha256.Sum256([]byte(runID))
	return "run-" + hex.EncodeToString(sum[:8])
}

func (w *Worker) registerActiveTmp(name string) {
	w.mu.Lock()
	w.activeTmp[name] = true
	w.mu.Unlock()
}

func (w *Worker) unregisterActiveTmp(name string) {
	w.mu.Lock()
	delete(w.activeTmp, name)
	w.mu.Unlock()
}

// cleanVolume enforces build_copy_hours and build_disk_limit_gb (cleaning down to
// 80% of the limit). When caches or mise tools are needed while builds run, it
// sets drainForClean so new builds wait until active builds finish.
// Returns the list of removed build copy keys.
func (w *Worker) cleanVolume(ctx context.Context, extraProtect string, mode cleanMode) []string {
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

	// Seed any existing build copy or mise tool that lacks metadata without reading mtime.
	w.seedMissingMeta(root, nowMS)

	var removed []string
	removedSet := map[string]bool{}

	// Step 0: always remove build copies older than build_copy_hours (excluding running ones).
	expired := w.listCopyCandidates(root, extraProtect, ageCutoff, true)
	for _, c := range expired {
		if ctx.Err() != nil {
			return removed
		}
		if !w.tryReserveCopyRemoval(c.key, extraProtect) {
			continue
		}
		rmErr := removeTreeNoFollow(ctx, root, path.Join("builds", c.key), true)
		w.releaseCopyRemoval(c.key)
		if rmErr == nil {
			removed = append(removed, c.key)
			removedSet[c.key] = true
			w.dropCopyMeta(c.key)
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

	// Step 1: remove leftovers in /work/tmp that belong to no running build.
	if freed := w.cleanTmpLeftovers(ctx, root, sizeFn); freed > 0 {
		used = max(0, used-freed)
	}

	// Step 2: finished copies, oldest last use first.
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
				if !w.tryReserveCopyRemoval(c.key, extraProtect) {
					continue
				}
				copyRel := path.Join("builds", c.key)
				copySz := sizeFn(ctx, filepath.Join(w.dir, filepath.FromSlash(copyRel)))
				rmErr := removeTreeNoFollow(ctx, root, copyRel, true)
				w.releaseCopyRemoval(c.key)
				if rmErr == nil {
					removed = append(removed, c.key)
					removedSet[c.key] = true
					w.dropCopyMeta(c.key)
					used = max(0, used-copySz)
				}
			}
		}
	}

	if !needMore() || ctx.Err() != nil {
		w.diskUsed.Store(used)
		return removed
	}

	// Steps 4 & 5: caches and 30-day unused mise tools only run when NO build is active.
	w.mu.Lock()
	hasRuns := len(w.active) > 0 || len(w.starting) > 0
	if extraProtect != "" && len(w.starting) == 1 {
		// Called by the sole starting build before it begins executing; no build runs yet.
		if len(w.active) == 0 {
			hasRuns = false
		}
	}
	if hasRuns {
		w.drainForClean = true
		w.drainMode = max(w.drainMode, mode)
		w.mu.Unlock()
		w.log.Info("holding back new builds to clean builder caches", "used_bytes", used, "limit_bytes", limit)
		w.diskUsed.Store(used)
		return removed
	}
	w.cleaning = true
	w.mu.Unlock()
	defer w.finishCleaningLocked()

	used = w.cleanCachesAndMiseLocked(ctx, root, sizeFn, used, target, mode, now)
	w.diskUsed.Store(used)
	return removed
}

// finishCleaningLocked clears cleaning/drainForClean flags and wakes held-back builds.
func (w *Worker) finishCleaningLocked() {
	w.mu.Lock()
	w.cleaning = false
	w.drainForClean = false
	w.drainMode = cleanLimit
	close(w.cleanDoneCh)
	w.cleanDoneCh = make(chan struct{})
	w.mu.Unlock()
}

// maybeDrainClean runs pending cache cleanup once the last active build exits.
func (w *Worker) maybeDrainClean(ctx context.Context) {
	// cleanMu comes first, so that the end of another cleanup cannot let builds
	// start while this one still removes caches.
	w.cleanMu.Lock()
	defer w.cleanMu.Unlock()
	w.mu.Lock()
	if !w.drainForClean || len(w.active) > 0 || len(w.starting) > 0 {
		w.mu.Unlock()
		return
	}
	w.cleaning = true
	mode := w.drainMode
	w.mu.Unlock()
	defer w.finishCleaningLocked()

	root, err := os.OpenRoot(w.dir)
	if err != nil {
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
		return
	}
	used = w.cleanCachesAndMiseLocked(ctx, root, sizeFn, used, target, mode, w.now())
	w.diskUsed.Store(used)
}

func (w *Worker) cleanCachesAndMiseLocked(ctx context.Context, root *os.Root, sizeFn func(context.Context, string) int64, used, target int64, mode cleanMode, now time.Time) int64 {
	needMore := func() bool {
		return mode == cleanAll || used > target || (mode == cleanFree && w.freeLow())
	}

	// Step 4: caches in tier order.
	for _, ct := range cacheTargets {
		if !needMore() || ctx.Err() != nil {
			break
		}
		full := filepath.Join(w.dir, filepath.FromSlash(ct.rel))
		before := sizeFn(ctx, full)
		if before == 0 {
			if _, err := root.Lstat(ct.rel); err != nil {
				continue
			}
		}
		if err := clearDirNoFollow(ctx, root, ct.rel, ct.chmodDirs); err == nil {
			after := sizeFn(ctx, full)
			freed := max(int64(0), before-after)
			used = max(0, used-freed)
		}
	}

	if !needMore() || ctx.Err() != nil {
		return used
	}

	// Caches of tools that are not listed above. Nothing that a build needs to
	// start lives directly in .cache, except the tools installed by go and cargo.
	if entries, err := readRootDir(root, ".cache"); err == nil {
		for _, e := range entries {
			if !needMore() || ctx.Err() != nil {
				break
			}
			if n := e.Name(); n == "go" || n == "cargo" {
				continue
			}
			rel := path.Join(".cache", e.Name())
			before := sizeFn(ctx, filepath.Join(w.dir, filepath.FromSlash(rel)))
			if err := removeTreeNoFollow(ctx, root, rel, true); err == nil {
				used = max(0, used-before)
			}
		}
	}

	if !needMore() || ctx.Err() != nil {
		return used
	}

	// Step 5: installed mise tools not used for 30 days, oldest last use first.
	cutoff := now.Add(-miseUnusedAge).UnixMilli()
	tools := w.listUnusedMiseTools(root, cutoff)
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
	return used
}

type copyCandidate struct {
	key      string
	lastUsed int64
}

func (w *Worker) seedMissingMeta(root *os.Root, nowMS int64) {
	changed := false
	w.mu.Lock()
	if entries, err := readRootDir(root, "builds"); err == nil {
		for _, e := range entries {
			name := e.Name()
			if buildproto.ValidateWorkKey(name) != nil || e.Type()&os.ModeSymlink != 0 || !e.IsDir() {
				continue
			}
			if _, ok := w.diskMeta.CopyUsed[name]; !ok {
				w.diskMeta.CopyUsed[name] = nowMS
				changed = true
			}
		}
	}
	if ids := scanMiseToolIDs(root); len(ids) > 0 {
		for _, id := range ids {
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

func (w *Worker) listCopyCandidates(root *os.Root, extraProtect string, ageCutoff int64, onlyExpired bool) []copyCandidate {
	entries, err := readRootDir(root, "builds")
	if err != nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	protected := w.protectedKeysLocked(extraProtect)
	var out []copyCandidate
	for _, e := range entries {
		name := e.Name()
		if buildproto.ValidateWorkKey(name) != nil || protected[name] || w.removing[name] {
			continue
		}
		if e.Type()&os.ModeSymlink != 0 || !e.IsDir() {
			continue
		}
		lastUsed := w.diskMeta.CopyUsed[name]
		if onlyExpired && (lastUsed <= 0 || lastUsed > ageCutoff) {
			continue
		}
		out = append(out, copyCandidate{key: name, lastUsed: lastUsed})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].lastUsed != out[j].lastUsed {
			return out[i].lastUsed < out[j].lastUsed
		}
		return out[i].key < out[j].key
	})
	return out
}

func (w *Worker) partitionCopyCandidates(root *os.Root, extraProtect string, skip map[string]bool) (finished, idle []copyCandidate) {
	entries, err := readRootDir(root, "builds")
	if err != nil {
		return nil, nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	protected := w.protectedKeysLocked(extraProtect)
	for _, e := range entries {
		name := e.Name()
		if buildproto.ValidateWorkKey(name) != nil || protected[name] || w.removing[name] || skip[name] {
			continue
		}
		if e.Type()&os.ModeSymlink != 0 || !e.IsDir() {
			continue
		}
		cand := copyCandidate{key: name, lastUsed: w.diskMeta.CopyUsed[name]}
		// Without a busy-key snapshot from the runner, treat unknown copies conservatively as idle.
		if !w.hasBusyKeys || w.busyKeys[name] {
			idle = append(idle, cand)
		} else {
			finished = append(finished, cand)
		}
	}
	sortFn := func(list []copyCandidate) {
		sort.Slice(list, func(i, j int) bool {
			if list[i].lastUsed != list[j].lastUsed {
				return list[i].lastUsed < list[j].lastUsed
			}
			return list[i].key < list[j].key
		})
	}
	sortFn(finished)
	sortFn(idle)
	return finished, idle
}

func (w *Worker) tryReserveCopyRemoval(key, extraProtect string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	protected := w.protectedKeysLocked(extraProtect)
	if protected[key] || w.removing[key] {
		return false
	}
	w.removing[key] = true
	return true
}

func (w *Worker) releaseCopyRemoval(key string) {
	w.mu.Lock()
	delete(w.removing, key)
	close(w.removeDoneCh)
	w.removeDoneCh = make(chan struct{})
	w.mu.Unlock()
}

func (w *Worker) cleanTmpLeftovers(ctx context.Context, root *os.Root, sizeFn func(context.Context, string) int64) int64 {
	entries, err := readRootDir(root, "tmp")
	if err != nil {
		return 0
	}
	var freed int64
	for _, e := range entries {
		if ctx.Err() != nil {
			break
		}
		name := e.Name()
		w.mu.Lock()
		busy := w.activeTmp[name]
		w.mu.Unlock()
		if busy {
			continue
		}
		rel := path.Join("tmp", name)
		sz := sizeFn(ctx, filepath.Join(w.dir, filepath.FromSlash(rel)))
		if err := removeTreeNoFollow(ctx, root, rel, true); err == nil {
			freed += sz
		}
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

func scanMiseToolIDs(root *os.Root) []string {
	installsRel := ".local/share/mise/installs"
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
			out = append(out, toolName+"/"+vName)
		}
	}
	return out
}

func (w *Worker) listUnusedMiseTools(root *os.Root, cutoff int64) []miseToolCandidate {
	ids := scanMiseToolIDs(root)
	if len(ids) == 0 {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []miseToolCandidate
	for _, id := range ids {
		lastUsed, ok := w.diskMeta.MiseUsed[id]
		if !ok || lastUsed <= 0 || lastUsed > cutoff {
			continue
		}
		toolName, ver, ok := strings.Cut(id, "/")
		if !ok {
			continue
		}
		out = append(out, miseToolCandidate{
			id:       id,
			toolDir:  path.Join(".local/share/mise/installs", toolName),
			version:  ver,
			rel:      path.Join(".local/share/mise/installs", toolName, ver),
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

func (w *Worker) touchMiseTools(setupCmd, command string) {
	root, err := os.OpenRoot(w.dir)
	if err != nil {
		return
	}
	defer root.Close()
	ids := scanMiseToolIDs(root)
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
		toolName, _, _ := strings.Cut(id, "/")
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

func (w *Worker) removeBuildCopy(workKey string) error {
	if err := buildproto.ValidateWorkKey(workKey); err != nil {
		return err
	}
	root, err := os.OpenRoot(w.dir)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := removeTreeNoFollow(context.Background(), root, path.Join("builds", workKey), true); err != nil {
		return err
	}
	w.dropCopyMeta(workKey)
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
