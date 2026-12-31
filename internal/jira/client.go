package jira

import (
	"context"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/outbound"
)

// Options configures a read-only Jira client.
type Options struct {
	Kind    Kind
	BaseURL string
	// Email is required for KindCloud Basic auth and must be empty for KindServer.
	Email string
	Token string
	// Policy enforces HTTPS, public addresses, KURA_IMPORT_PRIVATE_HOSTS, and metadata blocking.
	Policy outbound.Policy
	// HTTP overrides the transport client (for example jiratest.Client()).
	// Redirects and cookies are always disabled regardless of HTTP settings.
	HTTP *http.Client
	// Now, Sleep, and Jitter replace clock, backoff sleep, and 0.7..1.3 jitter in tests.
	Now    func() time.Time
	Sleep  func(ctx context.Context, d time.Duration) error
	Jitter func() float64
	// MaxAnswerBytes overrides MaxJSONBytes when > 0.
	MaxAnswerBytes int64
	// MaxItems overrides MaxItems for page-collecting helpers when > 0.
	MaxItems int
	// MaxInlineWait overrides MaxInlineWait when > 0.
	MaxInlineWait time.Duration
}

// Client talks to one Jira Cloud or self-hosted instance. It only performs
// read operations, serializes requests, and never follows redirects.
type Client struct {
	kind   Kind
	reader *outbound.Reader
}

