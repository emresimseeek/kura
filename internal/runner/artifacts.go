package runner

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/emresimseeek/kura/internal/buildproto"
)

const (
	maxArtifactArchiveBytes  int64 = 64 << 20
	maxArtifactUnpackedBytes int64 = 256 << 20
	maxArtifactFiles               = 1000
	maxArtifactZipEntries          = 2000
	maxReturnedArtifacts           = 200
	maxReturnedArtifactFiles       = 200
	artifactListTimeout            = 45 * time.Second
	ciRunsTimeout                  = 60 * time.Second
	maxCIRunsResponseBytes         = 32 * 1024
	artifactDownloadTimeout        = 2 * time.Minute
)

// ListCIRuns calls POST /api/v1/runner/jobs/{id}/ci.
func (c *Client) ListCIRuns(ctx context.Context, jobID string, req CIRunsRequest) (CIRunsResponse, error) {
	var out CIRunsResponse
	err := c.post(ctx, "/jobs/"+url.PathEscape(jobID)+"/ci", true, ciRunsTimeout, req, &out)
	return out, err
}

// ListArtifacts calls POST /api/v1/runner/jobs/{id}/artifacts.
func (c *Client) ListArtifacts(ctx context.Context, jobID string, req ArtifactsRequest) (ArtifactsResponse, error) {
	var out ArtifactsResponse
	err := c.post(ctx, "/jobs/"+url.PathEscape(jobID)+"/artifacts", true, artifactListTimeout, req, &out)
	return out, err
}

// DownloadArtifact streams a verified zip archive from
// POST /api/v1/runner/jobs/{id}/artifacts/download into dst, enforcing the
// archive size cap and verifying SHA-256 against the server digest headers.
func (c *Client) DownloadArtifact(ctx context.Context, jobID string, reqBody ArtifactsRequest, dst io.Writer) (ArtifactDownloadMeta, int64, string, error) {
	var meta ArtifactDownloadMeta
	if c.halted.Load() {
		return meta, 0, "", errProxyBlocked
	}
	ctx, cancel := context.WithTimeout(ctx, artifactDownloadTimeout)
	defer cancel()

	target, err := c.endpoint("/jobs/" + url.PathEscape(jobID) + "/artifacts/download")
	if err != nil {
		return meta, 0, "", err
	}
	rawReq, err := json.Marshal(reqBody)
	if err != nil {
		return meta, 0, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(rawReq))
	if err != nil {
		return meta, 0, "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/zip, application/json")
	if c.version != "" {
		req.Header.Set("User-Agent", "kura-runner/"+c.version)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)

	res, err := c.http.Do(req)
	if err != nil {
		return meta, 0, "", err
	}
	defer res.Body.Close()

	if res.StatusCode >= 300 && res.StatusCode < 400 {
		return meta, 0, "", &APIError{Status: res.StatusCode, Code: "redirect", Detail: "unexpected redirect from server"}
	}
	if res.StatusCode >= 400 {
		raw, _ := io.ReadAll(io.LimitReader(res.Body, maxResponseBytes))
		return meta, 0, "", c.apiError(res.StatusCode, raw)
	}
	if res.ContentLength > maxArtifactArchiveBytes {
		return meta, 0, "", errors.New("artifact archive exceeds the size limit")
	}
	if rawMeta := strings.TrimSpace(res.Header.Get("X-Kura-Artifact-Meta")); rawMeta != "" {
		decoded, err := base64.RawURLEncoding.DecodeString(rawMeta)
		if err != nil {
			return meta, 0, "", errors.New("invalid artifact metadata from server")
		}
		if err := json.Unmarshal(decoded, &meta); err != nil {
			return meta, 0, "", errors.New("invalid artifact metadata from server")
		}
	}
	headerDigest := strings.TrimSpace(res.Header.Get("X-Kura-Artifact-Digest"))
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(dst, h), io.LimitReader(res.Body, maxArtifactArchiveBytes+1))
	if err != nil {
		return meta, 0, "", err
	}
	if n > maxArtifactArchiveBytes {
		return meta, 0, "", errors.New("artifact archive exceeds the size limit")
	}
	gotHex := hex.EncodeToString(h.Sum(nil))
	if err := compareSHA256Digest(headerDigest, gotHex); err != nil {
		return meta, 0, "", err
	}
	if err := compareSHA256Digest(meta.Digest, gotHex); err != nil {
		return meta, 0, "", err
	}
	if err := compareSHA256Digest(meta.Artifact.Digest, gotHex); err != nil {
		return meta, 0, "", err
	}
	return meta, n, "sha256:" + gotHex, nil
}

