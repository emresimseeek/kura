package runner

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/runner/program"
)

var safeJobIDRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

// jobState persists durable non-secret state for one job across restarts.
// Runner tokens, API keys, and git tokens are never stored here.
type jobState struct {
	JobID            string      `json:"job_id"`
	Attempt          int         `json:"attempt"`
	IssueID          string      `json:"issue_id,omitempty"`
	IssueKey         string      `json:"issue_key"`
	WorktreeKey      string      `json:"worktree_key,omitempty"`
	RepoID           string      `json:"repo_id,omitempty"`
	RepoName         string      `json:"repo_name,omitempty"`
	CloneURL         string      `json:"clone_url,omitempty"`
	DefaultBranch    string      `json:"default_branch,omitempty"`
	Branch           string      `json:"branch,omitempty"`
	BaseOID          string      `json:"base_oid,omitempty"`
	RemoteOID        string      `json:"remote_oid,omitempty"`
	LastPushedOID    string      `json:"last_pushed_oid,omitempty"`
	PushedHeadSHA    string      `json:"pushed_head_sha,omitempty"`
	CreatedCommits   []string    `json:"created_commits,omitempty"`
	PRNumber         int         `json:"pr_number,omitempty"`
	PRURL            string      `json:"pr_url,omitempty"`
	PRTitle          string      `json:"pr_title,omitempty"`
	PRBody           string      `json:"pr_body,omitempty"`
	PRHasTitle       bool        `json:"pr_has_title,omitempty"`
	PRHasBody        bool        `json:"pr_has_body,omitempty"`
	LastSentPRTitle  string      `json:"last_sent_pr_title,omitempty"`
	LastSentPRBody   string      `json:"last_sent_pr_body,omitempty"`
	Session          string      `json:"session,omitempty"`
	SessionSynced    string      `json:"session_synced,omitempty"`
	LastAgentText    string      `json:"last_agent_text,omitempty"`
	NextSeq          int64       `json:"next_seq"`
	SentInputs       []string    `json:"sent_inputs,omitempty"`
	DeliveredInputs  []string    `json:"delivered_inputs,omitempty"`
	PendingInputsAck []string    `json:"pending_inputs_ack,omitempty"`
	PendingEnd       *EndRequest `json:"pending_end,omitempty"`
	MinimalEndTried  bool        `json:"minimal_end_tried,omitempty"`
	UpdatedAt        int64       `json:"updated_at"`
	FinishedAt       int64       `json:"finished_at,omitempty"`
}

// transcriptRef identifies one program transcript associated with a worktree.
type transcriptRef struct {
	Program   string `json:"program"`
	SessionID string `json:"session_id"`
}

// worktreeRecord tracks a working copy across jobs for merge conflict state and cleanup.
type worktreeRecord struct {
	IssueID           string              `json:"issue_id,omitempty"`
	IssueKey          string              `json:"issue_key"`
	FormerKeys        []string            `json:"former_keys,omitempty"`
	WorktreeKey       string              `json:"worktree_key,omitempty"`
	ProjectID         string              `json:"project_id,omitempty"`
	RepoID            string              `json:"repo_id,omitempty"`
	RepoName          string              `json:"repo_name"`
	Branch            string              `json:"branch"`
	DefaultBranch     string              `json:"default_branch"`
	BaseOID           string              `json:"base_oid,omitempty"`
	RemoteOID         string              `json:"remote_oid,omitempty"`
	PushedHeadSHA     string              `json:"pushed_head_sha,omitempty"`
	MergeSecondParent string              `json:"merge_second_parent,omitempty"`
	ConflictBranch    string              `json:"conflict_branch,omitempty"`
	ConflictFiles     []string            `json:"conflict_files,omitempty"`
	ConflictState     map[string]string   `json:"conflict_state,omitempty"`
	ConflictRenames   map[string][]string `json:"conflict_renames,omitempty"`
	LastJobID         string              `json:"last_job_id,omitempty"`
	Review            bool                `json:"review,omitempty"`
	Displaced         bool                `json:"displaced,omitempty"`
	FinishedAt        int64               `json:"finished_at"`
	UnpushedReason    string              `json:"unpushed_reason,omitempty"`
	UnpushedBytes     int64               `json:"unpushed_bytes,omitempty"`
	UnpushedCommits   int                 `json:"unpushed_commits,omitempty"`
	Transcripts       []transcriptRef     `json:"transcripts,omitempty"`
}

func (w worktreeRecord) storageKey() string {
	if w.WorktreeKey != "" {
		return w.WorktreeKey
	}
	return w.IssueKey
}

func (w worktreeRecord) isReview() bool {
	return w.Review || (w.WorktreeKey != "" && strings.HasSuffix(w.WorktreeKey, "-review"))
}

func (w worktreeRecord) lockKey() string {
	if w.Displaced {
		return ""
	}
	if w.IssueID != "" {
		return "issue:" + w.IssueID
	}
	return w.IssueKey
}

