package repo

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

const (
	maxWorktreeMetaBytes = 64 << 10
	maxWorktreeKeyLen    = 64
	issueIDSuffixLen     = 12
)

// WorktreeMeta binds a working copy folder in work/ to its issue, repository,
// and branch from a file stored outside the working copy.
type WorktreeMeta struct {
	IssueID       string   `json:"issue_id,omitempty"`
	IssueKey      string   `json:"issue_key,omitempty"`
	FormerKeys    []string `json:"former_keys,omitempty"`
	RepoID        string   `json:"repo_id,omitempty"`
	RepoName      string   `json:"repo_name,omitempty"`
	Branch        string   `json:"branch,omitempty"`
	DefaultBranch string   `json:"default_branch,omitempty"`
	DefaultOID    string   `json:"default_oid,omitempty"`
	TargetBranch  string   `json:"target_branch,omitempty"`
	TargetOID     string   `json:"target_oid,omitempty"`
	BaseOID       string   `json:"base_oid,omitempty"`
	RemoteOID     string   `json:"remote_oid,omitempty"`
	// HeadOID is the commit whose files the copy holds, apart from what was edited since. The
	// branch in the bare repository can be ahead of it. Empty in records of older runners.
	HeadOID        string `json:"head_oid,omitempty"`
	ReadOnly       bool   `json:"read_only,omitempty"`
	Displaced      bool   `json:"displaced,omitempty"`
	UnpushedReason string `json:"unpushed_reason,omitempty"`
	FinishedAt     int64  `json:"finished_at,omitempty"`
}

// DisplacedWorktree describes a working copy moved aside by Prepare because its
// record was missing or named another repository, issue, or branch while holding
// unpushed work.
type DisplacedWorktree struct {
	WorktreeKey   string
	IssueID       string
	IssueKey      string
	FormerKeys    []string
	RepoID        string
	RepoName      string
	Branch        string
	DefaultBranch string
	BaseOID       string
	RemoteOID     string
	ReadOnly      bool
	Reason        string
	Bytes         int64
	Commits       int
	FinishedAt    int64
	MetaMissing   bool
}

// RepoIdentity returns the stable identity key for a repository: its GitHub ID
// when provided, else its lowercased full name.
func RepoIdentity(githubID int64, repoName string) string {
	if githubID > 0 {
		return "gh:" + strconv.FormatInt(githubID, 10)
	}
	return strings.ToLower(strings.TrimSpace(repoName))
}

func normalizeRepoID(repoID, repoName string) string {
	if strings.HasPrefix(repoID, "gh:") {
		return repoID
	}
	if repoID != "" {
		return strings.ToLower(strings.TrimSpace(repoID))
	}
	return strings.ToLower(strings.TrimSpace(repoName))
}

// SameRepo reports whether two repository identities refer to the same repository.
// A GitHub ID never matches a bare name so upgrades or recreated repos re-verify.
func SameRepo(aID, aName, bID, bName string) bool {
	na := normalizeRepoID(aID, aName)
	nb := normalizeRepoID(bID, bName)
	aGH := strings.HasPrefix(na, "gh:")
	bGH := strings.HasPrefix(nb, "gh:")
	if aGH || bGH {
		return aGH && bGH && na == nb
	}
	if na == "" || nb == "" {
		return false
	}
	return na == nb
}

func issueIDSuffix(issueID string) string {
	raw := issueID
	if len(raw) > issueIDSuffixLen {
		raw = raw[len(raw)-issueIDSuffixLen:]
	}
	safe := raw != ""
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
			safe = false
			break
		}
	}
	if safe {
		return raw
	}
	sum := sha256.Sum256([]byte(issueID))
	return hex.EncodeToString(sum[:6])
}