func compareSHA256Digest(expected, actualHex string) error {
	expected = strings.TrimSpace(expected)
	if expected == "" {
		return nil
	}
	algo, rest, ok := strings.Cut(expected, ":")
	if !ok || !strings.EqualFold(algo, "sha256") || len(rest) != 64 {
		return errors.New("unsupported or invalid artifact digest")
	}
	decoded, err := hex.DecodeString(rest)
	if err != nil || len(decoded) != sha256.Size {
		return errors.New("unsupported or invalid artifact digest")
	}
	want := strings.ToLower(rest)
	got := strings.ToLower(strings.TrimSpace(actualHex))
	if len(got) != len(want) || subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
		return errors.New("artifact digest mismatch")
	}
	return nil
}

func (m *buildManager) artifactsEnabled(job Job) bool {
	if m == nil || m.r == nil || m.r.repo == nil || m.r.client == nil {
		return false
	}
	return job.Repo != nil && job.Reason != "review" && !job.Project.ReadOnly
}

func (m *buildManager) ciRunsEnabled(job Job) bool {
	return m != nil && m.r != nil && m.r.client != nil && job.Repo != nil
}

func (m *buildManager) buildsEnabled(job Job) bool {
	return m != nil && m.isReady() && job.Project.Build && job.Repo != nil && (!job.Project.ReadOnly || job.Reason == "review")
}

func protoArtifactRun(r ArtifactRun) buildproto.ArtifactRun {
	return buildproto.ArtifactRun{
		ID:           r.ID,
		Name:         r.Name,
		WorkflowPath: r.WorkflowPath,
		Event:        r.Event,
		HeadBranch:   r.HeadBranch,
		HeadSHA:      r.HeadSHA,
		Status:       r.Status,
		Conclusion:   r.Conclusion,
		RunNumber:    r.RunNumber,
		RunAttempt:   r.RunAttempt,
		CreatedAt:    r.CreatedAt,
	}
}

func protoArtifactEntry(a ArtifactInfo) buildproto.ArtifactEntry {
	return buildproto.ArtifactEntry{
		ID:          a.ID,
		Name:        a.Name,
		SizeInBytes: a.SizeInBytes,
		Expired:     a.Expired,
		Digest:      a.Digest,
		CreatedAt:   a.CreatedAt,
		ExpiresAt:   a.ExpiresAt,
		Run:         protoArtifactRun(a.Run),
	}
}

func formatArtifactListResponse(res ArtifactsResponse) buildproto.JobRPCResponse {
	artifactsTotal := len(res.Artifacts)
	arts := make([]buildproto.ArtifactEntry, 0, min(artifactsTotal, maxReturnedArtifacts))
	for _, a := range res.Artifacts {
		if len(arts) >= maxReturnedArtifacts {
			break
		}
		arts = append(arts, protoArtifactEntry(a))
	}
	var unfinished []buildproto.ArtifactRun
	for _, r := range res.UnfinishedRuns {
		unfinished = append(unfinished, protoArtifactRun(r))
	}
	resp := buildproto.JobRPCResponse{
		OK:                 true,
		Repo:               res.Repo,
		Tag:                res.Tag,
		CommitSHA:          res.CommitSHA,
		Artifacts:          arts,
		ArtifactsTotal:     artifactsTotal,
		ArtifactsTruncated: len(arts) < artifactsTotal,
		UnfinishedRuns:     unfinished,
		TruncatedRuns:      res.TruncatedRuns,
	}
	buildMsg := func(cutArtifacts, cutRuns bool, shown, total int) string {
		var parts []string
		if res.Message != "" {
			parts = append(parts, res.Message)
		}
		switch {
		case cutArtifacts:
			parts = append(parts, fmt.Sprintf("showing %d of %d artifacts (list cut to fit limit); narrow with run_id, workflow, or name", shown, total))
		case cutRuns:
			parts = append(parts, "unfinished runs cut to fit limit; narrow with run_id, workflow, or name")
		}
		return strings.Join(parts, "; ")
	}
	resp.Message = buildMsg(resp.ArtifactsTruncated, false, len(resp.Artifacts), artifactsTotal)
	// Guarantee the serialized JSON frame fits within buildproto.MaxFrameBytes.
	for len(resp.Artifacts) > 0 {
		b, mErr := json.Marshal(resp)
		if mErr == nil && len(b) <= maxOutputFrameBytes {
			break
		}
		resp.Artifacts = resp.Artifacts[:len(resp.Artifacts)/2]
		resp.ArtifactsTruncated = true
		resp.Message = buildMsg(true, false, len(resp.Artifacts), artifactsTotal)
	}
	for len(resp.UnfinishedRuns) > 0 {
		b, mErr := json.Marshal(resp)
		if mErr == nil && len(b) <= maxOutputFrameBytes {
			break
		}
		resp.UnfinishedRuns = resp.UnfinishedRuns[:len(resp.UnfinishedRuns)-1]
		resp.TruncatedRuns = true
		resp.Message = buildMsg(resp.ArtifactsTruncated, true, len(resp.Artifacts), artifactsTotal)
	}
	return resp
}