// New validates opts and returns a read-only Jira client.
func New(opts Options) (*Client, error) {
	if opts.Kind != KindCloud && opts.Kind != KindServer {
		return nil, &Error{Kind: ErrBadResponse, Message: "Jira kind must be cloud or server"}
	}
	rawBase := strings.TrimSpace(opts.BaseURL)
	if rawBase == "" {
		return nil, blockedErr()
	}
	if err := opts.Policy.CheckURL(rawBase); err != nil {
		if errors.Is(err, outbound.ErrBlockedAddress) || strings.Contains(err.Error(), "https") {
			return nil, blockedErr()
		}
		return nil, &Error{Kind: ErrBadResponse, Message: "invalid Jira URL"}
	}
	u, err := url.Parse(rawBase)
	if err != nil || u.RawQuery != "" || strings.ContainsAny(rawBase, "?#") || u.User != nil {
		return nil, &Error{Kind: ErrBadResponse, Message: "invalid Jira URL"}
	}
	host, _, _, ok := outbound.NormalizeHostPort(u)
	if !ok {
		return nil, blockedErr()
	}
	basePath := strings.TrimRight(u.Path, "/")
	if outbound.HasDotSegment(basePath) {
		return nil, &Error{Kind: ErrBadResponse, Message: "invalid Jira URL"}
	}
	if opts.Kind == KindCloud && host == "api.atlassian.com" {
		rest, found := strings.CutPrefix(basePath, "/ex/jira/")
		if !found || rest == "" || strings.Contains(rest, "/") {
			return nil, &Error{Kind: ErrBadResponse, Message: "invalid Jira Cloud gateway URL"}
		}
	}
	authMode := outbound.AuthBasic
	allowedPost := []string{
		"/rest/api/3/search/jql",
		"/rest/api/3/search/approximate-count",
		"/rest/api/3/changelog/bulkfetch",
	}
	if opts.Kind == KindServer {
		authMode = outbound.AuthBearer
		allowedPost = []string{"/rest/api/2/search"}
	}
	reader, err := outbound.NewReader(outbound.ReaderOptions{
		Product:          "Jira",
		BaseURL:          rawBase,
		AuthMode:         authMode,
		Email:            opts.Email,
		Token:            opts.Token,
		AllowedPostPaths: allowedPost,
		Policy:           opts.Policy,
		HTTP:             opts.HTTP,
		Now:              opts.Now,
		Sleep:            opts.Sleep,
		Jitter:           opts.Jitter,
		MaxAnswerBytes:   opts.MaxAnswerBytes,
		MaxItems:         opts.MaxItems,
		MaxInlineWait:    opts.MaxInlineWait,
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return &Client{kind: opts.Kind, reader: reader}, nil
}

// Kind returns KindCloud or KindServer.
func (c *Client) Kind() Kind { return c.kind }

// BaseURL returns the normalized Jira base URL without a trailing slash.
func (c *Client) BaseURL() string { return c.reader.BaseURL() }

func (c *Client) apiPrefix() string {
	if c.kind == KindCloud {
		return "/rest/api/3"
	}
	return "/rest/api/2"
}

func pathSegment(s string) (string, error) {
	seg, ok := outbound.PathSegment(s)
	if !ok {
		return "", &Error{Kind: ErrBadResponse, Message: "invalid Jira identifier"}
	}
	return seg, nil
}

var (
	projectKeyRe     = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)
	cursorIssueKeyRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*-[0-9]+$`)
)

func quoteJQL(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return `"` + s + `"`
}

func (c *Client) doJSON(ctx context.Context, method, relPath string, in, out any) error {
	_, err := c.doJSONSized(ctx, method, relPath, in, out)
	return err
}

func (c *Client) doJSONSized(ctx context.Context, method, relPath string, in, out any) (int64, error) {
	meta, err := c.reader.DoJSON(ctx, method, relPath, in, out)
	return meta.Bytes, mapErr(err)
}

func isStatus400(err error) bool {
	e, ok := errors.AsType[*Error](err)
	return ok && e.Kind == ErrBadResponse && e.Status == http.StatusBadRequest
}

// ServerInfo reads GET /rest/api/{2,3}/serverInfo.
func (c *Client) ServerInfo(ctx context.Context) (ServerInfo, error) {
	var out ServerInfo
	return out, c.doJSON(ctx, http.MethodGet, c.apiPrefix()+"/serverInfo", nil, &out)
}

// Myself reads GET /rest/api/{2,3}/myself to verify credentials.
func (c *Client) Myself(ctx context.Context) (User, error) {
	var out User
	return out, c.doJSON(ctx, http.MethodGet, c.apiPrefix()+"/myself", nil, &out)
}

// Projects lists projects visible to the token, bounded by MaxItems and MaxAnswerBytes.
func (c *Client) Projects(ctx context.Context) ([]Project, error) {
	if c.kind == KindServer {
		var out []Project
		err := c.doJSON(ctx, http.MethodGet, "/rest/api/2/project?expand=description,lead", nil, &out)
		return out, err
	}
	var all []Project
	seen := map[string]bool{}
	var totalBytes int64
	startAt := 0
	for {
		var page struct {
			StartAt    int       `json:"startAt"`
			MaxResults int       `json:"maxResults"`
			Total      int       `json:"total"`
			IsLast     bool      `json:"isLast"`
			Values     []Project `json:"values"`
		}
		q := url.Values{
			"startAt":    {strconv.Itoa(startAt)},
			"maxResults": {strconv.Itoa(DefaultPageSize)},
			"expand":     {"description,lead,issueTypes"},
		}
		n, err := c.doJSONSized(ctx, http.MethodGet, "/rest/api/3/project/search?"+q.Encode(), nil, &page)
		if err != nil {
			return nil, err
		}
		totalBytes += n
		if totalBytes > c.reader.MaxAnswerBytes() {
			return nil, &Error{Kind: ErrTooLarge, Message: "project list exceeded size limit"}
		}
		added := 0
		for _, p := range page.Values {
			id := p.ID
			if id == "" {
				id = p.Key
			}
			if id != "" && seen[id] {
				continue
			}
			if len(all) >= c.reader.MaxItems() {
				return nil, &Error{Kind: ErrTooLarge, Message: "project list exceeded item limit"}
			}
			if id != "" {
				seen[id] = true
			}
			all = append(all, p)
			added++
		}
		if page.IsLast || len(page.Values) == 0 || added == 0 || (page.Total > 0 && startAt+len(page.Values) >= page.Total) {
			return all, nil
		}
		startAt += len(page.Values)
	}
}

// Project reads one project's details.
func (c *Client) Project(ctx context.Context, keyOrID string) (Project, error) {
	seg, err := pathSegment(keyOrID)
	if err != nil {
		return Project{}, err
	}
	var out Project
	return out, c.doJSON(ctx, http.MethodGet, c.apiPrefix()+"/project/"+seg+"?expand=description,lead,issueTypes", nil, &out)
}

// Fields lists system and custom fields.
func (c *Client) Fields(ctx context.Context) ([]Field, error) {
	var out []Field
	return out, c.doJSON(ctx, http.MethodGet, c.apiPrefix()+"/field", nil, &out)
}

// ProjectStatuses lists issue types and their valid statuses for one project.
func (c *Client) ProjectStatuses(ctx context.Context, keyOrID string) ([]IssueTypeWithStatuses, error) {
	seg, err := pathSegment(keyOrID)
	if err != nil {
		return nil, err
	}
	var out []IssueTypeWithStatuses
	return out, c.doJSON(ctx, http.MethodGet, c.apiPrefix()+"/project/"+seg+"/statuses", nil, &out)
}

// IssueTypes lists issue types. On Cloud, passing projectID fetches project-scoped
// types including hierarchyLevel.
func (c *Client) IssueTypes(ctx context.Context, projectID string) ([]IssueType, error) {
	var out []IssueType
	rel := c.apiPrefix() + "/issuetype"
	if c.kind == KindCloud && projectID != "" {
		rel = "/rest/api/3/issuetype/project?projectId=" + url.QueryEscape(projectID)
	}
	return out, c.doJSON(ctx, http.MethodGet, rel, nil, &out)
}

// Priorities lists all issue priorities.
func (c *Client) Priorities(ctx context.Context) ([]Priority, error) {
	var out []Priority
	return out, c.doJSON(ctx, http.MethodGet, c.apiPrefix()+"/priority", nil, &out)
}

// Resolutions lists all issue resolutions.
func (c *Client) Resolutions(ctx context.Context) ([]Resolution, error) {
	var out []Resolution
	return out, c.doJSON(ctx, http.MethodGet, c.apiPrefix()+"/resolution", nil, &out)
}

// Components lists all components for a project, bounded by MaxItems and MaxAnswerBytes.
func (c *Client) Components(ctx context.Context, keyOrID string) ([]Component, error) {
	seg, err := pathSegment(keyOrID)
	if err != nil {
		return nil, err
	}
	if c.kind == KindServer {
		var out []Component
		return out, c.doJSON(ctx, http.MethodGet, "/rest/api/2/project/"+seg+"/components", nil, &out)
	}
	var all []Component
	seen := map[string]bool{}
	var totalBytes int64
	startAt := 0
	for {
		var page struct {
			StartAt int         `json:"startAt"`
			Total   int         `json:"total"`
			IsLast  bool        `json:"isLast"`
			Values  []Component `json:"values"`
		}
		q := url.Values{"startAt": {strconv.Itoa(startAt)}, "maxResults": {strconv.Itoa(DefaultPageSize)}}
		n, err := c.doJSONSized(ctx, http.MethodGet, "/rest/api/3/project/"+seg+"/component?"+q.Encode(), nil, &page)
		if err != nil {
			return nil, err
		}
		totalBytes += n
		if totalBytes > c.reader.MaxAnswerBytes() {
			return nil, &Error{Kind: ErrTooLarge, Message: "component list exceeded size limit"}
		}
		added := 0
		for _, comp := range page.Values {
			id := comp.ID
			if id == "" {
				id = comp.Name
			}
			if id != "" && seen[id] {
				continue
			}
			if len(all) >= c.reader.MaxItems() {
				return nil, &Error{Kind: ErrTooLarge, Message: "component list exceeded item limit"}
			}
			if id != "" {
				seen[id] = true
			}
			all = append(all, comp)
			added++
		}
		if page.IsLast || len(page.Values) == 0 || added == 0 || (page.Total > 0 && startAt+len(page.Values) >= page.Total) {
			return all, nil
		}
		startAt += len(page.Values)
	}
}

// Versions lists all versions (releases) for a project, bounded by MaxItems and MaxAnswerBytes.
func (c *Client) Versions(ctx context.Context, keyOrID string) ([]Version, error) {
	seg, err := pathSegment(keyOrID)
	if err != nil {
		return nil, err
	}
	if c.kind == KindServer {
		var out []Version
		return out, c.doJSON(ctx, http.MethodGet, "/rest/api/2/project/"+seg+"/versions", nil, &out)
	}
	var all []Version
	seen := map[string]bool{}
	var totalBytes int64
	startAt := 0
	for {
		var page struct {
			StartAt int       `json:"startAt"`
			Total   int       `json:"total"`
			IsLast  bool      `json:"isLast"`
			Values  []Version `json:"values"`
		}
		q := url.Values{"startAt": {strconv.Itoa(startAt)}, "maxResults": {strconv.Itoa(DefaultPageSize)}}
		n, err := c.doJSONSized(ctx, http.MethodGet, "/rest/api/3/project/"+seg+"/version?"+q.Encode(), nil, &page)
		if err != nil {
			return nil, err
		}
		totalBytes += n
		if totalBytes > c.reader.MaxAnswerBytes() {
			return nil, &Error{Kind: ErrTooLarge, Message: "version list exceeded size limit"}
		}
		added := 0
		for _, ver := range page.Values {
			id := ver.ID
			if id == "" {
				id = ver.Name
			}
			if id != "" && seen[id] {
				continue
			}
			if len(all) >= c.reader.MaxItems() {
				return nil, &Error{Kind: ErrTooLarge, Message: "version list exceeded item limit"}
			}
			if id != "" {
				seen[id] = true
			}
			all = append(all, ver)
			added++
		}
		if page.IsLast || len(page.Values) == 0 || added == 0 || (page.Total > 0 && startAt+len(page.Values) >= page.Total) {
			return all, nil
		}
		startAt += len(page.Values)
	}
}

// Sprint reads a single sprint from GET /rest/agile/1.0/sprint/{id}.
func (c *Client) Sprint(ctx context.Context, id int64) (Sprint, error) {
	if id <= 0 {
		return Sprint{}, &Error{Kind: ErrBadResponse, Message: "invalid sprint identifier"}
	}
	var out Sprint
	if err := c.doJSON(ctx, http.MethodGet, "/rest/agile/1.0/sprint/"+strconv.FormatInt(id, 10), nil, &out); err != nil {
		return Sprint{}, err
	}
	if out.BoardID == 0 && out.OriginBoardID != 0 {
		out.BoardID = out.OriginBoardID
	}
	if out.OriginBoardID == 0 && out.BoardID != 0 {
		out.OriginBoardID = out.BoardID
	}
	return out, nil
}

// ApproximateCount returns an estimated (Cloud) or exact (Server) issue count for projectKey.
func (c *Client) ApproximateCount(ctx context.Context, projectKey string) (int64, error) {
	if !projectKeyRe.MatchString(projectKey) {
		return 0, &Error{Kind: ErrBadResponse, Message: "invalid project key"}
	}
	jql := "project = " + quoteJQL(projectKey)
	if c.kind == KindCloud {
		var out struct {
			Count int64 `json:"count"`
		}
		err := c.doJSON(ctx, http.MethodPost, "/rest/api/3/search/approximate-count", map[string]any{"jql": jql}, &out)
		return out.Count, err
	}
	var out struct {
		Total int64 `json:"total"`
	}
	err := c.doJSON(ctx, http.MethodPost, "/rest/api/2/search", map[string]any{
		"jql":        jql,
		"maxResults": 0,
		"fields":     []string{"id"},
	}, &out)
	return out.Total, err
}

// MaxIssueNumber returns the highest numeric issue key suffix currently visible
// in projectKey, or 0 when the project has no issues.
func (c *Client) MaxIssueNumber(ctx context.Context, projectKey string) (int64, error) {
	if !projectKeyRe.MatchString(projectKey) {
		return 0, &Error{Kind: ErrBadResponse, Message: "invalid project key"}
	}
	page, err := c.SearchPage(ctx, SearchRequest{
		ProjectKey: projectKey,
		JQL:        "project = " + quoteJQL(projectKey) + " ORDER BY key DESC",
		Fields:     []string{"key"},
		PageSize:   1,
	})
	if err != nil {
		return 0, err
	}
	if len(page.Issues) == 0 {
		return 0, nil
	}
	n, _ := ParseIssueNumber(page.Issues[0].Key)
	return n, nil
}

// SearchPage reads one page of issues. If the JSON response exceeds MaxJSONBytes,
// it halves the page size down to 1. If a single issue still exceeds the limit,
// it re-reads that position with only the key field and returns the issue key and
// next cursor alongside ErrTooLarge so the caller can report it and continue.
func (c *Client) SearchPage(ctx context.Context, req SearchRequest) (SearchPage, error) {
	if req.JQL == "" && !projectKeyRe.MatchString(req.ProjectKey) {
		return SearchPage{}, &Error{Kind: ErrBadResponse, Message: "invalid project key"}
	}
	pageSize := req.PageSize
	if pageSize <= 0 {
		pageSize = DefaultPageSize
	}
	if c.kind == KindCloud {
		return c.searchCloud(ctx, req, pageSize)
	}
	return c.searchServer(ctx, req, pageSize)
}

func (c *Client) searchCloud(ctx context.Context, req SearchRequest, pageSize int) (SearchPage, error) {
	jql := req.JQL
	if jql == "" {
		jql = "project = " + quoteJQL(req.ProjectKey) + " ORDER BY key ASC"
	}
	halved := 0
	for {
		body := map[string]any{
			"jql":        jql,
			"maxResults": pageSize,
		}
		if len(req.Fields) > 0 {
			body["fields"] = req.Fields
		}
		if len(req.Expand) > 0 {
			body["expand"] = strings.Join(req.Expand, ",")
		}
		if req.Cursor.NextPageToken != "" {
			body["nextPageToken"] = req.Cursor.NextPageToken
		}
		var raw struct {
			Issues        []Issue                `json:"issues"`
			Names         map[string]string      `json:"names"`
			Schema        map[string]FieldSchema `json:"schema"`
			NextPageToken string                 `json:"nextPageToken"`
			IsLast        bool                   `json:"isLast"`
		}
		reqBody := body
		tooLargeStub := false
		err := c.doJSON(ctx, http.MethodPost, "/rest/api/3/search/jql", body, &raw)
		if err != nil && KindOf(err) == ErrTooLarge {
			if pageSize > 1 {
				pageSize = max(pageSize/2, 1)
				halved = pageSize
				continue
			}
			// Re-read just this issue's key so the caller can report it and advance past it.
			stubBody := maps.Clone(body)
			stubBody["fields"] = []string{"key"}
			delete(stubBody, "expand")
			reqBody = stubBody
			raw.Issues, raw.Names, raw.Schema, raw.NextPageToken, raw.IsLast = nil, nil, nil, "", false
			stubErr := c.doJSON(ctx, http.MethodPost, "/rest/api/3/search/jql", stubBody, &raw)
			if stubErr == nil {
				tooLargeStub = true
				err = nil
			} else {
				err = stubErr
			}
		}
		if err != nil {
			if req.Cursor.NextPageToken != "" && isStatus400(err) {
				probe := maps.Clone(reqBody)
				delete(probe, "nextPageToken")
				if perr := c.doJSON(ctx, http.MethodPost, "/rest/api/3/search/jql", probe, nil); perr != nil {
					return SearchPage{}, perr
				}
				return SearchPage{}, &Error{Kind: ErrTokenExpired, Status: http.StatusBadRequest, Message: "next page token expired or invalid"}
			}
			return SearchPage{}, err
		}
		isLast := raw.IsLast || raw.NextPageToken == ""
		var next Cursor
		if !isLast {
			next.NextPageToken = raw.NextPageToken
		}
		page := SearchPage{
			Issues:   raw.Issues,
			Names:    raw.Names,
			Schema:   raw.Schema,
			IsLast:   isLast,
			Next:     next,
			HalvedTo: halved,
		}
		if tooLargeStub && len(raw.Issues) > 0 {
			return page, &Error{Kind: ErrTooLarge, Status: http.StatusOK, Message: "issue exceeded size limit"}
		}
		return page, nil
	}
}

func (c *Client) searchServer(ctx context.Context, req SearchRequest, pageSize int) (SearchPage, error) {
	useKeyCursor := req.JQL == "" && req.ProjectKey != ""
	candidates := []string{req.Cursor.AfterKey}
	// If AfterKey fails (e.g. deleted or moved), step back through earlier known keys.
	if useKeyCursor && req.Cursor.AfterKey != "" {
		for i := len(req.Cursor.PrevKeys) - 1; i >= 0; i-- {
			k := req.Cursor.PrevKeys[i]
			if k != "" && k != req.Cursor.AfterKey && cursorIssueKeyRe.MatchString(k) {
				candidates = append(candidates, k)
			}
		}
	}
	seenPrev := make(map[string]bool, len(req.Cursor.PrevKeys))
	for _, k := range req.Cursor.PrevKeys {
		seenPrev[k] = true
	}

	halved := 0
	baseChecked := false
	for ci, afterKey := range candidates {
		if afterKey != "" && !cursorIssueKeyRe.MatchString(afterKey) {
			return SearchPage{}, &Error{Kind: ErrBadResponse, Message: "invalid issue key cursor"}
		}
		startAt := req.Cursor.StartAt
		if afterKey != "" {
			startAt = 0
		}
		jql := req.JQL
		if jql == "" {
			if afterKey != "" {
				jql = "project = " + quoteJQL(req.ProjectKey) + " AND key > " + quoteJQL(afterKey) + " ORDER BY key ASC"
			} else {
				jql = "project = " + quoteJQL(req.ProjectKey) + " ORDER BY key ASC"
			}
		}
		curSize := pageSize
		stepBack := false
		for {
			body := map[string]any{
				"jql":        jql,
				"startAt":    startAt,
				"maxResults": curSize,
			}
			if len(req.Fields) > 0 {
				body["fields"] = req.Fields
			}
			if len(req.Expand) > 0 {
				body["expand"] = req.Expand
			}
			var raw struct {
				StartAt         int                    `json:"startAt"`
				MaxResults      int                    `json:"maxResults"`
				Total           int                    `json:"total"`
				MaxResultWindow int                    `json:"maxResultWindow"`
				Issues          []Issue                `json:"issues"`
				Names           map[string]string      `json:"names"`
				Schema          map[string]FieldSchema `json:"schema"`
			}
			reqBody := body
			tooLargeStub := false
			err := c.doJSON(ctx, http.MethodPost, "/rest/api/2/search", body, &raw)
			if err != nil && KindOf(err) == ErrTooLarge {
				if curSize > 1 {
					curSize = max(curSize/2, 1)
					halved = curSize
					continue
				}
				// Re-read just this issue's key so the caller can report it and advance past it.
				stubBody := maps.Clone(body)
				stubBody["fields"] = []string{"key"}
				delete(stubBody, "expand")
				reqBody = stubBody
				raw.StartAt, raw.MaxResults, raw.Total, raw.MaxResultWindow = 0, 0, 0, 0
				raw.Issues, raw.Names, raw.Schema = nil, nil, nil
				stubErr := c.doJSON(ctx, http.MethodPost, "/rest/api/2/search", stubBody, &raw)
				if stubErr == nil {
					tooLargeStub = true
					err = nil
				} else {
					err = stubErr
				}
			}
			if err != nil {
				if useKeyCursor && afterKey != "" && isStatus400(err) {
					if !baseChecked {
						probe := maps.Clone(reqBody)
						probe["jql"] = "project = " + quoteJQL(req.ProjectKey) + " ORDER BY key ASC"
						probe["startAt"] = 0
						if perr := c.doJSON(ctx, http.MethodPost, "/rest/api/2/search", probe, nil); perr != nil {
							return SearchPage{}, perr
						}
						baseChecked = true
					}
					if ci < len(candidates)-1 {
						stepBack = true
						break
					}
					return SearchPage{}, &Error{Kind: ErrInvalidKeyCursor, Status: http.StatusBadRequest, Message: "issue key cursor is no longer valid"}
				}
				return SearchPage{}, err
			}
			rawCount := len(raw.Issues)
			issues := raw.Issues
			if ci > 0 {
				// Filter out already-seen keys returned because we stepped back.
				issues = make([]Issue, 0, rawCount)
				for _, iss := range raw.Issues {
					if !seenPrev[iss.Key] {
						issues = append(issues, iss)
					}
				}
			}
			isLast := rawCount == 0 || (raw.Total > 0 && startAt+rawCount >= raw.Total)
			var next Cursor
			if !isLast {
				if useKeyCursor {
					lastKey := raw.Issues[rawCount-1].Key
					// Keep the newest MaxPrevKeys distinct keys in order.
					merged := slices.Clone(req.Cursor.PrevKeys)
					for _, iss := range raw.Issues {
						if iss.Key != "" && !slices.Contains(merged, iss.Key) {
							merged = append(merged, iss.Key)
						}
					}
					if len(merged) > MaxPrevKeys {
						merged = merged[len(merged)-MaxPrevKeys:]
					}
					next = Cursor{AfterKey: lastKey, PrevKeys: merged}
				} else {
					next = Cursor{StartAt: startAt + rawCount}
				}
			}
			page := SearchPage{
				Issues:          issues,
				Names:           raw.Names,
				Schema:          raw.Schema,
				Total:           raw.Total,
				MaxResultWindow: raw.MaxResultWindow,
				IsLast:          isLast,
				Next:            next,
				HalvedTo:        halved,
			}
			if tooLargeStub && len(issues) > 0 {
				return page, &Error{Kind: ErrTooLarge, Status: http.StatusOK, Message: "issue exceeded size limit"}
			}
			return page, nil
		}
		if stepBack {
			continue
		}
	}
	return SearchPage{}, &Error{Kind: ErrInvalidKeyCursor, Status: http.StatusBadRequest, Message: "issue key cursor is no longer valid"}
}

// Issue reads a single issue.
func (c *Client) Issue(ctx context.Context, keyOrID string, fields, expand []string) (Issue, error) {
	seg, err := pathSegment(keyOrID)
	if err != nil {
		return Issue{}, err
	}
	q := url.Values{}
	if len(fields) > 0 {
		q.Set("fields", strings.Join(fields, ","))
	}
	if len(expand) > 0 {
		q.Set("expand", strings.Join(expand, ","))
	}
	rel := c.apiPrefix() + "/issue/" + seg
	if len(q) > 0 {
		rel += "?" + q.Encode()
	}
	var out Issue
	return out, c.doJSON(ctx, http.MethodGet, rel, nil, &out)
}

// Comments reads one page of comments for an issue.
func (c *Client) Comments(ctx context.Context, keyOrID string, startAt, maxResults int) (CommentPage, error) {
	page, _, err := c.commentsSized(ctx, keyOrID, startAt, maxResults)
	return page, err
}

func (c *Client) commentsSized(ctx context.Context, keyOrID string, startAt, maxResults int) (CommentPage, int64, error) {
	seg, err := pathSegment(keyOrID)
	if err != nil {
		return CommentPage{}, 0, err
	}
	if maxResults <= 0 {
		maxResults = DefaultPageSize
	}
	q := url.Values{
		"startAt":    {strconv.Itoa(startAt)},
		"maxResults": {strconv.Itoa(maxResults)},
		"orderBy":    {"created"},
	}
	var out CommentPage
	n, err := c.doJSONSized(ctx, http.MethodGet, c.apiPrefix()+"/issue/"+seg+"/comment?"+q.Encode(), nil, &out)
	return out, n, err
}

// RemainingComments returns all comments for an issue. When embedded.Total exceeds
// len(embedded.Comments) or embedded.StartAt is non-zero, it reads the full list
// from offset 0 and drops repeated IDs, bounded by MaxItems and MaxAnswerBytes.
func (c *Client) RemainingComments(ctx context.Context, keyOrID string, embedded CommentPage) ([]Comment, error) {
	if embedded.StartAt == 0 && embedded.Total <= len(embedded.Comments) {
		return slices.Clone(embedded.Comments), nil
	}
	var out []Comment
	seen := map[string]bool{}
	var totalBytes int64
	startAt := 0
	for {
		page, n, err := c.commentsSized(ctx, keyOrID, startAt, DefaultPageSize)
		if err != nil {
			return nil, err
		}
		totalBytes += n
		if totalBytes > c.reader.MaxAnswerBytes() {
			return nil, &Error{Kind: ErrTooLarge, Message: "comment list exceeded size limit"}
		}
		if len(page.Comments) == 0 {
			break
		}
		added := 0
		for _, cm := range page.Comments {
			if cm.ID != "" && seen[cm.ID] {
				continue
			}
			if len(out) >= c.reader.MaxItems() {
				return nil, &Error{Kind: ErrTooLarge, Message: "comment list exceeded item limit"}
			}
			if cm.ID != "" {
				seen[cm.ID] = true
			}
			out = append(out, cm)
			added++
		}
		if added == 0 {
			break
		}
		startAt += len(page.Comments)
		if page.Total > 0 && startAt >= page.Total {
			break
		}
	}
	return out, nil
}

// Worklogs reads one page of work logs for an issue.
func (c *Client) Worklogs(ctx context.Context, keyOrID string, startAt, maxResults int) (WorklogPage, error) {
	page, _, err := c.worklogsSized(ctx, keyOrID, startAt, maxResults)
	return page, err
}

func (c *Client) worklogsSized(ctx context.Context, keyOrID string, startAt, maxResults int) (WorklogPage, int64, error) {
	seg, err := pathSegment(keyOrID)
	if err != nil {
		return WorklogPage{}, 0, err
	}
	if maxResults <= 0 {
		maxResults = DefaultPageSize
	}
	q := url.Values{
		"startAt":    {strconv.Itoa(startAt)},
		"maxResults": {strconv.Itoa(maxResults)},
	}
	var out WorklogPage
	n, err := c.doJSONSized(ctx, http.MethodGet, c.apiPrefix()+"/issue/"+seg+"/worklog?"+q.Encode(), nil, &out)
	return out, n, err
}

// RemainingWorklogs returns all work logs for an issue. When embedded.Total exceeds
// len(embedded.Worklogs) or embedded.StartAt is non-zero, it reads the full list
// from offset 0 and drops repeated IDs, bounded by MaxItems and MaxAnswerBytes.
func (c *Client) RemainingWorklogs(ctx context.Context, keyOrID string, embedded WorklogPage) ([]Worklog, error) {
	if embedded.StartAt == 0 && embedded.Total <= len(embedded.Worklogs) {
		return slices.Clone(embedded.Worklogs), nil
	}
	var out []Worklog
	seen := map[string]bool{}
	var totalBytes int64
	startAt := 0
	for {
		page, n, err := c.worklogsSized(ctx, keyOrID, startAt, DefaultPageSize)
		if err != nil {
			return nil, err
		}
		totalBytes += n
		if totalBytes > c.reader.MaxAnswerBytes() {
			return nil, &Error{Kind: ErrTooLarge, Message: "worklog list exceeded size limit"}
		}
		if len(page.Worklogs) == 0 {
			break
		}
		added := 0
		for _, wl := range page.Worklogs {
			if wl.ID != "" && seen[wl.ID] {
				continue
			}
			if len(out) >= c.reader.MaxItems() {
				return nil, &Error{Kind: ErrTooLarge, Message: "worklog list exceeded item limit"}
			}
			if wl.ID != "" {
				seen[wl.ID] = true
			}
			out = append(out, wl)
			added++
		}
		if added == 0 {
			break
		}
		startAt += len(page.Worklogs)
		if page.Total > 0 && startAt >= page.Total {
			break
		}
	}
	return out, nil
}

// RemoteLinks lists remote (web) links attached to an issue.
func (c *Client) RemoteLinks(ctx context.Context, keyOrID string) ([]RemoteLink, error) {
	seg, err := pathSegment(keyOrID)
	if err != nil {
		return nil, err
	}
	var out []RemoteLink
	return out, c.doJSON(ctx, http.MethodGet, c.apiPrefix()+"/issue/"+seg+"/remotelink", nil, &out)
}

// IssueChangelog reads change history for one issue. On Cloud it pages
// GET /rest/api/3/issue/{key}/changelog; on self-hosted Jira it reads
// GET /rest/api/2/issue/{key}?fields=key&expand=changelog and slices by startAt,
// setting IsLast when all entries have been returned or startAt is past the end.
func (c *Client) IssueChangelog(ctx context.Context, keyOrID string, startAt, maxResults int) (ChangelogPage, error) {
	if c.kind == KindServer {
		iss, err := c.Issue(ctx, keyOrID, []string{"key"}, []string{"changelog"})
		if err != nil {
			return ChangelogPage{}, err
		}
		if iss.Changelog == nil {
			return ChangelogPage{IsLast: true}, nil
		}
		cl := *iss.Changelog
		if startAt < 0 {
			startAt = 0
		}
		if startAt >= len(cl.Histories) {
			return ChangelogPage{
				StartAt:    startAt,
				MaxResults: cl.MaxResults,
				Total:      cl.Total,
				IsLast:     true,
			}, nil
		}
		if startAt > 0 {
			cl.Histories = cl.Histories[startAt:]
		}
		cl.StartAt = startAt
		if cl.Total <= 0 || startAt+len(cl.Histories) >= cl.Total {
			cl.IsLast = true
		}
		return cl, nil
	}
	seg, err := pathSegment(keyOrID)
	if err != nil {
		return ChangelogPage{}, err
	}
	if maxResults <= 0 {
		maxResults = 100
	}
	q := url.Values{
		"startAt":    {strconv.Itoa(startAt)},
		"maxResults": {strconv.Itoa(maxResults)},
	}
	var out ChangelogPage
	return out, c.doJSON(ctx, http.MethodGet, "/rest/api/3/issue/"+seg+"/changelog?"+q.Encode(), nil, &out)
}

// BulkChangelogs fetches changelogs for up to 1,000 issues via Cloud POST /rest/api/3/changelog/bulkfetch.
func (c *Client) BulkChangelogs(ctx context.Context, issueIDsOrKeys []string, maxResults int, nextPageToken string) (BulkChangelogPage, error) {
	if c.kind != KindCloud {
		return BulkChangelogPage{}, &Error{Kind: ErrBadResponse, Message: "bulk changelog fetch is only available on Jira Cloud"}
	}
	if len(issueIDsOrKeys) == 0 || len(issueIDsOrKeys) > MaxBulkIssues {
		return BulkChangelogPage{}, &Error{Kind: ErrBadResponse, Message: "bulk changelog fetch expects 1 to 1000 issues"}
	}
	body := map[string]any{
		"issueIdsOrKeys": issueIDsOrKeys,
	}
	if maxResults > 0 {
		body["maxResults"] = maxResults
	}
	if nextPageToken != "" {
		body["nextPageToken"] = nextPageToken
	}
	var out BulkChangelogPage
	return out, c.doJSON(ctx, http.MethodPost, "/rest/api/3/changelog/bulkfetch", body, &out)
}

// DownloadAttachment streams an attachment into dst up to maxBytes (no limit if maxBytes <= 0).
// Cloud requests /rest/api/3/attachment/content/{id}?redirect=false.
// Self-hosted requests att.Content only when scheme, host, port, and path prefix match the Jira base URL.
// Redirects are never followed. Write errors from dst are returned directly rather than as ErrUnreachable.
func (c *Client) DownloadAttachment(ctx context.Context, att Attachment, maxBytes int64, dst io.Writer) (int64, error) {
	if maxBytes > 0 && att.Size > maxBytes {
		return 0, &Error{Kind: ErrTooLarge, Message: "attachment exceeded size limit"}
	}
	var target string
	if c.kind == KindCloud {
		seg, err := pathSegment(string(att.ID))
		if err != nil {
			return 0, err
		}
		target = c.reader.BaseURL() + "/rest/api/3/attachment/content/" + seg + "?redirect=false"
	} else {
		if att.Content == "" {
			return 0, &Error{Kind: ErrBadResponse, Message: "attachment has no download address"}
		}
		target = att.Content
	}
	n, err := c.reader.Download(ctx, target, maxBytes, dst)
	return n, mapErr(err)
}