// neutralIDSuffix returns a 12-character lowercase alphanumeric suffix derived from issueID.
// The fixed 12-character length keeps branch key matching from reading a board key out of
// kura/<suffix> or kura/<suffix>-<n>.
func neutralIDSuffix(issueID string) string {
	raw := issueID
	if len(raw) > issueIDSuffixLen {
		raw = raw[len(raw)-issueIDSuffixLen:]
	}
	if len(raw) == issueIDSuffixLen {
		safe := true
		for i := 0; i < len(raw); i++ {
			c := raw[i]
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
				safe = false
				break
			}
		}
		if safe {
			return strings.ToLower(raw)
		}
	}
	sum := sha256.Sum256([]byte(issueID))
	return hex.EncodeToString(sum[:6])
}

// NeutralJobBranch returns the neutral branch name (kura/<id tail>) for an issue in a public repository.
func NeutralJobBranch(issueID string) string {
	if issueID == "" {
		return ""
	}
	return "kura/" + neutralIDSuffix(issueID)
}

func branchRetrySuffixFor(branch, issueID, issueKey string, formerKeys []string) string {
	if issueID != "" {
		if suf, ok := retrySuffixForBase(branch, NeutralJobBranch(issueID)); ok {
			return suf
		}
	}
	return branchRetrySuffix(branch, issueKey, formerKeys)
}

func branchRetrySuffix(branch, issueKey string, formerKeys []string) string {
	if issueKey != "" {
		if suf, ok := retrySuffixForKey(branch, issueKey); ok {
			return suf
		}
	}
	if num := issueNumberSuffix(issueKey); num != "" {
		for _, fk := range formerKeys {
			cand := fk + "-" + num
			if suf, ok := retrySuffixForKey(branch, cand); ok {
				return suf
			}
		}
	}
	return ""
}

func retrySuffixForKey(branch, key string) (string, bool) {
	return retrySuffixForBase(branch, "kura/"+strings.ToLower(key))
}

func retrySuffixForBase(branch, base string) (string, bool) {
	if base == "" {
		return "", false
	}
	suf, ok := strings.CutPrefix(branch, base+"-")
	if !ok || suf == "" || suf[0] == '0' {
		return "", false
	}
	if len(suf) == 1 && suf[0] == '1' {
		return "", false
	}
	for i := 0; i < len(suf); i++ {
		if suf[i] < '0' || suf[i] > '9' {
			return "", false
		}
	}
	return suf, true
}

// WorktreeKey builds the unique working copy folder name for an issue or talk:
// <KEY>-<last 12 chars of id> (or talk-<last 12 chars of id> when issueKey is empty).
// Numbered retry branches append -<n>; review copies append -review.
func WorktreeKey(issueKey, issueID, branch string, formerKeys []string, review bool) string {
	if issueID == "" {
		if review {
			return issueKey + "-review"
		}
		if suf := branchRetrySuffix(branch, issueKey, formerKeys); suf != "" {
			return issueKey + "-" + suf
		}
		return issueKey
	}
	idPart := issueIDSuffix(issueID)
	prefix := issueKey
	if prefix == "" {
		prefix = "talk"
	}
	tail := ""
	if review {
		tail = "-review"
	} else if suf := branchRetrySuffixFor(branch, issueID, issueKey, formerKeys); suf != "" {
		tail = "-" + suf
	}
	maxPrefix := maxWorktreeKeyLen - 1 - len(idPart) - len(tail)
	if len(prefix) > maxPrefix {
		prefix = strings.TrimRight(prefix[:maxPrefix], "-_")
		if prefix == "" {
			prefix = "w"
		}
	}
	return prefix + "-" + idPart + tail
}

func displacedWorktreeKey(workRoot *os.Root, wtKey string) (string, error) {
	for range 8 {
		var b [4]byte
		if _, err := rand.Read(b[:]); err != nil {
			return "", err
		}
		tail := "-old-" + hex.EncodeToString(b[:])
		base := wtKey
		if len(base)+len(tail) > maxWorktreeKeyLen {
			base = strings.TrimRight(base[:maxWorktreeKeyLen-len(tail)], "-_")
			if base == "" {
				base = "wt"
			}
		}
		cand := base + tail
		if ValidateIssueKey(cand) != nil {
			continue
		}
		if _, err := workRoot.Lstat(cand); errors.Is(err, os.ErrNotExist) {
			return cand, nil
		}
	}
	return "", fmt.Errorf("cannot allocate displaced worktree folder for %s", wtKey)
}

