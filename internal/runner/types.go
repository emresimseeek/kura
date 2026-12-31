// Package runner implements the client side of the Kura runner protocol:
// pairing, long polling, per-job program supervision, bounded offline step
// spooling, isolated git operations, and disk cleanup.
package runner

import (
	"github.com/emresimseeek/kura/internal/runner/program"
	"github.com/emresimseeek/kura/internal/runner/repo"
)

// Outcomes accepted by POST /api/v1/runner/jobs/{id}/end.
const (
	OutcomeDone      = "done"
	OutcomeFailed    = "failed"
	OutcomeSignedOut = "signed_out"
	OutcomeLimit     = "limit"
	OutcomeTime      = "time"
	OutcomeStopped   = "stopped"
	OutcomeWaiting   = "waiting"
)

// Project rights levels from the server contract.
const (
	RightsLocal       = "local"
	RightsPullRequest = "pull_request"
	RightsFull        = "full"
)

// Project internet levels from the server contract.
const (
	InternetOff  = "off"
	InternetDocs = "docs"
	InternetRead = "read"
	InternetOpen = "open"
)

// MCPServer is an external documentation MCP server configured by the runner owner.
type MCPServer struct {
	Name string `json:"name"`
	URL  string `json:"url"`
	Key  string `json:"key,omitempty"`
}

// Step kinds accepted by POST /api/v1/runner/jobs/{id}/steps.
const (
	StepText    = "text"
	StepTool    = "tool"
	StepResult  = "result"
	StepMessage = "message"
	StepStatus  = "status"
	StepError   = "error"
)

// PairRequest is sent to POST /api/v1/runner/pair.
type PairRequest struct {
	Code     string `json:"code"`
	Name     string `json:"name"`
	Platform string `json:"platform"`
	Version  string `json:"version"`
}

// PairedRunner is the runner summary returned on pairing.
type PairedRunner struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	MaxJobs int    `json:"max_jobs"`
}

// PairResponse is returned by POST /api/v1/runner/pair.
type PairResponse struct {
	Token  string       `json:"token"`
	Runner PairedRunner `json:"runner"`
}

// RunningJob identifies a job attempt held by this runner.
type RunningJob struct {
	Job     string   `json:"job"`
	Attempt int      `json:"attempt"`
	Holds   []string `json:"holds,omitempty"`
}

// UnpushedWorktree reports a worktree holding local changes or commits not pushed yet.
type UnpushedWorktree struct {
	IssueKey string `json:"issue_key"`
	Branch   string `json:"branch,omitempty"`
	Reason   string `json:"reason"`
	Bytes    int64  `json:"bytes"`
	Commits  int    `json:"commits,omitempty"`
}

// WorktreeAction requests discarding or pushing an unpushed worktree.
type WorktreeAction struct {
	ID       string `json:"id"`
	IssueKey string `json:"issue_key"`
	Branch   string `json:"branch,omitempty"`
	Commits  int    `json:"commits,omitempty"`
	Action   string `json:"action"`
}

// WorktreeActionResult reports the outcome of a WorktreeAction.
type WorktreeActionResult struct {
	OK      bool   `json:"ok"`
	Detail  string `json:"detail,omitempty"`
	HeadSHA string `json:"head_sha,omitempty"`
}

// GitAction requests a program-free git operation (such as following a moved default branch).
type GitAction struct {
	ID            string            `json:"id"`
	Kind          string            `json:"kind"`
	IssueID       string            `json:"issue_id"`
	IssueKey      string            `json:"issue_key"`
	FormerKeys    []string          `json:"former_keys,omitempty"`
	RepoName      string            `json:"repo_name"`
	Private       *bool             `json:"private,omitempty"`
	CloneURL      string            `json:"clone_url"`
	Branch        string            `json:"branch"`
	DefaultBranch string            `json:"default_branch"`
	TargetBranch  string            `json:"target_branch"`
	ExpectedHead  string            `json:"expected_head"`
	TargetSHA     string            `json:"target_sha"`
	OldBaseSHA    string            `json:"old_base_sha,omitempty"`
	SquashBases   []repo.SquashBase `json:"squash_bases,omitempty"`
	AuthorName    string            `json:"author_name"`
	AuthorEmail   string            `json:"author_email"`
}