func scrubArtifactErr(err error, reg *buildJobReg, c *Client) string {
	msg := err.Error()
	if reg != nil && reg.token != "" {
		msg = strings.ReplaceAll(msg, reg.token, "[redacted]")
	}
	if c != nil && c.token != "" {
		msg = strings.ReplaceAll(msg, c.token, "[redacted]")
	}
	return singleLine(msg, 400)
}

func formatCIRunsResponse(res CIRunsResponse) buildproto.JobRPCResponse {
	var pr *buildproto.CIRunPullRequest
	if res.PullRequest != nil {
		pr = &buildproto.CIRunPullRequest{
			Number:  res.PullRequest.Number,
			State:   res.PullRequest.State,
			Draft:   res.PullRequest.Draft,
			HeadSHA: res.PullRequest.HeadSHA,
			Branch:  res.PullRequest.Branch,
			Base:    res.PullRequest.Base,
		}
	}
	runs := make([]buildproto.CIRun, 0, len(res.Runs))
	for _, r := range res.Runs {
		jobs := make([]buildproto.CIRunJob, 0, len(r.Jobs))
		for _, j := range r.Jobs {
			steps := make([]buildproto.CIRunStep, 0, len(j.Steps))
			for _, st := range j.Steps {
				steps = append(steps, buildproto.CIRunStep{
					Number:      st.Number,
					Name:        st.Name,
					Status:      st.Status,
					Conclusion:  st.Conclusion,
					StartedAt:   st.StartedAt,
					CompletedAt: st.CompletedAt,
				})
			}
			jobs = append(jobs, buildproto.CIRunJob{
				ID:                  j.ID,
				Name:                j.Name,
				Status:              j.Status,
				Conclusion:          j.Conclusion,
				RunAttempt:          j.RunAttempt,
				CreatedAt:           j.CreatedAt,
				StartedAt:           j.StartedAt,
				CompletedAt:         j.CompletedAt,
				URL:                 j.URL,
				Steps:               steps,
				StepsTotal:          j.StepsTotal,
				StepsTruncated:      j.StepsTruncated,
				FailureLog:          j.FailureLog,
				FailureLogTruncated: j.FailureLogTruncated,
				FailureLogError:     j.FailureLogError,
			})
		}
		runs = append(runs, buildproto.CIRun{
			ID:            r.ID,
			Name:          r.Name,
			WorkflowPath:  r.WorkflowPath,
			Event:         r.Event,
			HeadBranch:    r.HeadBranch,
			HeadSHA:       r.HeadSHA,
			Status:        r.Status,
			Conclusion:    r.Conclusion,
			RunNumber:     r.RunNumber,
			RunAttempt:    r.RunAttempt,
			CreatedAt:     r.CreatedAt,
			RunStartedAt:  r.RunStartedAt,
			UpdatedAt:     r.UpdatedAt,
			URL:           r.URL,
			Jobs:          jobs,
			JobsTotal:     r.JobsTotal,
			JobsTruncated: r.JobsTruncated,
			JobsError:     r.JobsError,
		})
	}
	resp := buildproto.JobRPCResponse{
		OK:            true,
		Repo:          res.Repo,
		PullRequest:   pr,
		CommitSHA:     res.CommitSHA,
		Runs:          runs,
		RunsTotal:     res.RunsTotal,
		RunsTruncated: res.RunsTruncated,
		LogsTruncated: res.LogsTruncated,
		Message:       res.Message,
		Notice:        res.Notice,
	}
	maxSize := min(maxCIRunsResponseBytes, maxOutputFrameBytes)
	fits := func() bool {
		b, err := json.Marshal(resp)
		return err == nil && len(b) <= maxSize
	}
	var (
		cutGreenSteps       bool
		cutGreenRuns        bool
		cutFailedOtherSteps bool
		cutNonFailedJobs    int
		cutFailedSteps      bool
		cutLogs             bool
		cutFailedRuns       bool
		cutFailedJobs       bool
	)
	appendNote := func() {
		var parts []string
		if res.Message != "" {
			parts = append(parts, res.Message)
		}
		var trimmed []string
		if cutGreenSteps {
			trimmed = append(trimmed, "steps of non-failed jobs")
		}
		if cutGreenRuns {
			trimmed = append(trimmed, "non-failed runs")
		}
		if cutFailedOtherSteps && !cutFailedSteps {
			trimmed = append(trimmed, "non-failed steps of failed jobs")
		}
		if cutNonFailedJobs == 1 {
			trimmed = append(trimmed, "1 non-failed job")
		} else if cutNonFailedJobs > 1 {
			trimmed = append(trimmed, fmt.Sprintf("%d non-failed jobs", cutNonFailedJobs))
		}
		if cutFailedSteps {
			trimmed = append(trimmed, "steps of failed jobs")
		}
		if cutLogs {
			trimmed = append(trimmed, "parts of failure logs")
		}
		if cutFailedRuns {
			trimmed = append(trimmed, "older failed runs")
		}
		if cutFailedJobs {
			trimmed = append(trimmed, "some failed jobs")
		}
		if len(trimmed) > 0 {
			parts = append(parts, "response cut "+strings.Join(trimmed, ", ")+" to fit limit; narrow with run_id, workflow, or job_id")
		}
		resp.Message = strings.Join(parts, "; ")
	}
	isFailureConclusion := func(c string) bool {
		switch strings.ToLower(c) {
		case "failure", "timed_out", "action_required", "startup_failure":
			return true
		default:
			return false
		}
	}
	isFailedJob := func(j buildproto.CIRunJob) bool {
		return j.Status == "completed" && isFailureConclusion(j.Conclusion)
	}
	runHasFailedJob := func(r buildproto.CIRun) bool {
		for _, j := range r.Jobs {
			if isFailedJob(j) {
				return true
			}
		}
		return r.Status == "completed" && isFailureConclusion(r.Conclusion)
	}
	cutTailUTF8 := func(s string, maxBytes int) string {
		if maxBytes <= 0 || len(s) <= maxBytes {
			return s
		}
		start := len(s) - maxBytes
		for start < len(s) && !utf8.RuneStart(s[start]) {
			start++
		}
		return s[start:]
	}
	shrinkLog := func(wrapped string) (string, bool) {
		const (
			prefix     = "... [cut to fit limit]\n"
			markerOnly = "... [cut to fit limit]"
		)
		if openStart := strings.Index(wrapped, "\n<untrusted_ci_log_"); openStart >= 0 {
			if openRel := strings.IndexByte(wrapped[openStart+1:], '\n'); openRel >= 0 {
				tagLine := wrapped[openStart+1 : openStart+1+openRel]
				if strings.HasPrefix(tagLine, "<") && strings.HasSuffix(tagLine, ">") {
					closeMarker := "\n</" + tagLine[1:] + "\n"
					start := openStart + 1 + openRel + 1
					if closeRel := strings.Index(wrapped[start:], closeMarker); closeRel >= 0 {
						end := start + closeRel
						body := wrapped[start:end]
						if len(body) <= len(prefix) {
							return "", true
						}
						keep := max(len(body)/2-len(prefix), 0)
						nextBody := markerOnly
						if keep > 0 {
							if tail := cutTailUTF8(body, keep); tail != "" {
								nextBody = prefix + tail
							}
						}
						return wrapped[:start] + nextBody + wrapped[end:], true
					}
				}
			}
		}
		if len(wrapped) <= len(prefix) {
			return "", true
		}
		keep := max(len(wrapped)/2-len(prefix), 0)
		if keep > 0 {
			if tail := cutTailUTF8(wrapped, keep); tail != "" {
				return prefix + tail, true
			}
		}
		return markerOnly, true
	}
	// Shrink progressively so the response stays concise and always fits maxSize:
	// 1. Steps of non-failed jobs (oldest run first), keeping job times and as many steps as fit.
	for !fits() {
		changed := false
		for ri := len(resp.Runs) - 1; ri >= 0 && !changed; ri-- {
			for ji := len(resp.Runs[ri].Jobs) - 1; ji >= 0; ji-- {
				j := &resp.Runs[ri].Jobs[ji]
				if !isFailedJob(*j) && len(j.Steps) > 0 {
					j.Steps = []buildproto.CIRunStep{}
					j.StepsTruncated = true
					cutGreenSteps = true
					changed = true
					break
				}
			}
		}
		if !changed {
			break
		}
		appendNote()
	}
	// 2. Non-failed runs (oldest first), preserving failed runs and keeping at least one run.
	for !fits() && len(resp.Runs) > 1 {
		idx := -1
		for ri := len(resp.Runs) - 1; ri >= 0; ri-- {
			if !runHasFailedJob(resp.Runs[ri]) {
				idx = ri
				break
			}
		}
		if idx < 0 {
			break
		}
		resp.Runs = append(resp.Runs[:idx], resp.Runs[idx+1:]...)
		resp.RunsTruncated = true
		cutGreenRuns = true
		appendNote()
	}
	// 3. Non-failed steps inside failed jobs, keeping failed steps.
	for !fits() {
		changed := false
		for ri := len(resp.Runs) - 1; ri >= 0 && !changed; ri-- {
			for ji := len(resp.Runs[ri].Jobs) - 1; ji >= 0; ji-- {
				j := &resp.Runs[ri].Jobs[ji]
				if len(j.Steps) == 0 {
					continue
				}
				var kept []buildproto.CIRunStep
				for _, st := range j.Steps {
					if st.Status == "completed" && isFailureConclusion(st.Conclusion) {
						kept = append(kept, st)
					}
				}
				if len(kept) < len(j.Steps) {
					if kept == nil {
						kept = []buildproto.CIRunStep{}
					}
					j.Steps = kept
					j.StepsTruncated = true
					cutFailedOtherSteps = true
					changed = true
					break
				}
			}
		}
		if !changed {
			break
		}
		appendNote()
	}
	// 4. Non-failed jobs inside remaining runs (oldest run first) before cutting failed steps or logs.
	for !fits() {
		changed := false
		for ri := len(resp.Runs) - 1; ri >= 0 && !changed; ri-- {
			jobs := resp.Runs[ri].Jobs
			for ji := len(jobs) - 1; ji >= 0; ji-- {
				if !isFailedJob(jobs[ji]) {
					resp.Runs[ri].Jobs = append(jobs[:ji], jobs[ji+1:]...)
					resp.Runs[ri].JobsTruncated = true
					cutNonFailedJobs++
					changed = true
					break
				}
			}
		}
		if !changed {
			break
		}
		appendNote()
	}
	// 5. Remaining steps of failed jobs.
	for !fits() {
		changed := false
		for ri := len(resp.Runs) - 1; ri >= 0 && !changed; ri-- {
			for ji := len(resp.Runs[ri].Jobs) - 1; ji >= 0; ji-- {
				j := &resp.Runs[ri].Jobs[ji]
				if len(j.Steps) > 0 {
					j.Steps = []buildproto.CIRunStep{}
					j.StepsTruncated = true
					cutFailedSteps = true
					changed = true
					break
				}
			}
		}
		if !changed {
			break
		}
		appendNote()
	}
	// 6. Shrink largest failure logs first from the front (keeping the end) while preserving untrusted data markers intact.
	for !fits() {
		bestR, bestJ, bestLen := -1, -1, 0
		for ri := range resp.Runs {
			for ji := range resp.Runs[ri].Jobs {
				if n := len(resp.Runs[ri].Jobs[ji].FailureLog); n > bestLen {
					bestR, bestJ, bestLen = ri, ji, n
				}
			}
		}
		if bestR < 0 || bestLen == 0 {
			break
		}
		j := &resp.Runs[bestR].Jobs[bestJ]
		next, changed := shrinkLog(j.FailureLog)
		if !changed {
			break
		}
		j.FailureLog = next
		j.FailureLogTruncated = true
		resp.LogsTruncated = true
		cutLogs = true
		appendNote()
	}
	// 7. Oldest failed runs last (only when more than one run remains).
	for !fits() && len(resp.Runs) > 1 {
		resp.Runs = resp.Runs[:len(resp.Runs)-1]
		resp.RunsTruncated = true
		cutFailedRuns = true
		appendNote()
	}
	// 8. Last resort: drop trailing jobs from the remaining run.
	for !fits() && len(resp.Runs) > 0 && len(resp.Runs[0].Jobs) > 0 {
		resp.Runs[0].Jobs = resp.Runs[0].Jobs[:len(resp.Runs[0].Jobs)-1]
		resp.Runs[0].JobsTruncated = true
		cutFailedJobs = true
		appendNote()
	}
	return resp
}

