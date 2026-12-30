// Package github talks to GitHub: releases, tags, pull requests, commits, build
// results, check logs and issues. Existing reader tokens stay read-only; scoped
// single-repository tokens and pull request creation are explicit app calls.
package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	// Host answers all calls, and no other one is ever asked.
	Host = "https://api.github.com"
	// Web is where people look.
	Web = "https://github.com"

	apiVersion = "2026-03-10"
	perPage    = 100
	// maxPages bounds how long a list is followed.
	maxPages = 100
	// maxAnswer is far more than a page of 100 releases with long notes.
	maxAnswer = 32 << 20
	// GitHub itself gives up after 10 seconds.
	callTime     = 20 * time.Second
	maxRedirects = 5
)

// API is the way to GitHub. Its zero value works.
type API struct {
	HTTP *http.Client
	// Now replaces the clock in tests.
	Now func() time.Time
}

func (a API) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

// client is a.HTTP, but it follows redirects only on the host itself, because the
// token goes along.
func (a API) client() *http.Client {
	c := http.Client{}
	if a.HTTP != nil {
		c = *a.HTTP
	}
	c.Jar = nil
	c.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if via[0].Method != http.MethodGet || !ours(r.URL) || len(via) > maxRedirects {
			return http.ErrUseLastResponse
		}
		return nil
	}
	return &c
}

func ours(u *url.URL) bool { return u.Scheme+"://"+u.Host == Host && u.User == nil }

// signer gives the token for a call.
type signer interface {
	token(ctx context.Context) (string, error)
	// forget drops a token that was refused, and tells whether a new one can be had.
	forget(token string) bool
}

type fixed string

func (f fixed) token(context.Context) (string, error) { return string(f), nil }
func (f fixed) forget(string) bool                    { return false }

// Client makes calls with one sign-in, one after another as GitHub asks for. After
// a limit it stays silent until the time that GitHub named.
type Client struct {
	api    API
	signer signer
	// builds tells whether GitHub shows build results to this sign-in.
	builds bool

	calls sync.Mutex
	mu    sync.Mutex
	// waits holds until when each of the two limits is used up.
	waits   map[string]time.Time
	expires time.Time
}

// Token reads with the token of a person.
func (a API) Token(token string) *Client { return a.with(fixed(token), false) }

func (a API) with(s signer, builds bool) *Client {
	return &Client{api: a, signer: s, builds: builds, waits: map[string]time.Time{}}
}

// HasBuilds tells whether GitHub shows build results, which it does only to apps.
func (c *Client) HasBuilds() bool { return c.builds }

// Expires is when the token of a person ends, as the last answer said, or the
// zero time when it did not.
func (c *Client) Expires() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.expires
}

const (
	restLimit  = "rest"
	graphLimit = "graphql"
)

func (c *Client) waiting(limit string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if until := c.waits[limit]; until.After(c.api.now()) {
		return &Error{Kind: Limited, Until: until, Message: "waiting until the limit is over"}
	}
	return nil
}

// note remembers a limit and the end of a token.
func (c *Client) note(limit string, h http.Header, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if until := UntilOf(err); !until.IsZero() {
		c.waits[limit] = until
		// This one is about all calls of the account.
		if h.Get("X-Ratelimit-Remaining") != "0" {
			c.waits[restLimit], c.waits[graphLimit] = until, until
		}
	}
	for _, layout := range []string{"2006-01-02 15:04:05 MST", "2006-01-02 15:04:05 -0700"} {
		if at, err := time.Parse(layout, h.Get("GitHub-Authentication-Token-Expiration")); err == nil {
			c.expires = at
			break
		}
	}
}

// get reads target, a path or an address from an earlier answer.
func (c *Client) get(ctx context.Context, target, etag string, out any) (http.Header, error) {
	return c.do(ctx, http.MethodGet, target, etag, nil, out)
}

// do makes one call. What is in out counts only when there is no error.
func (c *Client) do(ctx context.Context, method, target, etag string, in, out any) (http.Header, error) {
	c.calls.Lock()
	defer c.calls.Unlock()
	limit := restLimit
	if target == "/graphql" {
		limit = graphLimit
	}
	if err := c.waiting(limit); err != nil {
		return nil, err
	}
	for again := true; ; again = false {
		token, err := c.signer.token(ctx)
		if err != nil {
			return nil, err
		}
		h, err := c.api.call(ctx, method, target, token, etag, in, out)
		c.note(limit, h, err)
		if KindOf(err) == SignIn && again && c.signer.forget(token) {
			continue
		}
		return h, err
	}
}

var errTooLarge = errors.New("the answer is too large")

// limited fails instead of ending early, so that a cut answer is no broken one.
type limited struct {
	r    io.Reader
	left int64
}

func (l *limited) Read(p []byte) (int, error) {
	if l.left <= 0 {
		return 0, errTooLarge
	}
	n, err := l.r.Read(p[:min(int64(len(p)), l.left)])
	l.left -= int64(n)
	return n, err
}

func (a API) call(ctx context.Context, method, target, token, etag string, in, out any) (http.Header, error) {
	if strings.HasPrefix(target, "/") {
		target = Host + target
	}
	u, err := url.Parse(target)
	if err != nil || !ours(u) {
		return nil, &Error{Kind: Refused, Message: "the address is not one of GitHub"}
	}
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(raw)
	}
	timed, cancel := context.WithTimeout(ctx, callTime)
	defer cancel()
	req, err := http.NewRequestWithContext(timed, method, target, body)
	if err != nil {
		return nil, &Error{Kind: Refused, Message: "the address is not valid"}
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", apiVersion)
	req.Header.Set("User-Agent", "Kura")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	res, err := a.client().Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// The address in it names the repository.
		if e, ok := errors.AsType[*url.Error](err); ok {
			err = e.Err
		}
		return nil, down(short(err.Error()))
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode > 299 {
		var said struct {
			Message string          `json:"message"`
			Errors  json.RawMessage `json:"errors"`
		}
		_ = json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&said)
		return res.Header, failure(res.StatusCode, res.Header, failureMessage(said.Message, said.Errors, token), a.now())
	}
	if res.StatusCode == http.StatusNoContent || out == nil {
		return res.Header, nil
	}
	if err := json.NewDecoder(&limited{res.Body, maxAnswer}).Decode(out); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, errTooLarge) {
			return res.Header, down(errTooLarge.Error())
		}
		return res.Header, down("the answer cannot be read")
	}
	return res.Header, nil
}

var nextPage = regexp.MustCompile(`<([^<>]*)>;[^,<]*\brel="next"`)

// read is what following a list has shown.
type read struct {
	// etag is that of the first page.
	etag string
	// pages is how many there were, and complete that the last one was among them.
	pages    int
	complete bool
}

// each hands the pages of a list to use, until that returns false.
func each[T any](ctx context.Context, c *Client, target, etag string, use func(page T) bool) (read, error) {
	var out read
	for target != "" {
		if out.pages == maxPages {
			return out, nil
		}
		var page T
		h, err := c.get(ctx, target, etag, &page)
		if err != nil {
			return out, err
		}
		if out.pages == 0 {
			out.etag = h.Get("Etag")
		}
		out.pages++
		target, etag = "", ""
		if m := nextPage.FindStringSubmatch(h.Get("Link")); m != nil {
			target = m[1]
		}
		if !use(page) && target != "" {
			return out, nil
		}
	}
	out.complete = true
	return out, nil
}