// GitActionResult reports the outcome of a GitAction.
type GitActionResult struct {
	Status        string   `json:"status"`
	HeadOID       string   `json:"head_oid,omitempty"`
	TargetOID     string   `json:"target_oid,omitempty"`
	ConflictFiles []string `json:"conflict_files,omitempty"`
	Detail        string   `json:"detail,omitempty"`
}

// PollRequest is sent to POST /api/v1/runner/poll.
type PollRequest struct {
	Instance          string                    `json:"instance"`
	Finishing         *bool                     `json:"finishing,omitempty"`
	Version           string                    `json:"version"`
	RestartDue        bool                      `json:"restart_due,omitempty"`
	RestartVersion    string                    `json:"restart_version,omitempty"`
	Platform          string                    `json:"platform"`
	Programs          map[string]program.Status `json:"programs"`
	ProgramsCheckedAt *int64                    `json:"programs_checked_at,omitempty"`
	Running           []RunningJob              `json:"running"`
	Free              int                       `json:"free"`
	DiskUsedBytes     int64                     `json:"disk_used_bytes,omitempty"`
	DiskRunnerBytes   *int64                    `json:"disk_runner_bytes,omitempty"`
	DiskBuildBytes    *int64                    `json:"disk_build_bytes,omitempty"`
	DiskFreeBytes     *int64                    `json:"disk_free_bytes,omitempty"`
	DiskTotalBytes    *int64                    `json:"disk_total_bytes,omitempty"`
	DiskLow           bool                      `json:"disk_low"`
	UnpushedWorktrees []UnpushedWorktree        `json:"unpushed_worktrees"`
	MemoryBytes       int64                     `json:"memory_bytes,omitempty"`
	BuildReady        bool                      `json:"build_ready"`
	InContainer       *bool                     `json:"in_container,omitempty"`
	BrowserReady      bool                      `json:"browser_ready,omitempty"`
}

// DiskSettings holds optional disk limits and an optional one-shot cleanup
// request delivered in PollResponse. Omitted fields leave runner.json or
// default values active.
type DiskSettings struct {
	DiskLimitGB      *int   `json:"disk_limit_gb,omitempty"`
	WorktreeDays     *int   `json:"worktree_days,omitempty"`
	BuildDiskLimitGB *int   `json:"build_disk_limit_gb,omitempty"`
	BuildCopyHours   *int   `json:"build_copy_hours,omitempty"`
	MinFreeGB        *int   `json:"min_free_gb,omitempty"`
	CleanNow         bool   `json:"clean_now,omitempty"`
	CleanRequestID   string `json:"clean_request_id,omitempty"`
}

// PollResponse is returned by POST /api/v1/runner/poll.
type PollResponse struct {
	Jobs            []Job               `json:"jobs"`
	Inputs          []JobInputs         `json:"inputs"`
	Stop            []StopItem          `json:"stop"`
	MaxJobs         int                 `json:"max_jobs"`
	Paused          bool                `json:"paused"`
	BuildPlaces     int                 `json:"build_places,omitempty"`
	BuildOrder      map[string][]string `json:"build_order,omitempty"`
	WorktreeActions []WorktreeAction    `json:"worktree_actions,omitempty"`
	GitActions      []GitAction         `json:"git_actions,omitempty"`
	CheckPrograms   bool                `json:"check_programs,omitempty"`
	CheckRequestID  string              `json:"check_request_id,omitempty"`
	Finishing       bool                `json:"finishing,omitempty"`
	Disk            *DiskSettings       `json:"disk,omitempty"`
}

// JobInputs groups pending messages for a running job.
type JobInputs struct {
	Job   string      `json:"job"`
	Items []InputItem `json:"items"`
}

// InputItem is one message or wake item for a job.
type InputItem struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Text string `json:"text"`
}

// StopItem asks the runner to stop a job.
type StopItem struct {
	Job    string `json:"job"`
	Reason string `json:"reason"`
}