func (m *buildManager) ciRunsForJob(reg *buildJobReg, req buildproto.JobRPCRequest) buildproto.JobRPCResponse {
	if !m.ciRunsEnabled(reg.job) {
		return buildproto.JobRPCResponse{OK: false, Error: "CI run inspection is not available for this job"}
	}
	if strings.TrimSpace(req.Tag) != "" || strings.TrimSpace(req.ArtifactName) != "" || strings.TrimSpace(req.Dest) != "" || req.Overwrite {
		return buildproto.JobRPCResponse{OK: false, Error: "pull_request, commit, or jobs cannot be combined with tag, name, dest, or overwrite"}
	}
	commit := strings.ToLower(strings.TrimSpace(req.Commit))
	if req.PullRequest < 0 {
		return buildproto.JobRPCResponse{OK: false, Error: "pull_request must be positive"}
	}
	if req.RunID < 0 {
		return buildproto.JobRPCResponse{OK: false, Error: "run_id must be positive"}
	}
	if req.JobID < 0 {
		return buildproto.JobRPCResponse{OK: false, Error: "job_id must be positive"}
	}
	count := 0
	if req.PullRequest > 0 {
		count++
	}
	if commit != "" {
		count++
	}
	if req.RunID > 0 {
		count++
	}
	if count != 1 {
		return buildproto.JobRPCResponse{OK: false, Error: "give exactly one of pull_request, commit, or run_id"}
	}
	ctx, cancel := context.WithTimeout(reg.ctx, ciRunsTimeout)
	defer cancel()
	res, err := m.r.client.ListCIRuns(ctx, reg.job.ID, CIRunsRequest{
		Attempt:     reg.job.Attempt,
		Repo:        strings.TrimSpace(req.Repo),
		PullRequest: req.PullRequest,
		Commit:      commit,
		RunID:       req.RunID,
		JobID:       req.JobID,
		Workflow:    strings.TrimSpace(req.Workflow),
	})
	if err != nil {
		return buildproto.JobRPCResponse{OK: false, Error: scrubArtifactErr(err, reg, m.r.client)}
	}
	return formatCIRunsResponse(res)
}