func validateJobID(id string) error {
	if id == "" || id == "." || id == ".." || !safeJobIDRe.MatchString(id) {
		return fmt.Errorf("invalid job id %q", id)
	}
	return nil
}

func jobStatePath(stateDir, jobID string) (string, error) {
	if err := validateJobID(jobID); err != nil {
		return "", err
	}
	return filepath.Join(stateDir, jobID+".json"), nil
}

func jobSpoolPath(stateDir, jobID string) (string, error) {
	if err := validateJobID(jobID); err != nil {
		return "", err
	}
	return filepath.Join(stateDir, jobID+".spool"), nil
}

func loadJobState(stateDir, jobID string) (jobState, bool, error) {
	p, err := jobStatePath(stateDir, jobID)
	if err != nil {
		return jobState{}, false, err
	}
	raw, err := readFileNoSymlink(p, 2<<20)
	if errors.Is(err, os.ErrNotExist) {
		return jobState{}, false, nil
	}
	if err != nil {
		return jobState{}, false, err
	}
	var st jobState
	if err := json.Unmarshal(raw, &st); err != nil {
		return jobState{}, false, err
	}
	return st, true, nil
}

func saveJobState(stateDir string, st jobState) error {
	p, err := jobStatePath(stateDir, st.JobID)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return writeFileAtomic(p, raw, 0o600)
}

func removeJobState(stateDir, jobID string) {
	if p, err := jobStatePath(stateDir, jobID); err == nil {
		_ = os.Remove(p)
	}
	if p, err := jobSpoolPath(stateDir, jobID); err == nil {
		_ = os.Remove(p)
	}
}

func listJobStates(stateDir string) ([]jobState, error) {
	entries, err := os.ReadDir(stateDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []jobState
	for _, e := range entries {
		name := e.Name()
		if filepath.Ext(name) != ".json" || name == "worktrees.json" || name == "disk_settings.json" || name == "repo_gc.json" || name == "build_copies.json" || name == "proxy_block.json" || name == "session_usage.json" {
			continue
		}
		id := name[:len(name)-len(".json")]
		if validateJobID(id) != nil {
			continue
		}
		st, ok, err := loadJobState(stateDir, id)
		if err != nil || !ok {
			continue
		}
		out = append(out, st)
	}
	return out, nil
}

func worktreesPath(stateDir string) string {
	return filepath.Join(stateDir, "worktrees.json")
}

var errWorktreesInvalidJSON = errors.New("invalid worktrees json")

func loadWorktrees(stateDir string) (map[string]worktreeRecord, error) {
	raw, err := readFileNoSymlink(worktreesPath(stateDir), 4<<20)
	if errors.Is(err, os.ErrNotExist) {
		return make(map[string]worktreeRecord), nil
	}
	if err != nil {
		return nil, err
	}
	var list map[string]worktreeRecord
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("%w: %w", errWorktreesInvalidJSON, err)
	}
	if list == nil {
		list = make(map[string]worktreeRecord)
	}
	return list, nil
}

func saveWorktrees(stateDir string, list map[string]worktreeRecord) error {
	raw, err := json.Marshal(list)
	if err != nil {
		return err
	}
	return writeFileAtomic(worktreesPath(stateDir), raw, 0o600)
}

const maxSeenCleanIDs = 64

type diskSettingsState struct {
	Remote       DiskSettings `json:"remote,omitempty"`
	HasRemote    bool         `json:"has_remote,omitempty"`
	SeenCleanIDs []string     `json:"seen_clean_ids,omitempty"`
	SeenCheckIDs []string     `json:"seen_check_ids,omitempty"`
}

func diskSettingsStatePath(stateDir string) string {
	return filepath.Join(stateDir, "disk_settings.json")
}

func loadDiskSettingsStateErr(stateDir string) (diskSettingsState, error) {
	raw, err := readFileNoSymlink(diskSettingsStatePath(stateDir), 64<<10)
	if errors.Is(err, os.ErrNotExist) {
		return diskSettingsState{}, nil
	}
	if err != nil {
		return diskSettingsState{}, err
	}
	var st diskSettingsState
	if err := json.Unmarshal(raw, &st); err != nil {
		return diskSettingsState{}, err
	}
	st.Remote, _ = sanitizeRemoteDiskSettings(st.Remote)
	if len(st.SeenCleanIDs) > maxSeenCleanIDs {
		st.SeenCleanIDs = st.SeenCleanIDs[len(st.SeenCleanIDs)-maxSeenCleanIDs:]
	}
	if len(st.SeenCheckIDs) > maxSeenCleanIDs {
		st.SeenCheckIDs = st.SeenCheckIDs[len(st.SeenCheckIDs)-maxSeenCleanIDs:]
	}
	return st, nil
}

func loadDiskSettingsState(stateDir string) diskSettingsState {
	st, err := loadDiskSettingsStateErr(stateDir)
	if err != nil {
		return diskSettingsState{}
	}
	return st
}

