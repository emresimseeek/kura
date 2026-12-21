package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// client is one signed-in caller: a person (cookie) or an agent (bearer key).
type client struct {
	base, origin, token string
	http                *http.Client
}

type apiError struct {
	method, path string
	status       int
	code, body   string
}

func (e *apiError) Error() string {
	return fmt.Sprintf("%s %s: status %d: %s", e.method, e.path, e.status, e.body)
}

func newClient(base string) (*client, error) {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, fmt.Errorf("-url %q is not an http or https URL", base)
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	return &client{base: base, origin: u.Scheme + "://" + u.Host, http: &http.Client{
		Jar:     jar,
		Timeout: 60 * time.Second,
		// A redirect means -url is wrong; following one would turn a POST into a GET.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

// do sends one request. path is below /api/v1; in and out may be nil.
func (c *client) do(ctx context.Context, method, path string, in, out any) error {
	var body []byte
	if in != nil {
		var err error
		if body, err = json.Marshal(in); err != nil {
			return fmt.Errorf("%s %s: %w", method, path, err)
		}
	}
	full := "/api/v1" + path
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, method, c.base+full, bytes.NewReader(body))
		if err != nil {
			return fmt.Errorf("%s %s: %w", method, full, err)
		}
		if in != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if c.token != "" {
			req.Header.Set("Authorization", "Bearer "+c.token)
		} else {
			req.Header.Set("Origin", c.origin)
		}
		res, err := c.http.Do(req)
		if err != nil {
			return fmt.Errorf("%s %s: %w", method, full, err)
		}
		data, err := io.ReadAll(io.LimitReader(res.Body, 32<<20))
		res.Body.Close()
		if err != nil {
			return fmt.Errorf("%s %s: %w", method, full, err)
		}
		if res.StatusCode == http.StatusTooManyRequests && attempt < 3 {
			wait := time.Second << attempt
			if n, err := strconv.Atoi(res.Header.Get("Retry-After")); err == nil && n >= 0 {
				wait = min(time.Duration(n)*time.Second, 30*time.Second)
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(wait):
				continue
			}
		}
		if res.StatusCode < 200 || res.StatusCode > 299 {
			e := &apiError{method: method, path: full, status: res.StatusCode, body: strings.TrimSpace(string(data))}
			var p struct{ Code string }
			if json.Unmarshal(data, &p) == nil {
				e.code = p.Code
			}
			if len(e.body) > 2000 {
				e.body = e.body[:2000] + "..."
			}
			return e
		}
		if out == nil {
			return nil
		}
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("%s %s: status %d: cannot read the answer: %w", method, full, res.StatusCode, err)
		}
		return nil
	}
}