// Job is one piece of work handed out by the server.
type Job struct {
	ID           string      `json:"id"`
	Attempt      int         `json:"attempt"`
	NextSeq      int64       `json:"next_seq,omitempty"`
	Reason       string      `json:"reason"`
	Key          string      `json:"key"`
	MCPURL       string      `json:"mcp_url"`
	Issue        JobIssue    `json:"issue"`
	Project      JobProject  `json:"project"`
	Agent        JobAgent    `json:"agent"`
	Program      string      `json:"program"`
	Model        string      `json:"model"`
	Effort       string      `json:"effort"`
	Instructions string      `json:"instructions"`
	Prompt       string      `json:"prompt"`
	Session      string      `json:"session"`
	Minutes      int         `json:"minutes"`
	Repo         *JobRepo    `json:"repo"`
	MCPServers   []MCPServer `json:"mcp_servers,omitempty"`
	// OwnHome asks for a home, session folders and a build home that no other job of the
	// project uses.
	OwnHome bool `json:"own_home,omitempty"`
}

// JobIssue describes the issue for a job.
type JobIssue struct {
	ID          string   `json:"id"`
	Key         string   `json:"key"`
	FormerKeys  []string `json:"former_keys,omitempty"`
	Title       string   `json:"title"`
	Description string   `json:"description,omitempty"`
	Outside     bool     `json:"outside,omitempty"`
	URL         string   `json:"url"`
}

// JobProject describes project settings relevant to a job.
type JobProject struct {
	ID            string            `json:"id"`
	Key           string            `json:"key"`
	Rights        string            `json:"rights"`
	ReadOnly      bool              `json:"read_only,omitempty"`
	Build         bool              `json:"build"`
	Browser       bool              `json:"browser,omitempty"`
	Coauthor      bool              `json:"coauthor,omitempty"`
	BuildMinutes  int               `json:"build_minutes,omitempty"`
	BuildSetup    string            `json:"build_setup,omitempty"`
	BuildEnv      map[string]string `json:"build_env,omitempty"`
	BuildNetList  bool              `json:"build_net_list,omitempty"`
	BuildNetHosts []string          `json:"build_net_hosts,omitempty"`
	Internet      string            `json:"internet"`
	LeakAllow     []string          `json:"leak_allow,omitempty"`
}

// JobAgent describes the agent identity for a job.
type JobAgent struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	GitName  string `json:"git_name"`
	GitEmail string `json:"git_email"`
}

// JobRepo describes the repository and branch for a job.
type JobRepo struct {
	Name            string            `json:"name"`
	GitHubID        int64             `json:"github_id,omitempty"`
	CloneURL        string            `json:"clone_url"`
	DefaultBranch   string            `json:"default_branch"`
	BaseBranch      string            `json:"base_branch,omitempty"`
	Branch          string            `json:"branch"`
	ReviewBranch    string            `json:"review_branch,omitempty"`
	ReviewPRNumber  int64             `json:"review_pr_number,omitempty"`
	ReviewHeadSHA   string            `json:"review_head_sha,omitempty"`
	MergeDefault    bool              `json:"merge_default,omitempty"`
	Private         *bool             `json:"private,omitempty"`
	ExpectNewBranch bool              `json:"expect_new_branch,omitempty"`
	PushedHeadSHAs  []string          `json:"pushed_head_shas,omitempty"`
	SquashBases     []repo.SquashBase `json:"squash_bases,omitempty"`
}

func (r *JobRepo) isPrivate() bool {
	return r != nil && r.Private != nil && *r.Private
}

func (a GitAction) isPrivate() bool {
	return a.Private != nil && *a.Private
}

// InputsAckRequest is sent to POST /api/v1/runner/jobs/{id}/inputs.
type InputsAckRequest struct {
	Delivered []string `json:"delivered"`
}

// SessionRequest is sent to POST /api/v1/runner/jobs/{id}/session.
type SessionRequest struct {
	Attempt int    `json:"attempt"`
	Session string `json:"session"`
}

// Step is one timeline entry for a job.
type Step struct {
	Seq   int64  `json:"seq"`
	Kind  string `json:"kind"`
	Title string `json:"title"`
	Body  string `json:"body"`
	At    int64  `json:"at"`
	Ms    int64  `json:"ms"`
}

