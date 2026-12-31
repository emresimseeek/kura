package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"github.com/emresimseeek/kura/internal/service"
)

type nullableInt struct {
	Set   bool
	Value *int64
}

func (n *nullableInt) UnmarshalJSON(b []byte) error {
	n.Set = true
	trimmed := bytes.TrimSpace(b)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		n.Value = nil
		return nil
	}
	var v int64
	if err := json.Unmarshal(trimmed, &v); err != nil {
		return err
	}
	n.Value = &v
	return nil
}

func (nullableInt) Schema(r huma.Registry) *huma.Schema {
	s := r.Schema(reflect.TypeFor[int64](), true, "")
	s.Nullable = true
	return s
}

type runnerDiskPatchBody struct {
	DiskLimitGB      nullableInt `json:"disk_limit_gb,omitempty"`
	WorktreeDays     nullableInt `json:"worktree_days,omitempty"`
	BuildDiskLimitGB nullableInt `json:"build_disk_limit_gb,omitempty"`
	BuildCopyHours   nullableInt `json:"build_copy_hours,omitempty"`
	MinFreeGB        nullableInt `json:"min_free_gb,omitempty"`
}

func (b *runnerDiskPatchBody) toService() *service.RunnerDiskInput {
	if b == nil {
		return nil
	}
	return &service.RunnerDiskInput{
		DiskLimitGB:      service.OptInt{Set: b.DiskLimitGB.Set, Value: b.DiskLimitGB.Value},
		WorktreeDays:     service.OptInt{Set: b.WorktreeDays.Set, Value: b.WorktreeDays.Value},
		BuildDiskLimitGB: service.OptInt{Set: b.BuildDiskLimitGB.Set, Value: b.BuildDiskLimitGB.Value},
		BuildCopyHours:   service.OptInt{Set: b.BuildCopyHours.Set, Value: b.BuildCopyHours.Value},
		MinFreeGB:        service.OptInt{Set: b.MinFreeGB.Set, Value: b.MinFreeGB.Value},
	}
}

type runnerInputBody struct {
	Name        *string              `json:"name,omitempty"`
	MaxJobs     *int64               `json:"max_jobs,omitempty"`
	BuildPlaces *int64               `json:"build_places,omitempty"`
	Paused      *bool                `json:"paused,omitempty"`
	QuietHours  *service.QuietHours  `json:"quiet_hours,omitempty"`
	Disk        *runnerDiskPatchBody `json:"disk,omitempty"`
}

const (
	maxRunnerStepsBytes      = 256 << 10
	maxRunnerScreenshotBytes = (2 << 20) + (64 << 10)
)

func runnerRoute[In, Out any](r *router, method, path, summary string, maxBody int64, fn func(ctx context.Context, ra service.RunnerActor, in *In) (Out, error)) {
	op := operation(method, path, summary)
	if maxBody > 0 {
		op.MaxBodyBytes = maxBody
	}
	huma.Register(r.API, op, func(ctx context.Context, in *In) (*reply[Out], error) {
		out, err := fn(ctx, RunnerOf(ctx), in)
		if err != nil {
			return nil, r.failure(err)
		}
		return &reply[Out]{out}, nil
	})
}

