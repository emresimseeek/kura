// Package buildproto defines the wire protocol and path/limit rules shared by
// the Kura runner, the isolated build worker, and the local build MCP server.
package buildproto

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// ProtocolVersion is checked on health and run calls between runner and worker.
const ProtocolVersion = 2

// Socket and sync limits enforced by both sides.
const (
	DefaultWorkerSocket = "/run/kura-build/build.sock"

	MaxFrameBytes           = 256 << 10
	MaxChunkBytes           = 64 << 10
	MaxCommandBytes         = 16 << 10
	MaxSetupBytes           = 16 << 10
	MaxSyncInFiles          = 20000
	MaxSyncInFileBytes      = 50 << 20
	MaxSyncInTotal          = 512 << 20
	MaxSyncOutFiles         = 2000
	MaxSyncOutFileBytes     = 20 << 20
	MaxSyncOutTotal         = 100 << 20
	MaxDeletedFiles         = 500
	MaxOutputBytes          = 4 << 20
	MaxTailBytes            = 16 << 10
	MaxTailLines            = 80
	MaxQueueWaiting         = 20
	MaxBuildPlaces          = 8
	MaxBuildMinutes         = 60
	MaxConcurrentRuns       = 8
	DefaultBuildDiskLimitGB = 15
	MaxBuildDiskLimitGB     = 1000
	DefaultBuildCopyHours   = 24
	MaxBuildCopyHours       = 24 * 365
	DefaultMinFreeGB        = 5
	MaxMinFreeGB            = 500
	DefaultMaxBrowsers      = 2
	MaxBrowsersLimit        = 8
	MaxConcurrentApps       = 8
	MaxConcurrentBrowsers   = 8
	DefaultAppTimeoutSec    = 60
	MaxAppTimeoutSec        = 300
	AppStartExtraSec        = MaxAppTimeoutSec + 120 // build_setup, sending the files, cleaning
	AppPortWait             = 10 * time.Second
	AppIdleTimeout          = 30 * time.Minute
	BrowserIdleTimeout      = 5 * time.Minute
	MaxBrowserRPCBytes      = 1 << 20
)

// StartWait is how long a build may wait on the worker, for running builds and the
// cleaning of the disk, before its own time begins.
func StartWait(timeoutSec int) time.Duration {
	return time.Duration(timeoutSec+60) * time.Second
}

// EffectiveMinFreeBytes resolves the minimum free-space threshold for a volume.
// When manualGB <= 0 (not set by hand), it uses min(5 GiB, 10% of totalBytes).
func EffectiveMinFreeBytes(totalBytes uint64, manualGB int) uint64 {
	if manualGB > 0 {
		return uint64(manualGB) << 30
	}
	def := uint64(DefaultMinFreeGB) << 30
	if totalBytes > 0 {
		if tenPct := totalBytes / 10; tenPct < def {
			return tenPct
		}
	}
	return def
}

var (
	workKeyRe   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	projectIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)
)

var (
	// ErrFrameTooLarge is returned when a frame exceeds MaxFrameBytes.
	ErrFrameTooLarge = errors.New("protocol frame exceeds limit")
	// ErrInvalidPath is returned when a relative path fails safety checks.
	ErrInvalidPath = errors.New("invalid relative path")
	// ErrInvalidWorkKey is returned when a build copy key is unsafe.
	ErrInvalidWorkKey = errors.New("invalid build copy key")
	// ErrInvalidProjectID is returned when a project id is unsafe.
	ErrInvalidProjectID = errors.New("invalid project id")
)

// LockFileNames lists dependency/toolchain lock files whose changes re-trigger build_setup.
var LockFileNames = map[string]bool{
	"go.sum":            true,
	"package-lock.json": true,
	"pnpm-lock.yaml":    true,
	"yarn.lock":         true,
	"bun.lock":          true,
	"bun.lockb":         true,
	"Cargo.lock":        true,
	"uv.lock":           true,
	"poetry.lock":       true,
	"Pipfile.lock":      true,
	"requirements.txt":  true,
	"Gemfile.lock":      true,
	"composer.lock":     true,
	"mise.toml":         true,
	".mise.toml":        true,
	".tool-versions":    true,
}

