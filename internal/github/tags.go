package github

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// TagRef describes an existing tag reference and the commit it resolves to.
type TagRef struct {
	Ref        string
	ObjectType string
	ObjectSHA  string
	CommitSHA  string
}

// CreateTagInput creates an annotated tag object without custom tagger metadata.
type CreateTagInput struct {
	Tag     string `json:"tag"`
	Message string `json:"message"`
	Object  string `json:"object"`
	Type    string `json:"type"`
}

func escapeRefPath(name string) string {
	parts := strings.Split(name, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

// TagRef reads refs/tags/{tag} and dereferences annotated tag objects to their commit SHA.
// Returns (nil, nil) when the tag does not exist.
func (c *Client) TagRef(ctx context.Context, repo, tag string) (*TagRef, error) {
	if tag == "" {
		return nil, &Error{Kind: Refused, Message: "tag name is required"}
	}
	target, err := path(repo, "/git/ref/tags/"+escapeRefPath(tag))
	if err != nil {
		return nil, err
	}
	var raw struct {
		Ref    string `json:"ref"`
		Object struct {
			Type string `json:"type"`
			SHA  string `json:"sha"`
		} `json:"object"`
	}
	_, err = c.get(ctx, target, "", &raw)
	if KindOf(err) == Gone {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := &TagRef{
		Ref:        raw.Ref,
		ObjectType: raw.Object.Type,
		ObjectSHA:  raw.Object.SHA,
	}
	if raw.Object.Type == "commit" {
		out.CommitSHA = raw.Object.SHA
		return out, nil
	}
	curType, curSHA := raw.Object.Type, raw.Object.SHA
	for range 3 {
		if curType != "tag" || curSHA == "" {
			break
		}
		tagTarget, err := path(repo, "/git/tags/"+url.PathEscape(curSHA))
		if err != nil {
			return nil, err
		}
		var obj struct {
			Object struct {
				Type string `json:"type"`
				SHA  string `json:"sha"`
			} `json:"object"`
		}
		if _, err := c.get(ctx, tagTarget, "", &obj); err != nil {
			return nil, err
		}
		curType, curSHA = obj.Object.Type, obj.Object.SHA
	}
	if curType == "commit" {
		out.CommitSHA = curSHA
	}
	return out, nil
}

// CreateTagObject creates an annotated tag object via POST /repos/{owner}/{repo}/git/tags.
func (c *Client) CreateTagObject(ctx context.Context, repo string, in CreateTagInput) (string, error) {
	if in.Tag == "" {
		return "", &Error{Kind: Refused, Message: "tag name is required"}
	}
	if !CommitID.MatchString(in.Object) {
		return "", &Error{Kind: Refused, Message: "commit sha is required"}
	}
	if in.Type == "" {
		in.Type = "commit"
	}
	target, err := path(repo, "/git/tags")
	if err != nil {
		return "", err
	}
	var out struct {
		SHA string `json:"sha"`
	}
	_, err = c.do(ctx, http.MethodPost, target, "", in, &out)
	if err != nil {
		return "", err
	}
	if out.SHA == "" {
		return "", down("the answer lacks the tag object sha")
	}
	return out.SHA, nil
}

// CreateRef creates a git reference via POST /repos/{owner}/{repo}/git/refs.
func (c *Client) CreateRef(ctx context.Context, repo, ref, sha string) error {
	if !strings.HasPrefix(ref, "refs/") {
		return &Error{Kind: Refused, Message: "ref must start with refs/"}
	}
	if !CommitID.MatchString(sha) {
		return &Error{Kind: Refused, Message: "sha is required"}
	}
	target, err := path(repo, "/git/refs")
	if err != nil {
		return err
	}
	_, err = c.do(ctx, http.MethodPost, target, "", map[string]string{"ref": ref, "sha": sha}, nil)
	return err
}

// WorkflowRunsForSHA lists GitHub Actions workflow runs for headSHA.
func (c *Client) WorkflowRunsForSHA(ctx context.Context, repo, headSHA string) ([]WorkflowRun, error) {
	if !CommitID.MatchString(headSHA) {
		return nil, &Error{Kind: Refused, Message: "commit sha is required"}
	}
	target, err := path(repo, "/actions/runs?head_sha="+url.QueryEscape(headSHA)+"&per_page="+strconv.Itoa(perPage))
	if err != nil {
		return nil, err
	}
	type page struct {
		WorkflowRuns []WorkflowRun `json:"workflow_runs"`
	}
	var out []WorkflowRun
	_, err = each(ctx, c, target, "", func(p page) bool {
		out = append(out, p.WorkflowRuns...)
		return true
	})
	return out, err
}

// IsWorkflowRefusal reports whether GitHub refused a write because the commit changes workflow files.
func IsWorkflowRefusal(err error) bool {
	ge, ok := errors.AsType[*Error](err)
	if !ok {
		return false
	}
	if ge.Status != http.StatusForbidden && ge.Status != http.StatusUnprocessableEntity {
		return false
	}
	return strings.Contains(strings.ToLower(ge.Message), "workflow")
}