func registerRunners(r *router) {
	// People's API.
	route(r, "POST", "/runners/code", "Create a runner pairing code", func(ctx context.Context, a service.Actor, _ *struct{}) (service.RunnerCode, error) {
		return r.s.CreateRunnerCode(ctx, a)
	})
	route(r, "GET", "/runners", "List runners", func(ctx context.Context, a service.Actor, _ *struct{}) ([]service.Runner, error) {
		return r.s.Runners(ctx, a)
	})
	route(r, "PATCH", "/runners/{id}", "Update a runner", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body runnerInputBody
	}) (service.Runner, error) {
		return r.s.UpdateRunner(ctx, a, in.ID, service.RunnerInput{
			Name:        in.Body.Name,
			MaxJobs:     in.Body.MaxJobs,
			BuildPlaces: in.Body.BuildPlaces,
			Paused:      in.Body.Paused,
			QuietHours:  in.Body.QuietHours,
			Disk:        in.Body.Disk.toService(),
		})
	})
	route(r, "POST", "/runners/{id}/clean", "Request disk cleanup on a runner", func(ctx context.Context, a service.Actor, in *IDPath) (service.Runner, error) {
		return r.s.CleanRunner(ctx, a, in.ID)
	})
	route(r, "POST", "/runners/{id}/check", "Request a program check on a runner", func(ctx context.Context, a service.Actor, in *IDPath) (service.Runner, error) {
		return r.s.CheckRunner(ctx, a, in.ID)
	})
	action(r, "DELETE", "/runners/{id}", "Delete a runner", func(ctx context.Context, a service.Actor, in *IDPath) error {
		return r.s.DeleteRunner(ctx, a, in.ID)
	})
	route(r, "GET", "/runners/{id}/worktrees/actions", "List worktree actions of a runner", func(ctx context.Context, a service.Actor, in *IDPath) ([]service.RunnerWorktreeAction, error) {
		return r.s.ListRunnerWorktreeActions(ctx, a, in.ID)
	})
	route(r, "POST", "/runners/{id}/worktrees/{key}/discard", "Discard an unpushed worktree after confirmation", func(ctx context.Context, a service.Actor, in *struct {
		ID   string `path:"id"`
		Key  string `path:"key"`
		Body service.DiscardWorktreeInput
	}) (service.RunnerWorktreeAction, error) {
		return r.s.DiscardRunnerWorktree(ctx, a, in.ID, in.Key, in.Body)
	})
	route(r, "POST", "/runners/{id}/worktrees/{key}/push", "Push an unpushed worktree when project rights allow it", func(ctx context.Context, a service.Actor, in *struct {
		ID   string `path:"id"`
		Key  string `path:"key"`
		Body *service.PushWorktreeInput
	}) (service.RunnerWorktreeAction, error) {
		var body service.PushWorktreeInput
		if in.Body != nil {
			body = *in.Body
		}
		return r.s.PushRunnerWorktree(ctx, a, in.ID, in.Key, body)
	})

	route(r, "GET", "/agents/{id}/setup", "Get the setup of an agent", func(ctx context.Context, a service.Actor, in *IDPath) (*service.AgentSetup, error) {
		return r.s.AgentSetup(ctx, a, in.ID)
	})
	route(r, "PUT", "/agents/{id}/setup", "Save the setup of an agent", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.AgentSetupInput
	}) (service.AgentSetup, error) {
		return r.s.SetAgentSetup(ctx, a, in.ID, in.Body)
	})

	route(r, "GET", "/issues/{issue}/jobs", "List jobs of an issue", func(ctx context.Context, a service.Actor, in *IssuePath) ([]service.AgentJob, error) {
		return r.s.IssueJobs(ctx, a, in.Issue)
	})
	route(r, "GET", "/agents/{id}/jobs", "List jobs of an agent", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		State  string `query:"state" doc:"Optional comma-separated job states"`
		Cursor string `query:"cursor" doc:"Cursor from the previous page"`
		Limit  int    `query:"limit" default:"50" doc:"Max jobs to return (1 to 100)"`
	}) (service.JobsPage, error) {
		return r.s.AgentJobs(ctx, a, in.ID, service.JobsQuery{State: in.State, Cursor: in.Cursor, Limit: in.Limit})
	})
	route(r, "GET", "/projects/{id}/jobs", "List jobs of a project", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		State  string `query:"state" doc:"Optional comma-separated job states"`
		Cursor string `query:"cursor" doc:"Cursor from the previous page"`
		Limit  int    `query:"limit" default:"50" doc:"Max jobs to return (1 to 100)"`
	}) (service.JobsPage, error) {
		return r.s.ProjectJobs(ctx, a, in.ID, service.JobsQuery{State: in.State, Cursor: in.Cursor, Limit: in.Limit})
	})
	route(r, "GET", "/jobs/{id}", "Get a job", func(ctx context.Context, a service.Actor, in *IDPath) (service.AgentJob, error) {
		return r.s.Job(ctx, a, in.ID)
	})
	route(r, "GET", "/jobs/{id}/summary", "Get the summary of a job", func(ctx context.Context, a service.Actor, in *IDPath) (service.JobSummary, error) {
		return r.s.JobSummary(ctx, a, in.ID)
	})
	route(r, "GET", "/jobs/{id}/steps", "List steps of a job", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		After int64 `query:"after" default:"-1" doc:"Return steps with seq greater than this value"`
	}) ([]service.JobStep, error) {
		return r.s.JobSteps(ctx, a, in.ID, in.After)
	})
	route(r, "POST", "/jobs/{id}/message", "Send a message to a job", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.JobMessageInput
	}) (service.AgentJob, error) {
		return r.s.MessageJob(ctx, a, in.ID, in.Body.Body)
	})
	route(r, "POST", "/jobs/{id}/stop", "Stop a job", func(ctx context.Context, a service.Actor, in *IDPath) (service.AgentJob, error) {
		return r.s.StopJob(ctx, a, in.ID)
	})
	route(r, "POST", "/jobs/{id}/retry", "Retry a job", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body *service.RetryJobInput
	}) (service.AgentJob, error) {
		var body service.RetryJobInput
		if in.Body != nil {
			body = *in.Body
		}
		return r.s.RetryJobWith(ctx, a, in.ID, body)
	})

	// Runner's API.
	pairOp := operation(http.MethodPost, "/runner/pair", "Pair a runner")
	pairOp.MaxBodyBytes = 64 << 10
	huma.Register(r.API, pairOp, func(ctx context.Context, in *struct{ Body service.PairRunnerInput }) (*reply[service.PairedRunner], error) {
		out, err := r.s.PairRunner(ctx, in.Body, exchangeOf(ctx).ip)
		if err != nil {
			return nil, r.failure(err)
		}
		return &reply[service.PairedRunner]{out}, nil
	})
	runnerRoute(r, http.MethodPost, "/runner/poll", "Poll for runner work", maxJSON, func(ctx context.Context, ra service.RunnerActor, in *struct{ Body service.RunnerPollInput }) (service.RunnerPollOutput, error) {
		return r.s.PollRunner(ctx, ra, in.Body)
	})
	runnerRoute(r, http.MethodPost, "/runner/jobs/{id}/inputs", "Acknowledge delivered job inputs", maxJSON, func(ctx context.Context, ra service.RunnerActor, in *struct {
		IDPath
		Body service.RunnerInputsAck
	}) (struct{}, error) {
		return struct{}{}, r.s.RunnerInputs(ctx, ra, in.ID, in.Body)
	})
	runnerRoute(r, http.MethodPost, "/runner/jobs/{id}/session", "Store the program session of a job", maxJSON, func(ctx context.Context, ra service.RunnerActor, in *struct {
		IDPath
		Body service.RunnerSessionInput
	}) (struct{}, error) {
		return struct{}{}, r.s.RunnerSession(ctx, ra, in.ID, in.Body)
	})
	runnerRoute(r, http.MethodPost, "/runner/jobs/{id}/steps", "Append steps to a job", maxRunnerStepsBytes, func(ctx context.Context, ra service.RunnerActor, in *struct {
		IDPath
		Body service.RunnerStepsInput
	}) (struct{}, error) {
		return struct{}{}, r.s.RunnerSteps(ctx, ra, in.ID, in.Body)
	})
	runnerRoute(r, http.MethodPost, "/runner/jobs/{id}/end", "End a job", maxJSON, func(ctx context.Context, ra service.RunnerActor, in *struct {
		IDPath
		Body service.RunnerEndInput
	}) (struct{}, error) {
		return struct{}{}, r.s.RunnerEnd(ctx, ra, in.ID, in.Body)
	})
	runnerRoute(r, http.MethodPost, "/runner/jobs/{id}/git", "Mint a repository git token for a job", maxJSON, func(ctx context.Context, ra service.RunnerActor, in *struct {
		IDPath
		Body service.RunnerGitTokenInput
	}) (service.RunnerGitTokenOutput, error) {
		return r.s.RunnerGitToken(ctx, ra, in.ID, in.Body)
	})
	runnerRoute(r, http.MethodPost, "/runner/jobs/{id}/artifacts", "List CI artifacts for a job repository", maxJSON, func(ctx context.Context, ra service.RunnerActor, in *struct {
		IDPath
		Body service.RunnerArtifactsInput
	}) (service.RunnerArtifactsOutput, error) {
		return r.s.RunnerListArtifacts(ctx, ra, in.ID, in.Body)
	})
	runnerRoute(r, http.MethodPost, "/runner/jobs/{id}/ci", "Read CI workflow runs, jobs, steps, and failure logs for a job repository", maxJSON, func(ctx context.Context, ra service.RunnerActor, in *struct {
		IDPath
		Body service.RunnerCIRunsInput
	}) (service.RunnerCIRunsOutput, error) {
		return r.s.RunnerCIRuns(ctx, ra, in.ID, in.Body)
	})
	raw(r, http.MethodPost, "/runner/jobs/{id}/artifacts/download", "Download a verified CI artifact archive for a job", func(w http.ResponseWriter, req *http.Request, _ service.Actor) error {
		req.Body = http.MaxBytesReader(w, req.Body, maxJSON)
		dec := json.NewDecoder(req.Body)
		dec.DisallowUnknownFields()
		var in service.RunnerArtifactsInput
		if err := dec.Decode(&in); err != nil {
			return &service.Error{Status: http.StatusUnprocessableEntity, Code: "invalid", Message: "Invalid JSON request body"}
		}
		dl, err := r.s.RunnerDownloadArtifact(req.Context(), RunnerOf(req.Context()), req.PathValue("id"), in)
		if err != nil {
			return err
		}
		defer dl.Close()
		meta, err := json.Marshal(struct {
			Repo      string                 `json:"repo"`
			Tag       string                 `json:"tag,omitempty"`
			CommitSHA string                 `json:"commit_sha,omitempty"`
			Artifact  service.RunnerArtifact `json:"artifact"`
			Size      int64                  `json:"size"`
			Digest    string                 `json:"digest"`
		}{
			Repo:      dl.Repo,
			Tag:       dl.Tag,
			CommitSHA: dl.CommitSHA,
			Artifact:  dl.Artifact,
			Size:      dl.Size,
			Digest:    dl.Digest,
		})
		if err != nil {
			return err
		}
		h := w.Header()
		h.Set("Content-Type", "application/zip")
		h.Set("Content-Length", strconv.FormatInt(dl.Size, 10))
		h.Set("Cache-Control", "no-store")
		h.Set("X-Kura-Artifact-Digest", dl.Digest)
		h.Set("X-Kura-Artifact-Meta", base64.RawURLEncoding.EncodeToString(meta))
		w.WriteHeader(http.StatusOK)
		_, _ = io.Copy(w, dl)
		return nil
	})
	runnerRoute(r, http.MethodPost, "/runner/jobs/{id}/pull-request", "Open or find the pull request for a job", maxJSON, func(ctx context.Context, ra service.RunnerActor, in *struct {
		IDPath
		Body service.RunnerPullRequestInput
	}) (service.RunnerPullRequestOutput, error) {
		return r.s.RunnerPullRequest(ctx, ra, in.ID, in.Body)
	})
	runnerRoute(r, http.MethodPost, "/runner/jobs/{id}/paths", "Report changed file paths for a job", maxJSON, func(ctx context.Context, ra service.RunnerActor, in *struct {
		IDPath
		Body service.RunnerPathsInput
	}) (struct{}, error) {
		return struct{}{}, r.s.RunnerPaths(ctx, ra, in.ID, in.Body)
	})
	runnerRoute(r, http.MethodGet, "/runner/jobs/{id}/open-question", "Check if a job's issue has an open question", 0, func(ctx context.Context, ra service.RunnerActor, in *struct {
		IDPath
		Attempt int64 `query:"attempt"`
	}) (service.RunnerOpenQuestionOutput, error) {
		return r.s.RunnerHasOpenQuestion(ctx, ra, in.ID, in.Attempt)
	})
	runnerRoute(r, http.MethodPost, "/runner/worktrees/{id}/git", "Mint a push token for a worktree action", maxJSON, func(ctx context.Context, ra service.RunnerActor, in *struct {
		IDPath
		Body service.RunnerWorktreeGitTokenInput
	}) (service.RunnerGitTokenOutput, error) {
		return r.s.RunnerWorktreeGitToken(ctx, ra, in.ID, in.Body)
	})
	runnerRoute(r, http.MethodPost, "/runner/worktrees/{id}/result", "Report the outcome of a worktree action", maxJSON, func(ctx context.Context, ra service.RunnerActor, in *struct {
		IDPath
		Body service.RunnerWorktreeActionResultInput
	}) (struct{}, error) {
		return struct{}{}, r.s.RunnerWorktreeActionResult(ctx, ra, in.ID, in.Body)
	})
	runnerRoute(r, http.MethodPost, "/runner/git-actions/{id}/git", "Mint a repository git token for a git action", maxJSON, func(ctx context.Context, ra service.RunnerActor, in *struct {
		IDPath
		Body service.RunnerGitActionTokenInput
	}) (service.RunnerGitTokenOutput, error) {
		return r.s.RunnerGitActionToken(ctx, ra, in.ID, in.Body)
	})
	runnerRoute(r, http.MethodPost, "/runner/git-actions/{id}/result", "Report the outcome of a git action", maxJSON, func(ctx context.Context, ra service.RunnerActor, in *struct {
		IDPath
		Body service.RunnerGitActionResultInput
	}) (struct{}, error) {
		return struct{}{}, r.s.RunnerGitActionResult(ctx, ra, in.ID, in.Body)
	})
	raw(r, http.MethodPost, "/runner/jobs/{id}/screenshot", "Upload a screenshot comment for a running job's own issue", func(w http.ResponseWriter, req *http.Request, _ service.Actor) error {
		if err := req.ParseMultipartForm(maxRunnerScreenshotBytes); err != nil {
			return &service.Error{Status: http.StatusUnprocessableEntity, Code: "invalid", Message: "Invalid multipart screenshot upload"}
		}
		defer func() { _ = req.MultipartForm.RemoveAll() }()
		attempt, err := strconv.ParseInt(req.FormValue("attempt"), 10, 64)
		if err != nil || attempt < 1 {
			return &service.Error{Status: http.StatusUnprocessableEntity, Code: "invalid", Message: "attempt must be a positive integer"}
		}
		file, hdr, err := req.FormFile("image")
		if err != nil {
			return &service.Error{Status: http.StatusUnprocessableEntity, Code: "invalid", Message: "image file field is required"}
		}
		defer file.Close()
		name := req.FormValue("name")
		if name == "" {
			name = hdr.Filename
		}
		out, err := r.s.RunnerScreenshot(req.Context(), RunnerOf(req.Context()), req.PathValue("id"), attempt, name, req.FormValue("text"), exchangeOf(req.Context()).ip, file)
		if err != nil {
			return err
		}
		w.Header().Set("Content-Type", "application/json")
		return json.NewEncoder(w).Encode(out)
	})

	registerTeam(r)
	registerAutomations(r)
}