// ValidateWorkKey validates a build copy folder name (e.g. an issue key).
func ValidateWorkKey(key string) error {
	if !workKeyRe.MatchString(key) || strings.Contains(key, "..") {
		return ErrInvalidWorkKey
	}
	return nil
}

// ownHomePrefix begins the name of a home that a job has for itself. Project IDs never do.
const ownHomePrefix = "own-"

// OwnHomeID names the home of the jobs of one issue or chat that share none with the other jobs
// of their project. The name passes ValidateProjectID.
func OwnHomeID(id string) string {
	if ValidateProjectID(id) != nil || len(ownHomePrefix)+len(id) > 64 {
		sum := sha256.Sum256([]byte(id))
		id = hex.EncodeToString(sum[:16])
	}
	return ownHomePrefix + id
}

// IsOwnHomeID tells whether name was made by OwnHomeID.
func IsOwnHomeID(name string) bool {
	return strings.HasPrefix(name, ownHomePrefix) && ValidateProjectID(name) == nil
}

// ValidateProjectID validates a project folder identifier used to isolate builds.
func ValidateProjectID(id string) error {
	if !projectIDRe.MatchString(id) {
		return ErrInvalidProjectID
	}
	return nil
}

// IsSafeRelPath rejects empty paths, absolute paths, backslashes, traversal,
// control chars, NUL bytes, and any .git segment (including HFS+/NTFS variants).
func IsSafeRelPath(rel string) bool {
	if rel == "" || strings.HasPrefix(rel, "/") || strings.ContainsRune(rel, 0) || strings.ContainsRune(rel, '\\') {
		return false
	}
	if !utf8.ValidString(rel) || len(rel) > 1024 {
		return false
	}
	cleaned := path.Clean(rel)
	if cleaned != rel || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return false
	}
	for _, seg := range strings.Split(rel, "/") {
		if seg == "" || seg == "." || seg == ".." || isDotGitSegment(seg) {
			return false
		}
		for _, r := range seg {
			if r < 0x20 || r == 0x7f {
				return false
			}
		}
	}
	return true
}

// ValidateSymlinkTarget ensures a symlink at rel never resolves outside the repo root.
func ValidateSymlinkTarget(rel, target string) error {
	if !IsSafeRelPath(rel) {
		return ErrInvalidPath
	}
	if target == "" || strings.HasPrefix(target, "/") || strings.ContainsRune(target, 0) || strings.ContainsRune(target, '\\') {
		return fmt.Errorf("symlink %q points outside build copy", rel)
	}
	if len(target) > 1024 || !utf8.ValidString(target) {
		return fmt.Errorf("symlink %q target is invalid", rel)
	}
	base := path.Dir(rel)
	if base == "." {
		base = ""
	}
	resolved := path.Clean(path.Join(base, target))
	if resolved == ".." || strings.HasPrefix(resolved, "../") || strings.HasPrefix(resolved, "/") {
		return fmt.Errorf("symlink %q escapes build copy", rel)
	}
	if isDotGitTarget(resolved) {
		return fmt.Errorf("symlink %q targets .git", rel)
	}
	return nil
}

func isDotGitTarget(resolved string) bool {
	if resolved == "." {
		return false
	}
	for _, seg := range strings.Split(resolved, "/") {
		if isDotGitSegment(seg) {
			return true
		}
	}
	return false
}

func isDotGitSegment(seg string) bool {
	if strings.EqualFold(seg, ".git") {
		return true
	}
	return isHFSDotGit(seg) || isNTFSDotGit(seg)
}

