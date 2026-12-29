package github

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	// artifactDownloadTime bounds one artifact archive download (including the
	// redirected storage fetch).
	artifactDownloadTime = 2 * time.Minute
	maxArtifactPages     = 10
)

// ArtifactWorkflowRun identifies the workflow run that uploaded an artifact.
type ArtifactWorkflowRun struct {
	ID               int64  `json:"id"`
	RepositoryID     int64  `json:"repository_id"`
	HeadRepositoryID int64  `json:"head_repository_id"`
	HeadBranch       string `json:"head_branch"`
	HeadSHA          string `json:"head_sha"`
}

// Artifact is one GitHub Actions workflow artifact metadata entry.
// archive_download_url is intentionally omitted so redirect targets never leave this package.
type Artifact struct {
	ID          int64                `json:"id"`
	Name        string               `json:"name"`
	SizeInBytes int64                `json:"size_in_bytes"`
	Expired     bool                 `json:"expired"`
	Digest      string               `json:"digest"`
	CreatedAt   string               `json:"created_at"`
	ExpiresAt   string               `json:"expires_at"`
	UpdatedAt   string               `json:"updated_at"`
	WorkflowRun *ArtifactWorkflowRun `json:"workflow_run"`
}

// WorkflowRunByID reads one GitHub Actions workflow run.
func (c *Client) WorkflowRunByID(ctx context.Context, repo string, runID int64) (WorkflowRun, error) {
	if runID <= 0 {
		return WorkflowRun{}, &Error{Kind: Refused, Message: "run id must be positive"}
	}
	target, err := path(repo, "/actions/runs/"+strconv.FormatInt(runID, 10))
	if err != nil {
		return WorkflowRun{}, err
	}
	var out WorkflowRun
	_, err = c.get(ctx, target, "", &out)
	return out, err
}

// WorkflowRunArtifacts lists artifacts uploaded by workflow run runID.
func (c *Client) WorkflowRunArtifacts(ctx context.Context, repo string, runID int64) ([]Artifact, error) {
	if runID <= 0 {
		return nil, &Error{Kind: Refused, Message: "run id must be positive"}
	}
	target, err := path(repo, "/actions/runs/"+strconv.FormatInt(runID, 10)+"/artifacts?per_page="+strconv.Itoa(perPage))
	if err != nil {
		return nil, err
	}
	type page struct {
		Artifacts []Artifact `json:"artifacts"`
	}
	var (
		out   []Artifact
		pages int
	)
	for target != "" && pages < maxArtifactPages {
		var p page
		h, err := c.get(ctx, target, "", &p)
		if err != nil {
			return nil, err
		}
		pages++
		out = append(out, p.Artifacts...)
		target = ""
		if m := nextPage.FindStringSubmatch(h.Get("Link")); m != nil {
			target = m[1]
		}
	}
	return out, nil
}

// ParseSHA256Digest parses a "sha256:<64 hex chars>" digest string and returns
// the lowercase 64-character hex digest.
func ParseSHA256Digest(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	algo, rest, ok := strings.Cut(s, ":")
	if !ok || !strings.EqualFold(algo, "sha256") || len(rest) != 64 {
		return "", false
	}
	decoded, err := hex.DecodeString(rest)
	if err != nil || len(decoded) != sha256.Size {
		return "", false
	}
	return strings.ToLower(rest), true
}

// CompareSHA256Digest verifies actualHex against expected when expected is non-empty.
// Unknown or malformed non-empty digests fail closed.
func CompareSHA256Digest(expected, actualHex string) error {
	expected = strings.TrimSpace(expected)
	if expected == "" {
		return nil
	}
	want, ok := ParseSHA256Digest(expected)
	if !ok {
		return &Error{Kind: Refused, Message: "the artifact digest format is not supported"}
	}
	got := strings.ToLower(strings.TrimSpace(actualHex))
	if len(got) != len(want) || subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
		return &Error{Kind: Refused, Message: "the artifact digest does not match"}
	}
	return nil
}