// SetStateDir configures where durable worktree identity records are stored
// (state/worktree-meta/, outside work/ and sync/) and enables cross-process
// locks under state/locks/.
func (m *Manager) SetStateDir(stateDir string) error {
	metaDir := filepath.Join(stateDir, "worktree-meta")
	if err := os.MkdirAll(metaDir, 0o700); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(stateDir, "locks"), 0o700); err != nil {
		return err
	}
	m.mu.Lock()
	m.stateDir = stateDir
	m.mu.Unlock()
	return nil
}

// SetInstance isolates temporary sync repositories, packs, and index files for
// this runner process under sync/run-<instance>/ so two processes sharing sync/
// never delete each other's in-flight temp directories on startup.
func (m *Manager) SetInstance(instance string) {
	m.mu.Lock()
	m.instance = instance
	m.mu.Unlock()
}

func (m *Manager) tempDir() (string, error) {
	m.mu.Lock()
	inst := m.instance
	m.mu.Unlock()
	if inst == "" {
		return m.SyncDir, nil
	}
	dir := filepath.Join(m.SyncDir, "run-"+inst)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return dir, nil
}

// RemoveTempDir removes this process's isolated sync/run-<instance>/ directory.
func (m *Manager) RemoveTempDir() {
	m.mu.Lock()
	inst := m.instance
	m.mu.Unlock()
	if inst == "" {
		return
	}
	_ = RemoveTree(filepath.Join(m.SyncDir, "run-"+inst))
}

func (m *Manager) locksDir() string {
	m.mu.Lock()
	sd := m.stateDir
	m.mu.Unlock()
	if sd == "" {
		return ""
	}
	return filepath.Join(sd, "locks")
}

func (m *Manager) metaDir() string {
	m.mu.Lock()
	sd := m.stateDir
	m.mu.Unlock()
	if sd != "" {
		return filepath.Join(sd, "worktree-meta")
	}
	return filepath.Join(m.SyncDir, ".worktree-meta")
}

func (m *Manager) openMetaRoot(create bool) (*os.Root, error) {
	dir := m.metaDir()
	if create {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
	}
	st, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
		return nil, fmt.Errorf("%w: worktree-meta is not a real directory", ErrTamperedWorktree)
	}
	return os.OpenRoot(dir)
}

func (m *Manager) loadWorktreeMeta(wtKey string) (WorktreeMeta, bool, error) {
	if err := ValidateIssueKey(wtKey); err != nil {
		return WorktreeMeta{}, false, err
	}
	root, err := m.openMetaRoot(false)
	if errors.Is(err, os.ErrNotExist) {
		return WorktreeMeta{}, false, nil
	}
	if err != nil {
		return WorktreeMeta{}, false, err
	}
	defer root.Close()
	raw, err := readFileNoFollowInRoot(root, wtKey+".json", maxWorktreeMetaBytes)
	if errors.Is(err, os.ErrNotExist) {
		return WorktreeMeta{}, false, nil
	}
	if err != nil {
		return WorktreeMeta{}, false, err
	}
	var meta WorktreeMeta
	if err := json.Unmarshal(raw, &meta); err != nil {
		return WorktreeMeta{}, false, err
	}
	return meta, true, nil
}

func (m *Manager) saveWorktreeMeta(wtKey string, meta WorktreeMeta) error {
	if err := ValidateIssueKey(wtKey); err != nil {
		return err
	}
	root, err := m.openMetaRoot(true)
	if err != nil {
		return err
	}
	defer root.Close()
	raw, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	return writeFileAtomicInRoot(root, wtKey+".json", raw, 0o600)
}