func isHFSDotGit(seg string) bool {
	var b strings.Builder
	for _, r := range seg {
		if isHFSIgnorable(r) {
			continue
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String() == ".git"
}

func isHFSIgnorable(r rune) bool {
	switch {
	case r >= 0x200c && r <= 0x200f:
		return true
	case r >= 0x202a && r <= 0x202e:
		return true
	case r >= 0x206a && r <= 0x206f:
		return true
	case r == 0xfeff:
		return true
	case r == 0x00ad || r == 0x034f || r == 0x115f || r == 0x1160 || r == 0x17b4 || r == 0x17b5:
		return true
	case r >= 0x180b && r <= 0x180d:
		return true
	case r >= 0x2060 && r <= 0x2064:
		return true
	case r >= 0xfe00 && r <= 0xfe0f:
		return true
	case r >= 0xe0100 && r <= 0xe01ef:
		return true
	}
	return false
}

func isNTFSDotGit(seg string) bool {
	s := strings.ToLower(seg)
	if i := strings.IndexByte(s, ':'); i >= 0 {
		s = s[:i]
	}
	s = strings.TrimRight(s, ". ")
	if s == ".git" {
		return true
	}
	if strings.HasPrefix(s, "git~") {
		rest := s[4:]
		if rest != "" {
			allDigits := true
			for _, r := range rest {
				if r < '0' || r > '9' {
					allDigits = false
					break
				}
			}
			if allDigits {
				return true
			}
		}
	}
	return false
}

// SetupHash hashes build_setup together with sorted lockfile (path, oid) pairs.
func SetupHash(setupCmd string, lockFiles map[string]string) string {
	h := sha256.New()
	h.Write([]byte("cmd\x00"))
	h.Write([]byte(setupCmd))
	h.Write([]byte("\x00locks\x00"))
	keys := make([]string, 0, len(lockFiles))
	for k := range lockFiles {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		h.Write([]byte(k))
		h.Write([]byte("="))
		h.Write([]byte(lockFiles[k]))
		h.Write([]byte("\x00"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// WriteFrame writes a length-prefixed JSON frame with a hard cap.
func WriteFrame(w io.Writer, v any) error {
	return WriteFrameLimit(w, v, MaxFrameBytes)
}

// WriteFrameLimit writes a length-prefixed JSON frame capped at maxBytes.
func WriteFrameLimit(w io.Writer, v any, maxBytes int) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if maxBytes <= 0 {
		maxBytes = MaxFrameBytes
	}
	if len(raw) > maxBytes {
		return ErrFrameTooLarge
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(raw)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	_, err = w.Write(raw)
	return err
}

// ReadFrame reads a length-prefixed JSON frame, rejecting oversized payloads.
func ReadFrame(r io.Reader, out any) error {
	return ReadFrameLimit(r, out, MaxFrameBytes)
}

// ReadFrameLimit reads a length-prefixed JSON frame capped at maxBytes.
func ReadFrameLimit(r io.Reader, out any, maxBytes int) error {
	if maxBytes <= 0 {
		maxBytes = MaxFrameBytes
	}
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return err
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if n == 0 || int(n) > maxBytes {
		return ErrFrameTooLarge
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return err
	}
	return json.Unmarshal(buf, out)
}

// FileEntry describes a file or symlink streamed over the runner-worker socket.
// Mode is one of "100644", "100755", or "120000".
type FileEntry struct {
	Path   string `json:"path"`
	Mode   string `json:"mode"`
	Size   int64  `json:"size,omitempty"`
	Target string `json:"target,omitempty"` // symlink target when mode == "120000"
}

// BuildCopyRef identifies one build copy inside a project's isolated directory.
type BuildCopyRef struct {
	ProjectID string `json:"project_id"`
	WorkKey   string `json:"work_key"`
}

// WorkerMsg is the envelope sent between runner and build worker.
type WorkerMsg struct {
	Type string `json:"type"`

	// Health / Clean request and response fields.
	Protocol         int            `json:"protocol,omitempty"`
	OK               bool           `json:"ok,omitempty"`
	Version          string         `json:"version,omitempty"`
	DiskUsed         int64          `json:"disk_used,omitempty"`
	DiskFree         int64          `json:"disk_free,omitempty"`
	DiskTotal        int64          `json:"disk_total,omitempty"`
	Active           int            `json:"active,omitempty"`
	BrowserReady     bool           `json:"browser_ready,omitempty"`
	BuildDiskLimitGB int            `json:"build_disk_limit_gb,omitempty"`
	BuildCopyHours   int            `json:"build_copy_hours,omitempty"`
	MinFreeGB        int            `json:"min_free_gb,omitempty"`
	HasBusyKeys      bool           `json:"has_busy_keys,omitempty"`
	BusyCopies       []BuildCopyRef `json:"busy_copies,omitempty"`
	RemovedCopies    []BuildCopyRef `json:"removed_copies,omitempty"`
	CleanAll         bool           `json:"clean_all,omitempty"` // also what is below the limits

	// Run / Cancel / Remove request fields.
	ID          string            `json:"id,omitempty"`
	ProjectID   string            `json:"project_id,omitempty"`
	WorkKey     string            `json:"work_key,omitempty"`
	Command     string            `json:"command,omitempty"`
	Env         map[string]string `json:"env,omitempty"`
	TimeoutSec  int               `json:"timeout_sec,omitempty"`
	SetupCmd    string            `json:"setup_cmd,omitempty"`
	RunSetup    bool              `json:"run_setup,omitempty"`
	FullSync    bool              `json:"full_sync,omitempty"`
	IsolateCopy bool              `json:"isolate_copy,omitempty"`
	ProxyURL    string            `json:"proxy_url,omitempty"`
	Deleted     []string          `json:"deleted,omitempty"`
	Copies      []BuildCopyRef    `json:"copies,omitempty"`
	Homes       []string          `json:"homes,omitempty"` // own homes, with the answer to list
	Manifest    []FileManifest    `json:"manifest,omitempty"`

	// Streaming file/output chunks.
	File *FileEntry `json:"file,omitempty"`
	Data []byte     `json:"data,omitempty"`

	// Optional wait reason sent via MsgStatus while a build waits on the worker.
	WaitReason string `json:"wait_reason,omitempty"`

	// Result fields.
	ExitCode   int   `json:"exit_code,omitempty"`
	DurationMS int64 `json:"duration_ms,omitempty"`
	TimedOut   bool  `json:"timed_out,omitempty"`
	Canceled   bool  `json:"canceled,omitempty"`
	SetupRan   bool  `json:"setup_ran,omitempty"`
	SetupOK    bool  `json:"setup_ok,omitempty"`
	NeedFull   bool  `json:"need_full,omitempty"`
	// Synced says in the answer to app_start that the files had all arrived.
	Synced bool   `json:"synced,omitempty"`
	Error  string `json:"error,omitempty"`
	// App and browser fields.
	Port           int           `json:"port,omitempty"`
	URL            string        `json:"url,omitempty"`
	Title          string        `json:"title,omitempty"`
	Width          int           `json:"width,omitempty"`
	Height         int           `json:"height,omitempty"`
	Theme          string        `json:"theme,omitempty"`
	Steps          []BrowserStep `json:"steps,omitempty"`
	FullPage       bool          `json:"full_page,omitempty"`
	Selector       string        `json:"selector,omitempty"`
	Format         string        `json:"format,omitempty"`
	ReadMode       string        `json:"read_mode,omitempty"`
	Text           string        `json:"text,omitempty"`
	ConsoleErrors  int           `json:"console_errors,omitempty"`
	CompletedSteps int           `json:"completed_steps,omitempty"`
	ImageMIME      string        `json:"image_mime,omitempty"`
	ImageWidth     int           `json:"image_width,omitempty"`
	ImageHeight    int           `json:"image_height,omitempty"`
	ProxyAddr      string        `json:"proxy_addr,omitempty"`
	ProxyUser      string        `json:"proxy_user,omitempty"`
	ProxyPass      string        `json:"proxy_pass,omitempty"`
}

// BrowserStep describes one step sent to browser_act.
type BrowserStep struct {
	Action    string `json:"action"`
	Selector  string `json:"selector,omitempty"`
	Text      string `json:"text,omitempty"`
	Key       string `json:"key,omitempty"`
	Value     string `json:"value,omitempty"`
	Clear     bool   `json:"clear,omitempty"`
	X         int    `json:"x,omitempty"`
	Y         int    `json:"y,omitempty"`
	TimeoutMS int    `json:"timeout_ms,omitempty"`
}

// FileManifest records pre-run (path, oid) pairs for diffing on the worker.
type FileManifest struct {
	Path   string `json:"path"`
	Mode   string `json:"mode"`
	SHA256 string `json:"sha256"`
}

// Worker message types.
const (
	MsgHealth    = "health"
	MsgRun       = "run"
	MsgFileStart = "file_start"
	MsgFileData  = "file_data"
	MsgFileEnd   = "file_end"
	MsgRunStart  = "run_start"
	MsgCancel    = "cancel"
	MsgRemove    = "remove"
	// MsgRemoveHome removes an own home with all in it. A builder that does not know it keeps the home.
	MsgRemoveHome   = "remove_home"
	MsgList         = "list"
	MsgClean        = "clean"
	MsgStatus       = "status"
	MsgOutput       = "output"
	MsgSyncStart    = "sync_start"
	MsgSyncDelete   = "sync_delete"
	MsgDone         = "done"
	MsgError        = "error"
	MsgNeedFull     = "need_full"
	MsgAppStart     = "app_start"
	MsgAppReady     = "app_ready"
	MsgAppStop      = "app_stop"
	MsgBrowserOpen  = "browser_open"
	MsgBrowserAct   = "browser_act"
	MsgBrowserLook  = "browser_look"
	MsgBrowserRead  = "browser_read"
	MsgBrowserClose = "browser_close"
)

// Wait reasons carried by MsgStatus, JobRPCResponse, and QueueEntry while a build waits on the worker.
const (
	WaitCleaningDisk = "cleaning_disk"
	WaitRemovingCopy = "removing_copy"
)

// ArtifactRun summarizes a GitHub Actions workflow run for runner MCP responses.
type ArtifactRun struct {
	ID           int64  `json:"id"`
	Name         string `json:"name"`
	WorkflowPath string `json:"workflow_path"`
	Event        string `json:"event"`
	HeadBranch   string `json:"head_branch"`
	HeadSHA      string `json:"head_sha"`
	Status       string `json:"status"`
	Conclusion   string `json:"conclusion"`
	RunNumber    int64  `json:"run_number,omitempty"`
	RunAttempt   int    `json:"run_attempt,omitempty"`
	CreatedAt    string `json:"created_at,omitempty"`
}

// ArtifactEntry describes one GitHub Actions artifact for runner MCP responses.
type ArtifactEntry struct {
	ID          int64       `json:"id"`
	Name        string      `json:"name"`
	SizeInBytes int64       `json:"size_in_bytes"`
	Expired     bool        `json:"expired"`
	Digest      string      `json:"digest,omitempty"`
	CreatedAt   string      `json:"created_at,omitempty"`
	ExpiresAt   string      `json:"expires_at,omitempty"`
	Run         ArtifactRun `json:"run"`
}

// UnpackedArtifactFile summarizes one file unpacked into the job's working copy.
type UnpackedArtifactFile struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// CIRunPullRequest summarizes a pull request queried for CI runs.
type CIRunPullRequest struct {
	Number  int64  `json:"number"`
	State   string `json:"state"`
	Draft   bool   `json:"draft,omitempty"`
	HeadSHA string `json:"head_sha"`
	Branch  string `json:"branch,omitempty"`
	Base    string `json:"base,omitempty"`
}

// CIRunStep describes one step inside a GitHub Actions workflow job.
type CIRunStep struct {
	Number      int    `json:"number"`
	Name        string `json:"name"`
	Status      string `json:"status"`
	Conclusion  string `json:"conclusion,omitempty"`
	StartedAt   string `json:"started_at,omitempty"`
	CompletedAt string `json:"completed_at,omitempty"`
}

// CIRunJob describes one job inside a GitHub Actions workflow run.
type CIRunJob struct {
	ID                  int64       `json:"id"`
	Name                string      `json:"name"`
	Status              string      `json:"status"`
	Conclusion          string      `json:"conclusion,omitempty"`
	RunAttempt          int         `json:"run_attempt,omitempty"`
	CreatedAt           string      `json:"created_at,omitempty"`
	StartedAt           string      `json:"started_at,omitempty"`
	CompletedAt         string      `json:"completed_at,omitempty"`
	URL                 string      `json:"url,omitempty"`
	Steps               []CIRunStep `json:"steps"`
	StepsTotal          int         `json:"steps_total"`
	StepsTruncated      bool        `json:"steps_truncated,omitempty"`
	FailureLog          string      `json:"failure_log,omitempty"`
	FailureLogTruncated bool        `json:"failure_log_truncated,omitempty"`
	FailureLogError     string      `json:"failure_log_error,omitempty"`
}

// CIRun summarizes one GitHub Actions workflow run and its latest jobs.
type CIRun struct {
	ID            int64      `json:"id"`
	Name          string     `json:"name"`
	WorkflowPath  string     `json:"workflow_path,omitempty"`
	Event         string     `json:"event"`
	HeadBranch    string     `json:"head_branch,omitempty"`
	HeadSHA       string     `json:"head_sha"`
	Status        string     `json:"status"`
	Conclusion    string     `json:"conclusion,omitempty"`
	RunNumber     int64      `json:"run_number,omitempty"`
	RunAttempt    int        `json:"run_attempt,omitempty"`
	CreatedAt     string     `json:"created_at,omitempty"`
	RunStartedAt  string     `json:"run_started_at,omitempty"`
	UpdatedAt     string     `json:"updated_at,omitempty"`
	URL           string     `json:"url,omitempty"`
	Jobs          []CIRunJob `json:"jobs"`
	JobsTotal     int        `json:"jobs_total"`
	JobsTruncated bool       `json:"jobs_truncated,omitempty"`
	JobsError     string     `json:"jobs_error,omitempty"`
}

// JobRPCRequest is sent from kura build-mcp to the runner's per-job socket.
type JobRPCRequest struct {
	Token          string        `json:"token"`
	Method         string        `json:"method"`
	Command        string        `json:"command,omitempty"`
	TimeoutMinutes int           `json:"timeout_minutes,omitempty"`
	TimeoutSeconds int           `json:"timeout_seconds,omitempty"`
	WaitSeconds    int           `json:"wait_seconds,omitempty"`
	BuildID        string        `json:"build_id,omitempty"`
	From           int           `json:"from,omitempty"`
	Lines          int           `json:"lines,omitempty"`
	Port           int           `json:"port,omitempty"`
	URL            string        `json:"url,omitempty"`
	Width          int           `json:"width,omitempty"`
	Height         int           `json:"height,omitempty"`
	Theme          string        `json:"theme,omitempty"`
	Steps          []BrowserStep `json:"steps,omitempty"`
	FullPage       bool          `json:"full_page,omitempty"`
	Selector       string        `json:"selector,omitempty"`
	Format         string        `json:"format,omitempty"`
	ReadMode       string        `json:"read_mode,omitempty"`
	Shots          []string      `json:"shots,omitempty"`
	Text           string        `json:"text,omitempty"`
	Repo           string        `json:"repo,omitempty"`
	Tag            string        `json:"tag,omitempty"`
	RunID          int64         `json:"run_id,omitempty"`
	Workflow       string        `json:"workflow,omitempty"`
	ArtifactName   string        `json:"artifact_name,omitempty"`
	Dest           string        `json:"dest,omitempty"`
	Overwrite      bool          `json:"overwrite,omitempty"`
	PullRequest    int64         `json:"pull_request,omitempty"`
	Commit         string        `json:"commit,omitempty"`
	JobID          int64         `json:"job_id,omitempty"`
	Jobs           bool          `json:"jobs,omitempty"`
}

// JobRPCResponse is returned from the runner's per-job socket to kura build-mcp.
type JobRPCResponse struct {
	OK                 bool                   `json:"ok"`
	Error              string                 `json:"error,omitempty"`
	BuildID            string                 `json:"build_id,omitempty"`
	State              string                 `json:"state,omitempty"`
	StillRunning       bool                   `json:"still_running,omitempty"`
	WaitReason         string                 `json:"wait_reason,omitempty"`
	Position           int                    `json:"position,omitempty"`
	ExitCode           *int                   `json:"exit_code,omitempty"`
	DurationMS         int64                  `json:"duration_ms,omitempty"`
	TimedOut           bool                   `json:"timed_out,omitempty"`
	OutputTail         string                 `json:"output_tail,omitempty"`
	TotalLines         int                    `json:"total_lines,omitempty"`
	From               int                    `json:"from,omitempty"`
	NextFrom           int                    `json:"next_from,omitempty"`
	Lines              []string               `json:"lines,omitempty"`
	Truncated          bool                   `json:"truncated,omitempty"`
	Message            string                 `json:"message,omitempty"`
	KeptFiles          []string               `json:"kept_files,omitempty"`
	Queue              []QueueEntry           `json:"queue,omitempty"`
	BuildPlaces        int                    `json:"build_places,omitempty"`
	Port               int                    `json:"port,omitempty"`
	URL                string                 `json:"url,omitempty"`
	Title              string                 `json:"title,omitempty"`
	ConsoleErrors      int                    `json:"console_errors,omitempty"`
	CompletedSteps     int                    `json:"completed_steps,omitempty"`
	Text               string                 `json:"text,omitempty"`
	ShotID             string                 `json:"shot_id,omitempty"`
	ImageData          []byte                 `json:"image_data,omitempty"`
	ImageMIME          string                 `json:"image_mime,omitempty"`
	ImageWidth         int                    `json:"image_width,omitempty"`
	ImageHeight        int                    `json:"image_height,omitempty"`
	ImageBytes         int                    `json:"image_bytes,omitempty"`
	CommentID          string                 `json:"comment_id,omitempty"`
	FileID             string                 `json:"file_id,omitempty"`
	FileURL            string                 `json:"file_url,omitempty"`
	Markdown           string                 `json:"markdown,omitempty"`
	Repo               string                 `json:"repo,omitempty"`
	Tag                string                 `json:"tag,omitempty"`
	CommitSHA          string                 `json:"commit_sha,omitempty"`
	Digest             string                 `json:"digest,omitempty"`
	Artifacts          []ArtifactEntry        `json:"artifacts,omitempty"`
	ArtifactsTotal     int                    `json:"artifacts_total,omitempty"`
	ArtifactsTruncated bool                   `json:"artifacts_truncated,omitempty"`
	UnfinishedRuns     []ArtifactRun          `json:"unfinished_runs,omitempty"`
	TruncatedRuns      bool                   `json:"truncated_runs,omitempty"`
	Artifact           *ArtifactEntry         `json:"artifact,omitempty"`
	Files              []UnpackedArtifactFile `json:"files,omitempty"`
	FilesTotal         int                    `json:"files_total,omitempty"`
	FilesTruncated     bool                   `json:"files_truncated,omitempty"`
	TotalBytes         int64                  `json:"total_bytes,omitempty"`
	PullRequest        *CIRunPullRequest      `json:"pull_request,omitempty"`
	Runs               []CIRun                `json:"runs,omitempty"`
	RunsTotal          int                    `json:"runs_total,omitempty"`
	RunsTruncated      bool                   `json:"runs_truncated,omitempty"`
	LogsTruncated      bool                   `json:"logs_truncated,omitempty"`
	Notice             string                 `json:"notice,omitempty"`
}

// QueueEntry describes one build in the runner queue.
type QueueEntry struct {
	ID         string `json:"id"`
	IssueKey   string `json:"issue_key"`
	ProjectKey string `json:"project_key"`
	Command    string `json:"command"`
	State      string `json:"state"`
	Position   int    `json:"position"`
	QueuedAt   int64  `json:"queued_at"`
	StartedAt  *int64 `json:"started_at,omitempty"`
	WaitReason string `json:"wait_reason,omitempty"`
	Message    string `json:"message,omitempty"`
}