// StepsRequest is sent to POST /api/v1/runner/jobs/{id}/steps.
type StepsRequest struct {
	Attempt int             `json:"attempt"`
	Steps   []Step          `json:"steps"`
	Usage   []program.Usage `json:"usage,omitempty"`
}

// BrainTurnUsage records the token usage of the closing handover and brain turn.
type BrainTurnUsage struct {
	Ran        bool  `json:"ran"`
	Input      int64 `json:"input"`
	CacheWrite int64 `json:"cache_write"`
	CacheRead  int64 `json:"cache_read"`
	Output     int64 `json:"output"`
}

// EndRequest is sent to POST /api/v1/runner/jobs/{id}/end.
type EndRequest struct {
	Attempt            int             `json:"attempt"`
	Outcome            string          `json:"outcome"`
	Detail             string          `json:"detail"`
	WaitCause          string          `json:"wait_cause,omitempty"`
	Until              *int64          `json:"until,omitempty"`
	LastMessages       string          `json:"last_messages,omitempty"`
	Usage              []program.Usage `json:"usage"`
	SessionFull        bool            `json:"session_full,omitempty"`
	BrainTurn          *BrainTurnUsage `json:"brain_turn,omitempty"`
	CommitsCount       *int64          `json:"commits_count,omitempty"`
	FilesChanged       *int64          `json:"files_changed,omitempty"`
	LinesAdded         *int64          `json:"lines_added,omitempty"`
	LinesRemoved       *int64          `json:"lines_removed,omitempty"`
	UnpushedCommits    *int64          `json:"unpushed_commits,omitempty"`
	UnpushedAfterMerge bool            `json:"unpushed_after_merge,omitempty"`
	UnpushedFiles      []string        `json:"unpushed_files,omitempty"`
	UnpushedFilesMore  int             `json:"unpushed_files_more,omitempty"`
	HeadSHA            string          `json:"head_sha,omitempty"`
	PushedHeadSHA      string          `json:"pushed_head_sha,omitempty"`
}

// GitTokenRequest is sent to POST /api/v1/runner/jobs/{id}/git.
type GitTokenRequest struct {
	Attempt int    `json:"attempt"`
	For     string `json:"for"`
	// ThroughServer is set by the client when it asks to push.
	ThroughServer bool `json:"through_server,omitempty"`
}

// GitTokenResponse is returned by POST /api/v1/runner/jobs/{id}/git.
type GitTokenResponse struct {
	Token     string `json:"token"`
	ExpiresAt int64  `json:"expires_at"`
	// PushPath is set when the server passes the push on. Token only reads then.
	PushPath string `json:"push_path,omitempty"`
	// Repo is the repository that a push of a worktree goes to.
	Repo string `json:"repo,omitempty"`
}

// ArtifactsRequest is sent to POST /api/v1/runner/jobs/{id}/artifacts and /artifacts/download.
type ArtifactsRequest struct {
	Attempt  int    `json:"attempt"`
	Repo     string `json:"repo,omitempty"`
	Tag      string `json:"tag,omitempty"`
	RunID    int64  `json:"run_id,omitempty"`
	Workflow string `json:"workflow,omitempty"`
	Name     string `json:"name,omitempty"`
}

// ArtifactRun summarizes the GitHub Actions workflow run for an artifact.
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

// ArtifactInfo describes one GitHub Actions artifact returned by Kura.
type ArtifactInfo struct {
	ID          int64       `json:"id"`
	Name        string      `json:"name"`
	SizeInBytes int64       `json:"size_in_bytes"`
	Expired     bool        `json:"expired"`
	Digest      string      `json:"digest,omitempty"`
	CreatedAt   string      `json:"created_at,omitempty"`
	ExpiresAt   string      `json:"expires_at,omitempty"`
	Run         ArtifactRun `json:"run"`
}

// ArtifactsResponse is returned by POST /api/v1/runner/jobs/{id}/artifacts.
type ArtifactsResponse struct {
	Repo           string         `json:"repo"`
	Tag            string         `json:"tag,omitempty"`
	CommitSHA      string         `json:"commit_sha,omitempty"`
	Artifacts      []ArtifactInfo `json:"artifacts"`
	UnfinishedRuns []ArtifactRun  `json:"unfinished_runs,omitempty"`
	TruncatedRuns  bool           `json:"truncated_runs,omitempty"`
	Message        string         `json:"message,omitempty"`
}