func (m *buildManager) artifactForJob(reg *buildJobReg, req buildproto.JobRPCRequest) buildproto.JobRPCResponse {
	tag := strings.TrimSpace(req.Tag)
	name := strings.TrimSpace(req.ArtifactName)
	wantCI := req.Jobs || req.PullRequest != 0 || strings.TrimSpace(req.Commit) != "" || req.JobID != 0 ||
		(!m.artifactsEnabled(reg.job) && m.ciRunsEnabled(reg.job) && tag == "" && name == "")
	if wantCI {
		return m.ciRunsForJob(reg, req)
	}
	if !m.artifactsEnabled(reg.job) {
		return buildproto.JobRPCResponse{OK: false, Error: "CI artifacts are not available for this job"}
	}
	if req.RunID < 0 {
		return buildproto.JobRPCResponse{OK: false, Error: "run_id must be positive"}
	}
	if (tag == "") == (req.RunID == 0) {
		return buildproto.JobRPCResponse{OK: false, Error: "give either tag or run_id, not both"}
	}
	apiReq := ArtifactsRequest{
		Attempt:  reg.job.Attempt,
		Repo:     strings.TrimSpace(req.Repo),
		Tag:      tag,
		RunID:    req.RunID,
		Workflow: strings.TrimSpace(req.Workflow),
		Name:     name,
	}
	if name == "" {
		ctx, cancel := context.WithTimeout(reg.ctx, artifactListTimeout)
		defer cancel()
		res, err := m.r.client.ListArtifacts(ctx, reg.job.ID, apiReq)
		if err != nil {
			return buildproto.JobRPCResponse{OK: false, Error: scrubArtifactErr(err, reg, m.r.client)}
		}
		return formatArtifactListResponse(res)
	}

	if _, err := normalizeDestPath(req.Dest); err != nil {
		return buildproto.JobRPCResponse{OK: false, Error: err.Error()}
	}
	workDir, err := m.r.repo.WorktreePath(reg.workKey)
	if err != nil {
		return buildproto.JobRPCResponse{OK: false, Error: "working copy path is not available"}
	}
	tmp, err := os.CreateTemp(reg.jobDir, "artifact-*.zip")
	if err != nil {
		return buildproto.JobRPCResponse{OK: false, Error: "could not prepare temporary archive file"}
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)

	ctx, cancel := context.WithTimeout(reg.ctx, artifactDownloadTimeout)
	defer cancel()
	meta, _, gotDigest, err := m.r.client.DownloadArtifact(ctx, reg.job.ID, apiReq, tmp)
	if closeErr := tmp.Close(); err == nil && closeErr != nil {
		err = closeErr
	}
	if err != nil {
		return buildproto.JobRPCResponse{OK: false, Error: scrubArtifactErr(err, reg, m.r.client)}
	}
	files, totalCount, totalBytes, err := unpackArtifactZip(workDir, tmpPath, req.Dest, req.Overwrite)
	if err != nil {
		return buildproto.JobRPCResponse{OK: false, Error: scrubArtifactErr(err, reg, m.r.client)}
	}
	truncated := false
	shown := files
	if len(shown) > maxReturnedArtifactFiles {
		shown = shown[:maxReturnedArtifactFiles]
		truncated = true
	}
	var artPtr *buildproto.ArtifactEntry
	if meta.Artifact.Name != "" || meta.Artifact.ID != 0 {
		e := protoArtifactEntry(meta.Artifact)
		artPtr = &e
	}
	msg := fmt.Sprintf("unpacked %d file(s) (%d bytes) into the working copy", totalCount, totalBytes)
	if truncated {
		msg += fmt.Sprintf("; showing first %d file(s)", len(shown))
	}
	return buildproto.JobRPCResponse{
		OK:             true,
		Repo:           meta.Repo,
		Tag:            meta.Tag,
		CommitSHA:      meta.CommitSHA,
		Digest:         gotDigest,
		Artifact:       artPtr,
		Files:          shown,
		FilesTotal:     totalCount,
		FilesTruncated: truncated,
		TotalBytes:     totalBytes,
		Message:        msg,
	}
}

