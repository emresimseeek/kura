package github

import (
	"context"
	"io"
	"net/http"
)

// The smart HTTP protocol of git, for the push that Kura passes on. It is served where
// people look and not by the API. The caller limits the time with ctx and closes the
// body of the answer.

// PushRefs asks a repository which refs it has, as git does before a push.
func (a API) PushRefs(ctx context.Context, repo, token, protocol string) (*http.Response, error) {
	req, err := a.gitRequest(ctx, http.MethodGet, repo, "/info/refs?service=git-receive-pack", token, protocol, nil)
	if err != nil {
		return nil, err
	}
	return a.gitSend(req)
}

// Push hands the body of git-receive-pack to a repository as it is read. length is -1
// when it is not known.
func (a API) Push(ctx context.Context, repo, token, protocol string, body io.Reader, length int64) (*http.Response, error) {
	req, err := a.gitRequest(ctx, http.MethodPost, repo, "/git-receive-pack", token, protocol, body)
	if err != nil {
		return nil, err
	}
	req.ContentLength = length
	req.Header.Set("Content-Type", "application/x-git-receive-pack-request")
	req.Header.Set("Accept", "application/x-git-receive-pack-result")
	return a.gitSend(req)
}

func (a API) gitRequest(ctx context.Context, method, repo, rest, token, protocol string, body io.Reader) (*http.Request, error) {
	if _, _, ok := SplitName(repo); !ok {
		return nil, &Error{Kind: Refused, Message: "the repository name is not valid"}
	}
	req, err := http.NewRequestWithContext(ctx, method, RepoURL(repo)+".git"+rest, body)
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth("x-access-token", token)
	req.Header.Set("User-Agent", "git/kura")
	if protocol != "" {
		req.Header.Set("Git-Protocol", protocol)
	}
	return req, nil
}

func (a API) gitSend(req *http.Request) (*http.Response, error) {
	c := http.Client{}
	if a.HTTP != nil {
		c = *a.HTTP
	}
	// A push takes far longer than a call of the API, and the token goes nowhere else.
	c.Timeout = 0
	c.Jar = nil
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := c.Do(req)
	if err != nil {
		return nil, down(err.Error())
	}
	return res, nil
}
