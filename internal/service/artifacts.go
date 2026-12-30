package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/files"
	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/store"
)

const (
	// MaxArtifactArchiveBytes caps the downloaded compressed zip archive size.
	MaxArtifactArchiveBytes int64 = 64 << 20
	// MaxArtifactUnpackedBytes caps total uncompressed bytes across all files in an artifact.
	MaxArtifactUnpackedBytes int64 = 256 << 20
	// MaxArtifactFiles caps the number of regular files unpacked from an artifact archive.
	MaxArtifactFiles       = 1000
	maxArtifactRunsPerTag  = 20
	maxArtifactNameLen     = 256
	maxArtifactTagLen      = 256
	maxArtifactRepoLen     = 200
	maxArtifactWorkflowLen = 256
)

// RunnerArtifactsInput selects the workflow run (by tag or run_id) and optional
// artifact name and repository for a running job.
type RunnerArtifactsInput struct {
	Attempt  int64  `json:"attempt"`
	Repo     string `json:"repo,omitempty"`
	Tag      string `json:"tag,omitempty"`
	RunID    int64  `json:"run_id,omitempty"`
	Workflow string `json:"workflow,omitempty"`
	Name     string `json:"name,omitempty"`
}

// RunnerArtifactRun summarizes the GitHub Actions workflow run that owns an artifact.
type RunnerArtifactRun struct {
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

// RunnerArtifact describes one GitHub Actions artifact safe for a job to inspect or download.
type RunnerArtifact struct {
	ID          int64             `json:"id"`
	Name        string            `json:"name"`
	SizeInBytes int64             `json:"size_in_bytes"`
	Expired     bool              `json:"expired"`
	Digest      string            `json:"digest,omitempty"`
	CreatedAt   string            `json:"created_at,omitempty"`
	ExpiresAt   string            `json:"expires_at,omitempty"`
	Run         RunnerArtifactRun `json:"run"`
}

// RunnerArtifactsOutput is returned by POST /runner/jobs/{id}/artifacts.
type RunnerArtifactsOutput struct {
	Repo           string              `json:"repo"`
	Tag            string              `json:"tag,omitempty"`
	CommitSHA      string              `json:"commit_sha,omitempty"`
	Artifacts      []RunnerArtifact    `json:"artifacts"`
	UnfinishedRuns []RunnerArtifactRun `json:"unfinished_runs,omitempty"`
	TruncatedRuns  bool                `json:"truncated_runs,omitempty"`
	Message        string              `json:"message,omitempty"`
}

// RunnerArtifactDownload holds a verified artifact archive stored in a temporary
// file until the caller streams it out and closes it.
type RunnerArtifactDownload struct {
	Repo      string         `json:"repo"`
	Tag       string         `json:"tag,omitempty"`
	CommitSHA string         `json:"commit_sha,omitempty"`
	Artifact  RunnerArtifact `json:"artifact"`
	Size      int64          `json:"size"`
	Digest    string         `json:"digest"`

	file *files.Held
}

// Read reads bytes from the verified archive file.
func (d *RunnerArtifactDownload) Read(p []byte) (int, error) {
	return d.file.Read(p)
}

// Close closes and removes the temporary archive file.
func (d *RunnerArtifactDownload) Close() error {
	if d == nil || d.file == nil {
		return nil
	}
	h := d.file
	d.file = nil
	return h.Close()
}

func artifactRunSummary(wr github.WorkflowRun) RunnerArtifactRun {
	return RunnerArtifactRun{
		ID:           wr.ID,
		Name:         wr.Name,
		WorkflowPath: wr.Path,
		Event:        wr.Event,
		HeadBranch:   wr.HeadBranch,
		HeadSHA:      wr.HeadSHA,
		Status:       wr.Status,
		Conclusion:   wr.Conclusion,
		RunNumber:    wr.RunNumber,
		RunAttempt:   wr.RunAttempt,
		CreatedAt:    wr.CreatedAt,
	}
}

func artifactSummary(a github.Artifact, wr github.WorkflowRun) RunnerArtifact {
	return RunnerArtifact{
		ID:          a.ID,
		Name:        a.Name,
		SizeInBytes: a.SizeInBytes,
		Expired:     a.Expired,
		Digest:      a.Digest,
		CreatedAt:   a.CreatedAt,
		ExpiresAt:   a.ExpiresAt,
		Run:         artifactRunSummary(wr),
	}
}

func hasControlChars(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func validateArtifactsInput(in *RunnerArtifactsInput, needName bool) error {
	if in.Attempt < 1 {
		return invalid("attempt must be positive")
	}
	in.Repo = strings.TrimSpace(in.Repo)
	in.Tag = strings.TrimSpace(in.Tag)
	in.Workflow = strings.TrimSpace(in.Workflow)
	in.Name = strings.TrimSpace(in.Name)
	if in.RunID < 0 {
		return invalid("run_id must be positive")
	}
	if (in.Tag == "") == (in.RunID == 0) {
		return invalid("Give either tag or run_id, not both")
	}
	if len(in.Repo) > maxArtifactRepoLen || hasControlChars(in.Repo) {
		return invalid("repo is not valid")
	}
	if len(in.Tag) > maxArtifactTagLen || hasControlChars(in.Tag) {
		return invalid("tag is not valid")
	}
	if len(in.Workflow) > maxArtifactWorkflowLen || hasControlChars(in.Workflow) {
		return invalid("workflow is not valid")
	}
	if len(in.Name) > maxArtifactNameLen || hasControlChars(in.Name) {
		return invalid("artifact name is not valid")
	}
	if needName && in.Name == "" {
		return invalid("artifact name is required")
	}
	return nil
}

func isSafeWorkflowPath(raw string) bool {
	p := strings.TrimSpace(raw)
	if p == "" || strings.ContainsRune(p, 0) || strings.ContainsRune(p, '\\') || strings.HasPrefix(p, "/") {
		return false
	}
	if !strings.HasPrefix(p, ".github/workflows/") {
		return false
	}
	for seg := range strings.SplitSeq(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

func isAllowedArtifactRun(run github.WorkflowRun, repoExternalID int64) (bool, string) {
	if repoExternalID <= 0 {
		return false, "repository identity is missing"
	}
	if run.Event != "push" && run.Event != "workflow_dispatch" {
		return false, fmt.Sprintf("event %q is not allowed (only push and workflow_dispatch)", run.Event)
	}
	if run.Repository == nil || run.Repository.ID <= 0 || run.Repository.ID != repoExternalID {
		return false, "run repository does not match the project repository"
	}
	if run.HeadRepository == nil || run.HeadRepository.ID <= 0 || run.HeadRepository.ID != repoExternalID {
		return false, "run head repository does not match the project repository"
	}
	if !isSafeWorkflowPath(run.Path) {
		return false, "run workflow path is missing or invalid"
	}
	return true, ""
}

func isAllowedArtifact(art github.Artifact, runID, repoExternalID int64) bool {
	if art.ID <= 0 || repoExternalID <= 0 || runID <= 0 || art.WorkflowRun == nil {
		return false
	}
	return art.WorkflowRun.ID == runID &&
		art.WorkflowRun.RepositoryID > 0 && art.WorkflowRun.RepositoryID == repoExternalID &&
		art.WorkflowRun.HeadRepositoryID > 0 && art.WorkflowRun.HeadRepositoryID == repoExternalID
}

func matchWorkflowFilter(runPath, filter string) bool {
	f := strings.TrimPrefix(strings.TrimSpace(filter), "./")
	if f == "" {
		return true
	}
	if runPath == f {
		return true
	}
	if !strings.Contains(f, "/") && path.Base(runPath) == f {
		return true
	}
	return false
}

func (s *Service) loadProjectRepoTarget(ctx context.Context, q *store.Q, p Project, repoName, feature string) (jobGitTarget, error) {
	var row struct {
		RepoID         string  `db:"repo_id"`
		WorkspaceID    string  `db:"workspace_id"`
		ExternalID     int64   `db:"external_id"`
		RepoName       string  `db:"repo_name"`
		DefaultBranch  string  `db:"default_branch"`
		Branch         *string `db:"branch"`
		AccountID      *string `db:"account_id"`
		AccountKind    *string `db:"account_kind"`
		AccountState   *string `db:"account_state"`
		InstallationID *int64  `db:"installation_id"`
		MissingRaw     *string `db:"missing_permissions"`
		PermissionsURL *string `db:"permissions_url"`
	}
	err := q.Get(ctx, &row, `SELECT gr.id AS repo_id, gr.workspace_id, gr.external_id, gr.name AS repo_name,
		gr.default_branch, gr.branch, gr.account_id,
		ga.kind AS account_kind, ga.state AS account_state, ga.installation_id,
		ga.missing_permissions, ga.permissions_url
		FROM project_repos pr
		JOIN git_repos gr ON gr.id = pr.repo_id
		LEFT JOIN git_accounts ga ON ga.id = gr.account_id
		WHERE pr.project_id = ? AND pr.enabled AND (
			LOWER(gr.name) = LOWER(?)
			OR EXISTS (SELECT 1 FROM git_repo_names gn WHERE gn.repo_id = gr.id AND LOWER(gn.name) = LOWER(?))
		)`, p.ID, repoName, repoName)
	if store.NotFound(err) {
		return jobGitTarget{}, fail(http.StatusNotFound, "not_found", "This project does not follow that repository")
	}
	if err != nil {
		return jobGitTarget{}, err
	}
	if row.WorkspaceID != p.WorkspaceID {
		return jobGitTarget{}, errForbidden
	}
	if row.AccountID == nil {
		return jobGitTarget{}, errGitAccount
	}
	if deref(row.AccountKind) != "app" {
		return jobGitTarget{}, fail(http.StatusConflict, "git_no_access", feature+" require a connected GitHub App")
	}
	if row.InstallationID == nil {
		return jobGitTarget{}, fail(http.StatusConflict, "git_sign_in", "The GitHub App is not installed")
	}
	if deref(row.AccountState) == "paused" {
		return jobGitTarget{}, fail(http.StatusConflict, "git_no_access", "The GitHub App installation is suspended")
	}
	return jobGitTarget{
		RepoID:         row.RepoID,
		ExternalID:     row.ExternalID,
		RepoName:       row.RepoName,
		DefaultBranch:  firstNonEmpty(deref(row.Branch), row.DefaultBranch),
		AccountID:      *row.AccountID,
		AccountKind:    deref(row.AccountKind),
		AccountState:   deref(row.AccountState),
		InstallationID: row.InstallationID,
		MissingPerms:   fromJSON[[]string](deref(row.MissingRaw)),
		PermissionsURL: row.PermissionsURL,
	}, nil
}

func (s *Service) resolveJobArtifactRepo(ctx context.Context, ra RunnerActor, jobID string, attempt int64, repoName string) (jobGitTarget, error) {
	var (
		target  jobGitTarget
		stopped bool
	)
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		j, err := s.lockRunnerJob(ctx, q, ra, jobID, &attempt, false)
		if err != nil {
			return err
		}
		if j.State != jobRunning && !(j.State == jobQueued && j.HandedAt != nil) {
			return errRunnerStopped
		}
		allowed, _, is, p, _, err := s.jobAccessOK(ctx, q, ra.RunnerID, ra.UserID, j)
		if err != nil {
			return err
		}
		if !allowed {
			if err := s.endJobRow(ctx, q, systemActor, j, jobCanceled, "Access or setup changed", true); err != nil {
				return err
			}
			stopped = true
			return nil
		}
		if j.TalkID != nil || j.IssueID == nil {
			return fail(http.StatusForbidden, "forbidden", "Artifacts are only available for issue jobs")
		}
		if readOnly, err := jobIsReadOnly(ctx, q, j); err != nil {
			return err
		} else if readOnly {
			return fail(http.StatusForbidden, "forbidden", "Artifacts are only available for jobs that write code")
		}
		if repoName == "" {
			target, _, err = s.loadJobGitTarget(ctx, q, p, j, is)
			if err != nil {
				return err
			}
		} else {
			target, err = s.loadProjectRepoTarget(ctx, q, p, repoName, "Artifacts")
			if err != nil {
				return err
			}
		}
		if target.ExternalID <= 0 {
			return fail(http.StatusConflict, "git_no_access", "The repository identity is missing")
		}
		return nil
	})
	if err != nil {
		return jobGitTarget{}, err
	}
	if stopped {
		return jobGitTarget{}, errRunnerStopped
	}
	return target, nil
}

func (s *Service) resolveArtifactRuns(ctx context.Context, target jobGitTarget, in RunnerArtifactsInput) (client *github.Client, commitSHA string, runs []github.WorkflowRun, truncated bool, err error) {
	perms := map[string]string{"actions": "read"}
	if in.Tag != "" {
		perms["contents"] = "read"
	}
	tok, err := s.mintRepoToken(ctx, gitRepo{
		ID:         target.RepoID,
		ExternalID: target.ExternalID,
		Name:       target.RepoName,
		AccountID:  &target.AccountID,
	}, perms)
	if err != nil {
		return nil, "", nil, false, err
	}
	client = s.github().Token(tok)

	if in.RunID > 0 {
		run, err := client.WorkflowRunByID(ctx, target.RepoName, in.RunID)
		if github.KindOf(err) == github.Gone {
			return nil, "", nil, false, fail(http.StatusNotFound, "not_found", fmt.Sprintf("Workflow run %d was not found in %s", in.RunID, target.RepoName))
		}
		if err != nil {
			return nil, "", nil, false, s.asked(ctx, target.AccountID, err)
		}
		if ok, reason := isAllowedArtifactRun(run, target.ExternalID); !ok {
			return nil, "", nil, false, fail(http.StatusForbidden, "forbidden", fmt.Sprintf("Workflow run %d is not allowed: %s", run.ID, reason))
		}
		if in.Workflow != "" && !matchWorkflowFilter(run.Path, in.Workflow) {
			return nil, "", nil, false, fail(http.StatusForbidden, "forbidden", fmt.Sprintf("Workflow run %d does not match workflow %q", run.ID, in.Workflow))
		}
		if run.Status != "completed" {
			return nil, "", nil, false, fail(http.StatusConflict, "wrong_state", fmt.Sprintf("Workflow run %d has not finished yet (status: %s)", run.ID, firstNonEmpty(run.Status, "unknown")))
		}
		return client, run.HeadSHA, []github.WorkflowRun{run}, false, nil
	}

	tagRef, err := client.TagRef(ctx, target.RepoName, in.Tag)
	if err != nil {
		return nil, "", nil, false, s.asked(ctx, target.AccountID, err)
	}
	if tagRef == nil {
		return nil, "", nil, false, fail(http.StatusNotFound, "not_found", fmt.Sprintf("Tag %q was not found in %s", in.Tag, target.RepoName))
	}
	if tagRef.CommitSHA == "" {
		return nil, "", nil, false, fail(http.StatusNotFound, "not_found", fmt.Sprintf("Tag %q does not point to a commit in %s", in.Tag, target.RepoName))
	}
	allRuns, err := client.WorkflowRunsForSHA(ctx, target.RepoName, tagRef.CommitSHA)
	if err != nil {
		return nil, "", nil, false, s.asked(ctx, target.AccountID, err)
	}
	for _, wr := range allRuns {
		if ok, _ := isAllowedArtifactRun(wr, target.ExternalID); !ok {
			continue
		}
		if !matchWorkflowFilter(wr.Path, in.Workflow) {
			continue
		}
		runs = append(runs, wr)
	}
	if len(runs) == 0 {
		return nil, "", nil, false, fail(http.StatusNotFound, "not_found", fmt.Sprintf("No push or workflow_dispatch workflow run from %s was found for tag %q", target.RepoName, in.Tag))
	}
	slices.SortFunc(runs, func(a, b github.WorkflowRun) int {
		aTag := a.HeadBranch == in.Tag
		bTag := b.HeadBranch == in.Tag
		if aTag != bTag {
			if aTag {
				return -1
			}
			return 1
		}
		ta, _ := time.Parse(time.RFC3339, a.CreatedAt)
		tb, _ := time.Parse(time.RFC3339, b.CreatedAt)
		if !ta.Equal(tb) {
			if ta.After(tb) {
				return -1
			}
			return 1
		}
		switch {
		case a.ID > b.ID:
			return -1
		case a.ID < b.ID:
			return 1
		default:
			return 0
		}
	})
	if len(runs) > maxArtifactRunsPerTag {
		runs = runs[:maxArtifactRunsPerTag]
		truncated = true
	}
	return client, tagRef.CommitSHA, runs, truncated, nil
}

// RunnerListArtifacts lists safe GitHub Actions artifacts for a running job's
// own project repository (by tag or run_id).
func (s *Service) RunnerListArtifacts(ctx context.Context, ra RunnerActor, jobID string, in RunnerArtifactsInput) (RunnerArtifactsOutput, error) {
	if err := validateArtifactsInput(&in, false); err != nil {
		return RunnerArtifactsOutput{}, err
	}
	target, err := s.resolveJobArtifactRepo(ctx, ra, jobID, in.Attempt, in.Repo)
	if err != nil {
		return RunnerArtifactsOutput{}, err
	}
	client, commitSHA, runs, truncated, err := s.resolveArtifactRuns(ctx, target, in)
	if err != nil {
		return RunnerArtifactsOutput{}, err
	}
	if in.Tag != "" && in.Workflow != "" && runs[0].Status != "completed" {
		return RunnerArtifactsOutput{}, fail(http.StatusConflict, "wrong_state", fmt.Sprintf("Workflow run %d for tag %q has not finished yet (status: %s)", runs[0].ID, in.Tag, firstNonEmpty(runs[0].Status, "unknown")))
	}

	out := RunnerArtifactsOutput{
		Repo:          target.RepoName,
		Tag:           in.Tag,
		CommitSHA:     commitSHA,
		Artifacts:     []RunnerArtifact{},
		TruncatedRuns: truncated,
	}
	var completedCount int
	for _, run := range runs {
		if run.Status != "completed" {
			out.UnfinishedRuns = append(out.UnfinishedRuns, artifactRunSummary(run))
			continue
		}
		completedCount++
		arts, err := client.WorkflowRunArtifacts(ctx, target.RepoName, run.ID)
		if err != nil {
			return RunnerArtifactsOutput{}, s.asked(ctx, target.AccountID, err)
		}
		for _, a := range arts {
			if !isAllowedArtifact(a, run.ID, target.ExternalID) {
				continue
			}
			if in.Name != "" && a.Name != in.Name {
				continue
			}
			out.Artifacts = append(out.Artifacts, artifactSummary(a, run))
		}
	}
	if completedCount == 0 && len(out.UnfinishedRuns) > 0 {
		first := out.UnfinishedRuns[0]
		return RunnerArtifactsOutput{}, fail(http.StatusConflict, "wrong_state", fmt.Sprintf("Workflow run %d for tag %q has not finished yet (status: %s)", first.ID, in.Tag, firstNonEmpty(first.Status, "unknown")))
	}
	if len(out.UnfinishedRuns) > 0 {
		out.Message = fmt.Sprintf("%d matching workflow run(s) have not finished yet", len(out.UnfinishedRuns))
	}
	return out, nil
}

// RunnerDownloadArtifact verifies repository/run/artifact safety, archive size,
// and digest, then returns a temporary zip file ready to stream to the runner.
func (s *Service) RunnerDownloadArtifact(ctx context.Context, ra RunnerActor, jobID string, in RunnerArtifactsInput) (*RunnerArtifactDownload, error) {
	if err := validateArtifactsInput(&in, true); err != nil {
		return nil, err
	}
	target, err := s.resolveJobArtifactRepo(ctx, ra, jobID, in.Attempt, in.Repo)
	if err != nil {
		return nil, err
	}
	client, commitSHA, runs, _, err := s.resolveArtifactRuns(ctx, target, in)
	if err != nil {
		return nil, err
	}
	if in.Tag != "" && in.Workflow != "" && runs[0].Status != "completed" {
		return nil, fail(http.StatusConflict, "wrong_state", fmt.Sprintf("Workflow run %d for tag %q has not finished yet (status: %s)", runs[0].ID, in.Tag, firstNonEmpty(runs[0].Status, "unknown")))
	}

	var (
		chosenRun       *github.WorkflowRun
		chosenArtifact  *github.Artifact
		firstUnfinished *github.WorkflowRun
		sawDisallowed   bool
	)
	for i := range runs {
		run := &runs[i]
		if run.Status != "completed" {
			if firstUnfinished == nil {
				firstUnfinished = run
			}
			continue
		}
		arts, err := client.WorkflowRunArtifacts(ctx, target.RepoName, run.ID)
		if err != nil {
			return nil, s.asked(ctx, target.AccountID, err)
		}
		var best *github.Artifact
		for j := range arts {
			a := &arts[j]
			if a.Name != in.Name {
				continue
			}
			if !isAllowedArtifact(*a, run.ID, target.ExternalID) {
				sawDisallowed = true
				continue
			}
			if best == nil || a.ID > best.ID {
				best = a
			}
		}
		if best != nil {
			chosenRun = run
			chosenArtifact = best
			break
		}
	}
	if chosenArtifact == nil {
		if sawDisallowed {
			return nil, fail(http.StatusForbidden, "forbidden", fmt.Sprintf("Artifact %q does not belong to this repository's workflow run", in.Name))
		}
		if firstUnfinished != nil {
			return nil, fail(http.StatusConflict, "wrong_state", fmt.Sprintf("Workflow run %d has not finished yet (status: %s)", firstUnfinished.ID, firstNonEmpty(firstUnfinished.Status, "unknown")))
		}
		if in.RunID > 0 {
			return nil, fail(http.StatusNotFound, "not_found", fmt.Sprintf("Artifact %q was not found in workflow run %d (it may be missing or expired)", in.Name, in.RunID))
		}
		return nil, fail(http.StatusNotFound, "not_found", fmt.Sprintf("Artifact %q was not found for tag %q (it may be missing or expired)", in.Name, in.Tag))
	}
	if chosenArtifact.Expired {
		return nil, fail(http.StatusGone, "expired", fmt.Sprintf("Artifact %q in workflow run %d has expired", chosenArtifact.Name, chosenRun.ID))
	}
	if chosenArtifact.SizeInBytes > MaxArtifactArchiveBytes {
		return nil, fail(http.StatusRequestEntityTooLarge, "too_large", fmt.Sprintf("Artifact %q exceeds the archive size limit (%d bytes > %d bytes)", chosenArtifact.Name, chosenArtifact.SizeInBytes, MaxArtifactArchiveBytes))
	}

	var (
		size   int64
		digest string
	)
	held, err := s.Files.HoldWrite(func(w io.Writer) error {
		var dlErr error
		size, digest, dlErr = client.DownloadArtifactZip(ctx, target.RepoName, chosenArtifact.ID, MaxArtifactArchiveBytes, chosenArtifact.Digest, w)
		return dlErr
	})
	if err != nil {
		if ge, ok := errors.AsType[*github.Error](err); ok {
			switch {
			case ge.Status == http.StatusGone:
				return nil, fail(http.StatusGone, "expired", fmt.Sprintf("Artifact %q in workflow run %d has expired", chosenArtifact.Name, chosenRun.ID))
			case ge.Status == http.StatusNotFound:
				return nil, fail(http.StatusNotFound, "not_found", fmt.Sprintf("Artifact %q in workflow run %d was not found (it may be missing or expired)", chosenArtifact.Name, chosenRun.ID))
			case ge.Status == http.StatusRequestEntityTooLarge:
				return nil, fail(http.StatusRequestEntityTooLarge, "too_large", ge.Message)
			case ge.Kind == github.Refused:
				return nil, fail(http.StatusBadGateway, "artifact_invalid", ge.Message)
			}
		}
		return nil, s.asked(ctx, target.AccountID, err)
	}
	return &RunnerArtifactDownload{
		Repo:      target.RepoName,
		Tag:       in.Tag,
		CommitSHA: commitSHA,
		Artifact:  artifactSummary(*chosenArtifact, *chosenRun),
		Size:      size,
		Digest:    digest,
		file:      held,
	}, nil
}