func hasWindowsDrive(s string) bool {
	if len(s) < 2 || s[1] != ':' {
		return false
	}
	c := s[0]
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func normalizeDestPath(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" || s == "." || s == "./" {
		return "", nil
	}
	if strings.ContainsRune(s, 0) || strings.ContainsRune(s, '\\') || strings.HasPrefix(s, "/") || hasWindowsDrive(s) {
		return "", errors.New("dest must be a relative path inside the working copy")
	}
	s = strings.TrimSuffix(s, "/")
	parts := strings.Split(s, "/")
	clean := make([]string, 0, len(parts))
	for _, seg := range parts {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." || strings.EqualFold(seg, ".git") {
			return "", errors.New("dest must stay inside the working copy and outside .git")
		}
		clean = append(clean, seg)
	}
	if len(clean) == 0 {
		return "", nil
	}
	rel := strings.Join(clean, "/")
	if !filepath.IsLocal(filepath.FromSlash(rel)) {
		return "", errors.New("dest must stay inside the working copy")
	}
	return rel, nil
}

func normalizeZipEntryPath(raw, destPrefix string, isDir bool) (string, bool, error) {
	if raw == "" || strings.ContainsRune(raw, 0) || strings.ContainsRune(raw, '\\') || strings.HasPrefix(raw, "/") || hasWindowsDrive(raw) {
		return "", false, errors.New("archive contains an invalid path")
	}
	trimmed := strings.TrimSuffix(raw, "/")
	if trimmed == "" || trimmed == "." {
		if isDir {
			return "", true, nil
		}
		return "", false, errors.New("archive contains an invalid path")
	}
	parts := strings.Split(trimmed, "/")
	clean := make([]string, 0, len(parts))
	for _, seg := range parts {
		if seg == "" {
			return "", false, errors.New("archive contains an invalid path")
		}
		if seg == "." {
			continue
		}
		if seg == ".." {
			return "", false, errors.New("archive entry leaves the target folder")
		}
		if strings.EqualFold(seg, ".git") {
			return "", false, errors.New("archive entry targets .git, which is not allowed")
		}
		clean = append(clean, seg)
	}
	if len(clean) == 0 {
		if isDir {
			return "", true, nil
		}
		return "", false, errors.New("archive contains an invalid path")
	}
	rel := strings.Join(clean, "/")
	if destPrefix != "" {
		rel = path.Join(destPrefix, rel)
	}
	if !filepath.IsLocal(filepath.FromSlash(rel)) {
		return "", false, errors.New("archive entry leaves the target folder")
	}
	return rel, false, nil
}