// noteWorktreeHead records that the copy now holds the files of oid.
func (m *Manager) noteWorktreeHead(wtKey, oid string) error {
	meta, ok, err := m.loadWorktreeMeta(wtKey)
	if err != nil || !ok || meta.HeadOID == oid {
		return err
	}
	meta.HeadOID = oid
	return m.saveWorktreeMeta(wtKey, meta)
}

// NoteWorktreeBase records the new base commit when a branch without own commits moves forward.
func (m *Manager) NoteWorktreeBase(wtKey, oid string) error {
	if !isHexOID(oid) {
		return nil
	}
	unlockWT := m.lockWorktree(wtKey)
	defer unlockWT()
	meta, ok, err := m.loadWorktreeMeta(wtKey)
	if err != nil || !ok || meta.BaseOID == oid {
		return err
	}
	meta.BaseOID = oid
	return m.saveWorktreeMeta(wtKey, meta)
}

// worktreeHead returns the commit whose files the copy holds, or "" when it is not known.
func (m *Manager) worktreeHead(ctx context.Context, repoPath, wtKey string) (string, error) {
	meta, ok, err := m.loadWorktreeMeta(wtKey)
	if err != nil || !ok || meta.HeadOID == "" {
		return "", err
	}
	oid, ok, err := m.revParseCommit(ctx, repoPath, meta.HeadOID)
	if err != nil || !ok {
		return "", err
	}
	return oid, nil
}

func (m *Manager) removeWorktreeMeta(wtKey string) {
	if ValidateIssueKey(wtKey) != nil {
		return
	}
	root, err := m.openMetaRoot(false)
	if err != nil {
		return
	}
	defer root.Close()
	_ = root.Remove(wtKey + ".json")
}

func metaMatches(meta WorktreeMeta, issueID, repoID, repoName, branch string, readOnly bool) bool {
	if meta.Displaced || meta.ReadOnly != readOnly {
		return false
	}
	if !SameRepo(meta.RepoID, meta.RepoName, repoID, repoName) {
		return false
	}
	if meta.IssueID != issueID {
		return false
	}
	return meta.Branch == branch
}

func (m *Manager) checkWorktreeMetaMatches(wtKey, issueID, repoID, repoName, branch string) error {
	meta, ok, err := m.loadWorktreeMeta(wtKey)
	if err != nil {
		return fmt.Errorf("%w: invalid worktree record: %v", ErrTamperedWorktree, err)
	}
	if !ok {
		return fmt.Errorf("%w: missing worktree record", ErrTamperedWorktree)
	}
	if meta.Displaced {
		return fmt.Errorf("%w: worktree was moved aside", ErrTamperedWorktree)
	}
	if !SameRepo(meta.RepoID, meta.RepoName, repoID, repoName) {
		return fmt.Errorf("%w: worktree belongs to another repository", ErrTamperedWorktree)
	}
	if (issueID != "" || meta.IssueID != "") && meta.IssueID != issueID {
		return fmt.Errorf("%w: worktree belongs to another issue", ErrTamperedWorktree)
	}
	if meta.Branch != branch {
		return fmt.Errorf("%w: worktree belongs to another branch", ErrTamperedWorktree)
	}
	return nil
}

func (m *Manager) lockWorktree(key string) func() {
	m.mu.Lock()
	wm, ok := m.wtLocks[key]
	if !ok {
		wm = &sync.Mutex{}
		m.wtLocks[key] = wm
	}
	m.mu.Unlock()
	wm.Lock()
	var fl *FileLock
	if ld := m.locksDir(); ld != "" {
		if locked, err := LockFile(filepath.Join(ld, "wt-op-"+lockStripe(key)+".lock")); err == nil {
			fl = locked
		}
	}
	return func() {
		fl.Unlock()
		wm.Unlock()
	}
}
