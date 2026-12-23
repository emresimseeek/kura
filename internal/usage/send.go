package usage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/emresimseeek/kura/internal/service"
)

// The limits of PUT /usage, see docs/api.md. A report that breaks one is refused as a whole.
const (
	maxRuns   = 50
	maxModels = 20
	maxTokens = 10_000_000_000
	maxBody   = 60 << 10
)

// Sent is what became of a report.
type Sent struct {
	Saved   int
	Refused int
}

// Send gives the sums to the Kura at address with an agent's key. It asks nothing when there
// is no run, and tries nothing twice: the next report has the whole sum again.
func Send(ctx context.Context, address, key, version string, r Report) (Sent, error) {
	var sent Sent
	endpoint, err := endpoint(address)
	if err != nil {
		return sent, err
	}
	parts, err := r.parts()
	if err != nil {
		return sent, err
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for _, runs := range parts {
		body, err := json.Marshal(service.UsageInput{Session: r.Session, Runs: runs})
		if err != nil {
			return sent, err
		}
		saved, err := put(ctx, client, endpoint, key, version, body)
		if err != nil {
			return sent, err
		}
		sent.Saved += saved.Saved
		sent.Refused += len(saved.Refused)
	}
	return sent, nil
}

// endpoint takes the same address as kura mcp, with or without /mcp behind it.
func endpoint(address string) (string, error) {
	u, err := url.Parse(address)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", errors.New("KURA_URL must be an http or https address")
	}
	u.Path = strings.TrimSuffix(strings.TrimRight(u.Path, "/"), "/mcp")
	u.RawPath, u.RawQuery, u.Fragment = "", "", ""
	return u.JoinPath("api/v1/usage").String(), nil
}

// parts cuts a report into requests that Kura takes.
func (r Report) parts() ([][]service.RunLines, error) {
	var out [][]service.RunLines
	size := maxBody + 1
	for _, run := range r.Runs {
		models := map[string]bool{}
		for _, l := range run.Lines {
			models[l.Model] = true
			if l.Model == "" || max(l.Input, l.CacheWrite, l.CacheRead, l.Output) > maxTokens {
				return nil, unknown("numbers that cannot be right")
			}
		}
		if len(models) > maxModels {
			return nil, fmt.Errorf("a run used more than %d models", maxModels)
		}
		raw, err := json.Marshal(run)
		if err != nil {
			return nil, err
		}
		if size+len(raw)+1 > maxBody || len(out[len(out)-1]) == maxRuns {
			out, size = append(out, nil), 200
		}
		size += len(raw) + 1
		out[len(out)-1] = append(out[len(out)-1], run)
	}
	return out, nil
}

func put(ctx context.Context, client *http.Client, endpoint, key, version string, body []byte) (service.UsageSaved, error) {
	var out service.UsageSaved
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, endpoint, bytes.NewReader(body))
	if err != nil {
		return out, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "kura/"+version)
	res, err := client.Do(req)
	if err != nil {
		return out, fmt.Errorf("cannot reach Kura: %w", err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return out, fmt.Errorf("cannot reach Kura: %w", err)
	}
	switch {
	case res.StatusCode >= 300 && res.StatusCode < 400:
		return out, errors.New("the address of Kura leads to another one, check KURA_URL")
	case res.StatusCode == http.StatusNotFound:
		return out, errors.New("there is no Kura that takes reports at KURA_URL, perhaps an older one")
	case res.StatusCode != http.StatusOK:
		var problem struct {
			Detail string `json:"detail"`
		}
		_ = json.Unmarshal(raw, &problem)
		return out, fmt.Errorf("Kura answered %s", strings.TrimSpace(res.Status+" "+problem.Detail))
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, errors.New("what answered at KURA_URL is not Kura")
	}
	return out, nil
}