func ensureNoSymlinkParents(root *os.Root, rel string) error {
	dir := path.Dir(rel)
	if dir == "." || dir == "" {
		return nil
	}
	var cur string
	for seg := range strings.SplitSeq(dir, "/") {
		if cur == "" {
			cur = seg
		} else {
			cur += "/" + seg
		}
		info, err := root.Lstat(filepath.FromSlash(cur))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("cannot inspect %s: %w", cur, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("path %s is a symlink, which is not allowed", cur)
		}
		if !info.IsDir() {
			return fmt.Errorf("path %s exists and is not a directory", cur)
		}
	}
	return nil
}

func unpackArtifactZip(workDir, zipPath, dest string, overwrite bool) ([]buildproto.UnpackedArtifactFile, int, int64, error) {
	return unpackArtifactZipWithLimits(workDir, zipPath, dest, overwrite, maxArtifactUnpackedBytes, maxArtifactFiles, maxArtifactZipEntries)
}

func unpackArtifactZipWithLimits(workDir, zipPath, dest string, overwrite bool, maxUnpacked int64, maxFiles, maxEntries int) ([]buildproto.UnpackedArtifactFile, int, int64, error) {
	destPrefix, err := normalizeDestPath(dest)
	if err != nil {
		return nil, 0, 0, err
	}
	info, err := os.Stat(zipPath)
	if err != nil {
		return nil, 0, 0, err
	}
	if info.Size() > maxArtifactArchiveBytes {
		return nil, 0, 0, errors.New("artifact archive exceeds the size limit")
	}
	root, err := os.OpenRoot(workDir)
	if err != nil {
		return nil, 0, 0, err
	}
	defer root.Close()

	if destPrefix != "" {
		if err := ensureNoSymlinkParents(root, destPrefix+"/x"); err != nil {
			return nil, 0, 0, err
		}
	}

	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return nil, 0, 0, errors.New("artifact archive is not a valid zip file")
	}
	defer zr.Close()

	if len(zr.File) > maxEntries {
		return nil, 0, 0, fmt.Errorf("archive contains too many entries (max %d)", maxEntries)
	}

	type plannedFile struct {
		f    *zip.File
		rel  string
		size int64
		perm os.FileMode
	}
	var (
		plan       []plannedFile
		seenFiles  = map[string]struct{}{}
		seenDirs   = map[string]struct{}{}
		totalBytes int64
	)

	// Pass 1: validate every entry, symlink/mode, path, conflict, count, and real
	// uncompressed size before writing anything into the working copy.
	for _, f := range zr.File {
		mode := f.Mode()
		if mode&os.ModeSymlink != 0 {
			return nil, 0, 0, errors.New("archive contains a symlink, which is not allowed")
		}
		isDir := mode.IsDir() || strings.HasSuffix(f.Name, "/")
		if !isDir && mode&fs.ModeType != 0 {
			return nil, 0, 0, errors.New("archive contains a non-regular file, which is not allowed")
		}
		rel, skip, err := normalizeZipEntryPath(f.Name, destPrefix, isDir)
		if err != nil {
			return nil, 0, 0, err
		}
		if skip {
			continue
		}
		if isDir {
			if err := ensureNoSymlinkParents(root, rel+"/x"); err != nil {
				return nil, 0, 0, err
			}
			continue
		}
		if len(plan) >= maxFiles {
			return nil, 0, 0, fmt.Errorf("archive exceeds the file count limit (max %d)", maxFiles)
		}
		lower := strings.ToLower(rel)
		if _, dup := seenFiles[lower]; dup {
			return nil, 0, 0, fmt.Errorf("archive contains duplicate path %s", rel)
		}
		if _, isParent := seenDirs[lower]; isParent {
			return nil, 0, 0, fmt.Errorf("archive path %s conflicts with a directory", rel)
		}
		if err := ensureNoSymlinkParents(root, rel); err != nil {
			return nil, 0, 0, err
		}
		for dir := path.Dir(rel); dir != "." && dir != ""; dir = path.Dir(dir) {
			dl := strings.ToLower(dir)
			if _, isFile := seenFiles[dl]; isFile {
				return nil, 0, 0, fmt.Errorf("archive directory %s conflicts with a file", dir)
			}
			seenDirs[dl] = struct{}{}
		}
		seenFiles[lower] = struct{}{}

		st, stErr := root.Lstat(filepath.FromSlash(rel))
		if stErr == nil {
			if st.Mode()&os.ModeSymlink != 0 {
				return nil, 0, 0, fmt.Errorf("refusing to overwrite symlink %s", rel)
			}
			if st.IsDir() {
				return nil, 0, 0, fmt.Errorf("refusing to overwrite directory %s", rel)
			}
			if !st.Mode().IsRegular() {
				return nil, 0, 0, fmt.Errorf("refusing to overwrite non-regular file %s", rel)
			}
			if !overwrite {
				return nil, 0, 0, fmt.Errorf("file %s already exists (pass overwrite: true to replace it)", rel)
			}
		} else if !errors.Is(stErr, os.ErrNotExist) {
			return nil, 0, 0, fmt.Errorf("cannot inspect %s: %w", rel, stErr)
		}

		remaining := maxUnpacked - totalBytes
		if f.UncompressedSize64 > uint64(maxUnpacked) || int64(f.UncompressedSize64) > remaining {
			return nil, 0, 0, fmt.Errorf("archive exceeds the unpacked size limit (max %d bytes)", maxUnpacked)
		}
		rc, err := f.Open()
		if err != nil {
			return nil, 0, 0, fmt.Errorf("cannot read %s from archive", rel)
		}
		n, copyErr := io.Copy(io.Discard, io.LimitReader(rc, remaining+1))
		_ = rc.Close()
		if copyErr != nil {
			return nil, 0, 0, fmt.Errorf("cannot read %s from archive", rel)
		}
		if n > remaining {
			return nil, 0, 0, fmt.Errorf("archive exceeds the unpacked size limit (max %d bytes)", maxUnpacked)
		}
		totalBytes += n
		perm := os.FileMode(0o644)
		if mode&0o100 != 0 {
			perm = 0o755
		}
		plan = append(plan, plannedFile{f: f, rel: rel, size: n, perm: perm})
	}

	// Pass 2: write every validated regular file byte-for-byte via os.Root.
	out := make([]buildproto.UnpackedArtifactFile, 0, len(plan))
	for _, item := range plan {
		if dir := path.Dir(item.rel); dir != "." && dir != "" {
			if err := root.MkdirAll(filepath.FromSlash(dir), 0o755); err != nil {
				return nil, 0, 0, fmt.Errorf("cannot create directory %s: %w", dir, err)
			}
		}
		flags := os.O_WRONLY | os.O_CREATE
		if !overwrite {
			flags |= os.O_EXCL
		} else {
			flags |= os.O_TRUNC
		}
		dst, err := root.OpenFile(filepath.FromSlash(item.rel), flags, item.perm)
		if err != nil {
			return nil, 0, 0, fmt.Errorf("cannot write %s: %w", item.rel, err)
		}
		rc, err := item.f.Open()
		if err != nil {
			_ = dst.Close()
			return nil, 0, 0, fmt.Errorf("cannot read %s from archive", item.rel)
		}
		h := sha256.New()
		n, copyErr := io.Copy(io.MultiWriter(dst, h), io.LimitReader(rc, item.size+1))
		_ = rc.Close()
		closeErr := dst.Close()
		if copyErr != nil || n != item.size {
			return nil, 0, 0, fmt.Errorf("cannot write %s completely", item.rel)
		}
		if closeErr != nil {
			return nil, 0, 0, fmt.Errorf("cannot close %s: %w", item.rel, closeErr)
		}
		out = append(out, buildproto.UnpackedArtifactFile{
			Path:   item.rel,
			Size:   n,
			SHA256: "sha256:" + hex.EncodeToString(h.Sum(nil)),
		})
	}
	return out, len(out), totalBytes, nil
}