// DownloadArtifactZip downloads a GitHub Actions artifact zip archive into dst,
// capping the bytes read to maxBytes and verifying expectedDigest when non-empty.
// Redirects are followed without forwarding the token, Accept, or API version headers,
// and neither the token nor the redirect address ever appears in returned errors.
func (c *Client) DownloadArtifactZip(ctx context.Context, repo string, artifactID, maxBytes int64, expectedDigest string, dst io.Writer) (int64, string, error) {
	if artifactID <= 0 {
		return 0, "", &Error{Kind: Refused, Message: "artifact id must be positive"}
	}
	if maxBytes <= 0 {
		return 0, "", &Error{Kind: Refused, Message: "artifact size limit must be positive"}
	}
	if expectedDigest = strings.TrimSpace(expectedDigest); expectedDigest != "" {
		if _, ok := ParseSHA256Digest(expectedDigest); !ok {
			return 0, "", &Error{Kind: Refused, Message: "the artifact digest format is not supported"}
		}
	}
	target, err := path(repo, "/actions/artifacts/"+strconv.FormatInt(artifactID, 10)+"/zip")
	if err != nil {
		return 0, "", err
	}

	c.calls.Lock()
	defer c.calls.Unlock()
	if err := c.waiting(restLimit); err != nil {
		return 0, "", err
	}

	token, err := c.signer.token(ctx)
	if err != nil {
		return 0, "", err
	}
	httpClient := c.api.client()
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	timed, cancel := context.WithTimeout(ctx, artifactDownloadTime)
	defer cancel()

	current := Host + target
	sendToken := true
	for hops := 0; hops <= maxLogRedirect; hops++ {
		req, err := http.NewRequestWithContext(timed, http.MethodGet, current, nil)
		if err != nil {
			return 0, "", &Error{Kind: Refused, Message: "the artifact address is not valid"}
		}
		req.Header.Set("User-Agent", "Kura")
		if sendToken {
			req.Header.Set("Accept", "application/vnd.github+json")
			req.Header.Set("X-GitHub-Api-Version", apiVersion)
			if token != "" {
				req.Header.Set("Authorization", "Bearer "+token)
			}
		}
		res, err := httpClient.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return 0, "", ctx.Err()
			}
			// Never surface redirect URLs, query parameters, or tokens from transport errors.
			if sendToken {
				if e, ok := errors.AsType[*url.Error](err); ok {
					err = e.Err
				}
				msg := short(err.Error())
				if token != "" {
					msg = strings.ReplaceAll(msg, token, "[redacted]")
				}
				return 0, "", down(msg)
			}
			return 0, "", down("the artifact download failed")
		}
		if res.StatusCode >= 300 && res.StatusCode < 400 {
			loc := res.Header.Get("Location")
			_ = res.Body.Close()
			if !sendToken {
				return 0, "", &Error{Kind: Refused, Message: "unexpected artifact redirect"}
			}
			next, parseErr := url.Parse(loc)
			if parseErr != nil || !allowedLogURL(next) {
				return 0, "", &Error{Kind: Refused, Message: "the artifact redirect address is not allowed"}
			}
			current = next.String()
			sendToken = false
			continue
		}
		defer res.Body.Close()
		if res.StatusCode < 200 || res.StatusCode > 299 {
			msg := res.Status
			if token != "" {
				msg = strings.ReplaceAll(msg, token, "[redacted]")
			}
			err := failure(res.StatusCode, res.Header, msg, c.api.now())
			if sendToken {
				c.note(restLimit, res.Header, err)
			}
			return 0, "", err
		}
		if res.ContentLength > maxBytes {
			return 0, "", &Error{Kind: Refused, Status: http.StatusRequestEntityTooLarge, Message: "the artifact archive exceeds the size limit"}
		}
		h := sha256.New()
		w := io.MultiWriter(dst, h)
		n, err := io.Copy(w, io.LimitReader(res.Body, maxBytes+1))
		if err != nil {
			if ctx.Err() != nil {
				return 0, "", ctx.Err()
			}
			return 0, "", down("the artifact archive could not be read")
		}
		if n > maxBytes {
			return 0, "", &Error{Kind: Refused, Status: http.StatusRequestEntityTooLarge, Message: "the artifact archive exceeds the size limit"}
		}
		gotHex := hex.EncodeToString(h.Sum(nil))
		if err := CompareSHA256Digest(expectedDigest, gotHex); err != nil {
			return 0, "", err
		}
		return n, "sha256:" + gotHex, nil
	}
	return 0, "", &Error{Kind: Refused, Message: "too many artifact redirects"}
}