func saveDiskSettingsState(stateDir string, st diskSettingsState) error {
	if len(st.SeenCleanIDs) > maxSeenCleanIDs {
		st.SeenCleanIDs = st.SeenCleanIDs[len(st.SeenCleanIDs)-maxSeenCleanIDs:]
	}
	if len(st.SeenCheckIDs) > maxSeenCleanIDs {
		st.SeenCheckIDs = st.SeenCheckIDs[len(st.SeenCheckIDs)-maxSeenCleanIDs:]
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return writeFileAtomic(diskSettingsStatePath(stateDir), raw, 0o600)
}

func repoGCStatePath(stateDir string) string {
	return filepath.Join(stateDir, "repo_gc.json")
}

func loadRepoGCState(stateDir string) map[string]int64 {
	raw, err := readFileNoSymlink(repoGCStatePath(stateDir), 256<<10)
	if err != nil {
		return map[string]int64{}
	}
	var out map[string]int64
	if json.Unmarshal(raw, &out) != nil || out == nil {
		return map[string]int64{}
	}
	return out
}

func saveRepoGCState(stateDir string, st map[string]int64) error {
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return writeFileAtomic(repoGCStatePath(stateDir), raw, 0o600)
}

const maxSessionUsageEntries = 512

type sessionUsageEntry struct {
	Usage     []program.Usage `json:"usage"`
	UpdatedAt int64           `json:"updated_at"`
}

func sessionUsageStatePath(stateDir string) string {
	return filepath.Join(stateDir, "session_usage.json")
}

func loadSessionUsageState(stateDir string) map[string]sessionUsageEntry {
	raw, err := readFileNoSymlink(sessionUsageStatePath(stateDir), 4<<20)
	if err != nil {
		return map[string]sessionUsageEntry{}
	}
	var out map[string]sessionUsageEntry
	if json.Unmarshal(raw, &out) != nil || out == nil {
		return map[string]sessionUsageEntry{}
	}
	return out
}

func saveSessionUsageState(stateDir string, st map[string]sessionUsageEntry) error {
	if len(st) > maxSessionUsageEntries {
		keys := make([]string, 0, len(st))
		for k := range st {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool {
			if st[keys[i]].UpdatedAt != st[keys[j]].UpdatedAt {
				return st[keys[i]].UpdatedAt < st[keys[j]].UpdatedAt
			}
			return keys[i] < keys[j]
		})
		for _, k := range keys[:len(st)-maxSessionUsageEntries] {
			delete(st, k)
		}
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return writeFileAtomic(sessionUsageStatePath(stateDir), raw, 0o600)
}

type proxyBlockState struct {
	Status     int    `json:"status"`
	Since      int64  `json:"since"`
	GaveUpAt   int64  `json:"gave_up_at"`
	LimitHours int    `json:"limit_hours"`
	Message    string `json:"message"`
}

func proxyBlockStatePath(stateDir string) string {
	return filepath.Join(stateDir, "proxy_block.json")
}

func formatProxyBlockMessage(status int, since time.Time, limitHours int) string {
	dur := fmt.Sprintf("%d hours", limitHours)
	if limitHours == 1 {
		dur = "1 hour"
	}
	return fmt.Sprintf(
		"something in front of Kura (a proxy, CDN or firewall) answered %d for %s since %s; stopped sending requests to avoid looping. Fix the proxy, CDN or firewall (or let the runner reach Kura directly, see docs/runner.md), then restart kura runner (or set proxy_retry_hours to 0 in runner.json to never give up).",
		status, dur, since.UTC().Format(time.RFC3339),
	)
}

func loadProxyBlockState(stateDir string) (proxyBlockState, bool) {
	raw, err := readFileNoSymlink(proxyBlockStatePath(stateDir), 64<<10)
	if err != nil {
		return proxyBlockState{}, false
	}
	var st proxyBlockState
	if json.Unmarshal(raw, &st) != nil {
		return proxyBlockState{}, false
	}
	if st.Message == "" && st.Status != 0 {
		st.Message = formatProxyBlockMessage(st.Status, time.UnixMilli(st.Since), st.LimitHours)
	}
	return st, st.Message != ""
}

func saveProxyBlockState(stateDir string, st proxyBlockState) error {
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return writeFileAtomic(proxyBlockStatePath(stateDir), raw, 0o600)
}

func removeProxyBlockState(stateDir string) {
	_ = os.Remove(proxyBlockStatePath(stateDir))
}

func readFileNoSymlink(path string, maxBytes int64) ([]byte, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if st.Mode()&os.ModeSymlink != 0 || !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", filepath.Base(path))
	}
	if maxBytes > 0 && st.Size() > maxBytes {
		return nil, fmt.Errorf("%s exceeds size limit", filepath.Base(path))
	}
	return os.ReadFile(path)
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(mode); err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	ok = true
	return nil
}