// ArtifactDownloadMeta is decoded from X-Kura-Artifact-Meta on /artifacts/download.
type ArtifactDownloadMeta struct {
	Repo      string       `json:"repo"`
	Tag       string       `json:"tag,omitempty"`
	CommitSHA string       `json:"commit_sha,omitempty"`
	Artifact  ArtifactInfo `json:"artifact"`
	Size      int64        `json:"size"`
	Digest    string       `json:"digest"`
}

// CIRunsRequest is sent to POST /api/v1/runner/jobs/{id}/ci.
type CIRunsRequest struct {
	Attempt     int    `json:"attempt"`
	Repo        string `json:"repo,omitempty"`
	PullRequest int64  `json:"pull_request,omitempty"`
	Commit      string `json:"commit,omitempty"`
	RunID       int64  `json:"run_id,omitempty"`
	JobID       int64  `json:"job_id,omitempty"`
	Workflow    string `json:"workflow,omitempty"`
}

// CIRunPullRequest summarizes the pull request whose head commit was queried.
type CIRunPullRequest struct {
	Number  int64  `json:"number"`
	State   string `json:"state"`
	Draft   bool   `json:"draft,omitempty"`
	HeadSHA string `json:"head_sha"`
	Branch  string `json:"branch,omitempty"`
	Base    string `json:"base,omitempty"`
}

// CIRunStep describes one step inside a CI workflow job.
type CIRunStep struct {
	Number      int    `json:"number"`
	Name        string `json:"name"`
	Status      string `json:"status"`
	Conclusion  string `json:"conclusion,omitempty"`
	StartedAt   string `json:"started_at,omitempty"`
	CompletedAt string `json:"completed_at,omitempty"`
}

// CIRunJob describes one job inside a CI workflow run.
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

// CIRun summarizes one CI workflow run and its latest jobs.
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

// CIRunsResponse is returned by POST /api/v1/runner/jobs/{id}/ci.
type CIRunsResponse struct {
	Repo          string            `json:"repo"`
	PullRequest   *CIRunPullRequest `json:"pull_request,omitempty"`
	CommitSHA     string            `json:"commit_sha,omitempty"`
	Runs          []CIRun           `json:"runs"`
	RunsTotal     int               `json:"runs_total"`
	RunsTruncated bool              `json:"runs_truncated,omitempty"`
	LogsTruncated bool              `json:"logs_truncated,omitempty"`
	Message       string            `json:"message,omitempty"`
	Notice        string            `json:"notice"`
}

// PullRequestRequest is sent to POST /api/v1/runner/jobs/{id}/pull-request.
type PullRequestRequest struct {
	Attempt  int      `json:"attempt"`
	Branch   string   `json:"branch"`
	Head     string   `json:"head"`
	Commits  []string `json:"commits,omitempty"`
	Title    string   `json:"title"`
	Body     string   `json:"body"`
	Explicit *bool    `json:"explicit,omitempty"`
}

// PullRequestResponse is returned by POST /api/v1/runner/jobs/{id}/pull-request.
type PullRequestResponse struct {
	Number int    `json:"number"`
	URL    string `json:"url"`
}

// PathsRequest is sent to POST /api/v1/runner/jobs/{id}/paths.
type PathsRequest struct {
	Attempt      int      `json:"attempt"`
	Paths        []string `json:"paths"`
	CommitsCount *int64   `json:"commits_count,omitempty"`
	FilesChanged *int64   `json:"files_changed,omitempty"`
	LinesAdded   *int64   `json:"lines_added,omitempty"`
	LinesRemoved *int64   `json:"lines_removed,omitempty"`
}

// ScreenshotResponse is returned by POST /api/v1/runner/jobs/{id}/screenshot.
type ScreenshotResponse struct {
	CommentID string `json:"comment_id"`
	FileID    string `json:"file_id"`
	FileURL   string `json:"file_url"`
	Markdown  string `json:"markdown"`
}
