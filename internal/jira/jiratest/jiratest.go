// Package jiratest provides an in-memory fake Jira supporting both Jira Cloud
// (/rest/api/3) and self-hosted Jira Data Center / Server (/rest/api/2).
// All default names and credentials are made up.
package jiratest

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/emresimseeek/kura/internal/jira"
)

// Call records one request received by Fake.
type Call struct {
	Method     string
	Host       string
	Path       string
	RawQuery   string
	AuthHeader string
}

// Fault injects a single HTTP error, redirect, broken JSON body, or dropped connection.
type Fault struct {
	// MatchPath, when non-empty, applies the fault only to requests whose Path matches.
	MatchPath    string
	Status       int
	RetryAfter   string
	Location     string
	Body         string
	CloseConn    bool
	TruncateBody bool
	NearLimit    bool
}

// FakeAttachment holds metadata and content bytes for a fake attachment.
type FakeAttachment struct {
	Meta jira.Attachment
	Data []byte
}

// FakeIssue holds all data for one fake issue.
type FakeIssue struct {
	ID          string
	Key         string
	Fields      map[string]any
	Comments    []jira.Comment
	Worklogs    []jira.Worklog
	RemoteLinks []jira.RemoteLink
	Attachments []FakeAttachment
	Changelogs  []jira.Changelog
	Deleted     bool
	Moved       bool
}

// Fake simulates Jira Cloud or self-hosted Jira in memory.
type Fake struct {
	mu              sync.Mutex
	kind            jira.Kind
	baseURL         string
	basePath        string
	email           string
	token           string
	now             time.Time
	pageSize        int
	maxResultWindow int
	embeddedLimit   int
	nearLimit       bool
	expireTokens    bool
	expiredTokens   map[string]bool
	cursorErrMsg    string
	nextTokenSeq    int
	tokens          map[string]int
	serverInfo      jira.ServerInfo
	myself          jira.User
	projects        []jira.Project
	fields          []jira.Field
	statuses        map[string][]jira.IssueTypeWithStatuses
	issueTypes      map[string][]jira.IssueType
	priorities      []jira.Priority
	resolutions     []jira.Resolution
	components      map[string][]jira.Component
	versions        map[string][]jira.Version
	sprints         map[int64]jira.Sprint
	issues          map[string][]*FakeIssue
	attachments     map[string]FakeAttachment
	faults          []Fault
	calls           []Call
	sleeps          []time.Duration
}

// New creates a Fake Jira with made-up defaults.
func New(kind jira.Kind) *Fake {
	base := "https://team.example.atlassian.net"
	email := "importer@example.com"
	tok := "fake-cloud-" + "token-0001"
	dep := "Cloud"
	title := "Example Jira Cloud"
	if kind == jira.KindServer {
		base = "https://jira.example.internal"
		email = ""
		tok = "fake-server-" + "pat-0001"
		dep = "Server"
		title = "Example Jira Server"
	}
	u, _ := url.Parse(base)
	return &Fake{
		kind:            kind,
		baseURL:         base,
		basePath:        strings.TrimRight(u.Path, "/"),
		email:           email,
		token:           tok,
		now:             time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC),
		pageSize:        jira.DefaultPageSize,
		maxResultWindow: 10_000,
		embeddedLimit:   20,
		expiredTokens:   map[string]bool{},
		tokens:          map[string]int{},
		serverInfo: jira.ServerInfo{
			BaseURL:        base,
			Version:        "10.0.0",
			DeploymentType: dep,
			ServerTitle:    title,
			ServerTimeZone: "UTC",
		},
		myself: jira.User{
			AccountID:   "acc-importer",
			Name:        "importer",
			Key:         "JIRAUSER1",
			DisplayName: "Import Bot",
			Active:      true,
		},
		statuses:    map[string][]jira.IssueTypeWithStatuses{},
		issueTypes:  map[string][]jira.IssueType{},
		components:  map[string][]jira.Component{},
		versions:    map[string][]jira.Version{},
		sprints:     map[int64]jira.Sprint{},
		issues:      map[string][]*FakeIssue{},
		attachments: map[string]FakeAttachment{},
	}
}

// BaseURL returns the configured base URL.
func (f *Fake) BaseURL() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.baseURL
}

// SetBaseURL changes the base URL (including optional context path such as /jira).
func (f *Fake) SetBaseURL(raw string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	raw = strings.TrimRight(raw, "/")
	u, _ := url.Parse(raw)
	f.baseURL = raw
	if u != nil {
		f.basePath = strings.TrimRight(u.Path, "/")
	}
	f.serverInfo.BaseURL = raw
}

// Email returns the Cloud email.
func (f *Fake) Email() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.email
}

// Token returns the configured token.
func (f *Fake) Token() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.token
}

// SetAuth overrides the accepted credentials.
func (f *Fake) SetAuth(email, token string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.email, f.token = email, token
}

// Now returns the fake clock time.
func (f *Fake) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

// Sleeps returns durations requested by the client's Sleep hook.
func (f *Fake) Sleeps() []time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.sleeps)
}

// Calls returns all requests received so far.
func (f *Fake) Calls() []Call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// ResetCalls clears the recorded call list.
func (f *Fake) ResetCalls() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = nil
}

// SetPageSize caps the number of items returned per page.
func (f *Fake) SetPageSize(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pageSize = n
}

// SetMaxResultWindow sets the self-hosted search window limit.
func (f *Fake) SetMaxResultWindow(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.maxResultWindow = n
}

// SetEmbeddedLimit caps how many comments/worklogs are embedded inside search issues.
func (f *Fake) SetEmbeddedLimit(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.embeddedLimit = n
}

// SetNearLimit toggles the X-RateLimit-NearLimit: true response header.
func (f *Fake) SetNearLimit(on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nearLimit = on
}

// SetExpireNextPageTokens makes all future Cloud nextPageToken values be rejected.
func (f *Fake) SetExpireNextPageTokens(on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.expireTokens = on
}

// QueueFault queues faults served in FIFO order.
func (f *Fake) QueueFault(faults ...Fault) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.faults = append(f.faults, faults...)
}

// AddProject registers a project.
func (f *Fake) AddProject(p jira.Project) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.projects = append(f.projects, p)
}

// AddField registers a system or custom field.
func (f *Fake) AddField(field jira.Field) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fields = append(f.fields, field)
}

// SetStatuses sets valid statuses per issue type for a project.
func (f *Fake) SetStatuses(projectKey string, s []jira.IssueTypeWithStatuses) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statuses[projectKey] = slices.Clone(s)
}

// SetIssueTypes sets issue types for a project (or "" for global).
func (f *Fake) SetIssueTypes(projectKey string, types []jira.IssueType) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.issueTypes[projectKey] = slices.Clone(types)
}

// SetPriorities sets the priority list.
func (f *Fake) SetPriorities(p []jira.Priority) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.priorities = slices.Clone(p)
}

// SetResolutions sets the resolution list.
func (f *Fake) SetResolutions(r []jira.Resolution) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resolutions = slices.Clone(r)
}

// SetComponents sets components for a project.
func (f *Fake) SetComponents(projectKey string, c []jira.Component) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.components[projectKey] = slices.Clone(c)
}

// SetVersions sets versions for a project.
func (f *Fake) SetVersions(projectKey string, v []jira.Version) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.versions[projectKey] = slices.Clone(v)
}

// AddSprint registers a sprint.
func (f *Fake) AddSprint(s jira.Sprint) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sprints[s.ID] = s
}

// AddIssue appends an issue to projectKey and registers its attachments.
func (f *Fake) AddIssue(projectKey string, iss FakeIssue) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := iss
	cp.Fields = maps.Clone(iss.Fields)
	if cp.Fields == nil {
		cp.Fields = map[string]any{}
	}
	for i := range cp.Attachments {
		att := cp.Attachments[i]
		if att.Meta.Content == "" {
			if f.kind == jira.KindCloud {
				att.Meta.Content = f.baseURL + "/rest/api/3/attachment/content/" + string(att.Meta.ID)
			} else {
				att.Meta.Content = f.baseURL + "/secure/attachment/" + string(att.Meta.ID) + "/" + url.PathEscape(att.Meta.Filename)
			}
		}
		if att.Meta.Size == 0 {
			att.Meta.Size = int64(len(att.Data))
		}
		cp.Attachments[i] = att
		f.attachments[string(att.Meta.ID)] = att
	}
	f.issues[projectKey] = append(f.issues[projectKey], &cp)
}

// DeleteIssue marks an issue deleted so queries referencing `key > <key>` return 400.
func (f *Fake) DeleteIssue(key string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, list := range f.issues {
		for _, iss := range list {
			if iss.Key == key {
				iss.Deleted = true
				return
			}
		}
	}
}

// MoveIssue marks an issue moved so queries referencing `key > <key>` return
// Jira Data Center's moved-key HTTP 400 message.
func (f *Fake) MoveIssue(key string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, list := range f.issues {
		for _, iss := range list {
			if iss.Key == key {
				iss.Moved = true
				return
			}
		}
	}
}

// SetKeyCursorError overrides the HTTP 400 error text returned for deleted or
// moved keys (for example to simulate a non-English Jira instance).
func (f *Fake) SetKeyCursorError(msg string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cursorErrMsg = msg
}

// UpdateIssue changes an issue in place, as work that goes on in Jira does.
func (f *Fake) UpdateIssue(key string, change func(*FakeIssue)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if iss := f.findIssue(key); iss != nil {
		change(iss)
	}
}

// DeleteComment removes a comment from an issue.
func (f *Fake) DeleteComment(issueKey, commentID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	iss := f.findIssue(issueKey)
	if iss == nil {
		return
	}
	iss.Comments = slices.DeleteFunc(iss.Comments, func(c jira.Comment) bool {
		return c.ID == commentID
	})
}

// DeleteWorklog removes a work log from an issue.
func (f *Fake) DeleteWorklog(issueKey, worklogID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	iss := f.findIssue(issueKey)
	if iss == nil {
		return
	}
	iss.Worklogs = slices.DeleteFunc(iss.Worklogs, func(w jira.Worklog) bool {
		return w.ID == worklogID
	})
}

// Client returns an in-memory *http.Client that fails requests to any other host.
func (f *Fake) Client() *http.Client {
	return &http.Client{Transport: wire{f: f}}
}

// JiraClient returns a *jira.Client wired directly to f with its fake clock and sleep recorder.
func (f *Fake) JiraClient(modify ...func(*jira.Options)) (*jira.Client, error) {
	opts := jira.Options{
		Kind:    f.kind,
		BaseURL: f.BaseURL(),
		Email:   f.Email(),
		Token:   f.Token(),
		HTTP:    f.Client(),
		Now:     f.Now,
		Sleep: func(ctx context.Context, d time.Duration) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			f.mu.Lock()
			f.sleeps = append(f.sleeps, d)
			f.now = f.now.Add(d)
			f.mu.Unlock()
			return nil
		},
		Jitter: func() float64 { return 1.0 },
	}
	for _, fn := range modify {
		fn(&opts)
	}
	return jira.New(opts)
}

type wire struct{ f *Fake }

type truncatedBody struct {
	data []byte
	sent bool
}

func (t *truncatedBody) Read(p []byte) (int, error) {
	if t.sent {
		return 0, io.ErrUnexpectedEOF
	}
	n := copy(p, t.data)
	t.data = t.data[n:]
	if len(t.data) == 0 {
		t.sent = true
		return n, io.ErrUnexpectedEOF
	}
	return n, nil
}

func (t *truncatedBody) Close() error { return nil }

func (w wire) RoundTrip(r *http.Request) (*http.Response, error) {
	base, err := url.Parse(w.f.BaseURL())
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(r.URL.Scheme, base.Scheme) || !strings.EqualFold(r.URL.Host, base.Host) {
		return nil, errors.New("unexpected request to " + r.URL.Host)
	}
	in := r.Clone(r.Context())
	if in.Body == nil {
		in.Body = http.NoBody
	}
	rec := httptest.NewRecorder()
	var truncated bool
	if !w.f.serve(rec, in, &truncated) {
		return nil, errors.New("connection closed")
	}
	res := rec.Result()
	res.Request = r
	if truncated {
		data, _ := io.ReadAll(res.Body)
		_ = res.Body.Close()
		res.Body = &truncatedBody{data: data}
	}
	return res, nil
}

// ServeHTTP handles HTTP requests over a network listener.
func (f *Fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var truncated bool
	if !f.serve(w, r, &truncated) || truncated {
		panic(http.ErrAbortHandler)
	}
}

func (f *Fake) expectedAuth() string {
	if f.kind == jira.KindCloud {
		return "Basic " + base64.StdEncoding.EncodeToString([]byte(f.email+":"+f.token))
	}
	return "Bearer " + f.token
}

func (f *Fake) writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *Fake) popFaultLocked(path string) (Fault, bool) {
	for i, flt := range f.faults {
		if flt.MatchPath == "" || flt.MatchPath == path {
			f.faults = append(f.faults[:i], f.faults[i+1:]...)
			return flt, true
		}
	}
	return Fault{}, false
}

func (f *Fake) serve(w http.ResponseWriter, r *http.Request, truncated *bool) bool {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.calls = append(f.calls, Call{
		Method:     r.Method,
		Host:       r.Host,
		Path:       r.URL.Path,
		RawQuery:   r.URL.RawQuery,
		AuthHeader: r.Header.Get("Authorization"),
	})
	if f.nearLimit {
		w.Header().Set("X-RateLimit-NearLimit", "true")
	}
	if flt, ok := f.popFaultLocked(r.URL.Path); ok {
		if flt.NearLimit {
			w.Header().Set("X-RateLimit-NearLimit", "true")
		}
		if flt.CloseConn {
			return false
		}
		if flt.RetryAfter != "" {
			w.Header().Set("Retry-After", flt.RetryAfter)
		}
		if flt.Location != "" {
			w.Header().Set("Location", flt.Location)
		}
		status := flt.Status
		if status == 0 {
			if flt.TruncateBody {
				status = http.StatusOK
			} else {
				status = http.StatusInternalServerError
			}
		}
		w.Header().Set("Content-Type", "application/json")
		if flt.TruncateBody {
			w.Header().Set("Content-Length", strconv.Itoa(len(flt.Body)+128))
			w.WriteHeader(status)
			_, _ = io.WriteString(w, flt.Body)
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			*truncated = true
			return true
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, flt.Body)
		return true
	}

	if r.Header.Get("Authorization") != f.expectedAuth() {
		f.writeJSON(w, http.StatusUnauthorized, map[string]any{"errorMessages": []string{"unauthorized " + f.token}})
		return true
	}

	rel := r.URL.Path
	if f.basePath != "" {
		var ok bool
		rel, ok = strings.CutPrefix(rel, f.basePath)
		if !ok {
			f.writeJSON(w, http.StatusNotFound, map[string]any{"errorMessages": []string{"not found"}})
			return true
		}
	}

	prefix := "/rest/api/2"
	if f.kind == jira.KindCloud {
		prefix = "/rest/api/3"
	}

	switch {
	case r.Method == http.MethodGet && rel == prefix+"/serverInfo":
		f.writeJSON(w, http.StatusOK, f.serverInfo)
	case r.Method == http.MethodGet && rel == prefix+"/myself":
		f.writeJSON(w, http.StatusOK, f.myself)
	case r.Method == http.MethodGet && rel == prefix+"/field":
		f.writeJSON(w, http.StatusOK, f.fields)
	case r.Method == http.MethodGet && rel == prefix+"/priority":
		f.writeJSON(w, http.StatusOK, f.priorities)
	case r.Method == http.MethodGet && rel == prefix+"/resolution":
		f.writeJSON(w, http.StatusOK, f.resolutions)
	case r.Method == http.MethodGet && rel == "/rest/api/3/project/search" && f.kind == jira.KindCloud:
		f.serveProjectSearch(w, r)
	case r.Method == http.MethodGet && rel == "/rest/api/2/project" && f.kind == jira.KindServer:
		f.writeJSON(w, http.StatusOK, f.projects)
	case r.Method == http.MethodGet && rel == "/rest/api/3/issuetype/project" && f.kind == jira.KindCloud:
		f.serveProjectIssueTypes(w, r)
	case r.Method == http.MethodGet && rel == prefix+"/issuetype":
		f.writeJSON(w, http.StatusOK, f.issueTypes[""])
	case r.Method == http.MethodGet && strings.HasPrefix(rel, prefix+"/project/"):
		f.serveProjectSub(w, r, strings.TrimPrefix(rel, prefix+"/project/"))
	case r.Method == http.MethodGet && strings.HasPrefix(rel, "/rest/agile/1.0/sprint/"):
		f.serveSprint(w, strings.TrimPrefix(rel, "/rest/agile/1.0/sprint/"))
	case r.Method == http.MethodPost && rel == "/rest/api/3/search/approximate-count" && f.kind == jira.KindCloud:
		f.serveApproxCount(w, r)
	case r.Method == http.MethodPost && rel == "/rest/api/3/search/jql" && f.kind == jira.KindCloud:
		f.serveSearchCloud(w, r)
	case r.Method == http.MethodPost && rel == "/rest/api/2/search" && f.kind == jira.KindServer:
		f.serveSearchServer(w, r)
	case r.Method == http.MethodPost && rel == "/rest/api/3/changelog/bulkfetch" && f.kind == jira.KindCloud:
		f.serveBulkChangelog(w, r)
	case r.Method == http.MethodGet && strings.HasPrefix(rel, prefix+"/issue/"):
		f.serveIssueSub(w, r, strings.TrimPrefix(rel, prefix+"/issue/"))
	case r.Method == http.MethodGet && strings.HasPrefix(rel, prefix+"/attachment/content/"):
		f.serveAttachmentContent(w, r, strings.TrimPrefix(rel, prefix+"/attachment/content/"))
	case r.Method == http.MethodGet && strings.HasPrefix(rel, "/secure/attachment/") && f.kind == jira.KindServer:
		rest := strings.TrimPrefix(rel, "/secure/attachment/")
		id, _, _ := strings.Cut(rest, "/")
		f.serveAttachmentBytes(w, id)
	default:
		f.writeJSON(w, http.StatusNotFound, map[string]any{"errorMessages": []string{"unknown endpoint"}})
	}
	return true
}

func (f *Fake) serveProjectSearch(w http.ResponseWriter, r *http.Request) {
	startAt, _ := strconv.Atoi(r.URL.Query().Get("startAt"))
	maxRes, _ := strconv.Atoi(r.URL.Query().Get("maxResults"))
	if maxRes <= 0 || maxRes > f.pageSize {
		maxRes = f.pageSize
	}
	end := min(startAt+maxRes, len(f.projects))
	var vals []jira.Project
	if startAt < len(f.projects) {
		vals = f.projects[startAt:end]
	}
	f.writeJSON(w, http.StatusOK, map[string]any{
		"startAt":    startAt,
		"maxResults": maxRes,
		"total":      len(f.projects),
		"isLast":     end >= len(f.projects),
		"values":     vals,
	})
}

func (f *Fake) serveProjectIssueTypes(w http.ResponseWriter, r *http.Request) {
	pid := r.URL.Query().Get("projectId")
	for _, p := range f.projects {
		if p.ID == pid {
			if types, ok := f.issueTypes[p.Key]; ok {
				f.writeJSON(w, http.StatusOK, types)
				return
			}
			f.writeJSON(w, http.StatusOK, p.IssueTypes)
			return
		}
	}
	f.writeJSON(w, http.StatusNotFound, map[string]any{"errorMessages": []string{"project not found"}})
}

func (f *Fake) serveProjectSub(w http.ResponseWriter, r *http.Request, rest string) {
	parts := strings.Split(rest, "/")
	key := parts[0]
	var proj *jira.Project
	for i := range f.projects {
		if f.projects[i].Key == key || f.projects[i].ID == key {
			proj = &f.projects[i]
			break
		}
	}
	if proj == nil {
		f.writeJSON(w, http.StatusNotFound, map[string]any{"errorMessages": []string{"project not found"}})
		return
	}
	if len(parts) == 1 {
		f.writeJSON(w, http.StatusOK, proj)
		return
	}
	switch parts[1] {
	case "statuses":
		list := f.statuses[proj.Key]
		if list == nil {
			list = []jira.IssueTypeWithStatuses{}
		}
		f.writeJSON(w, http.StatusOK, list)
	case "components":
		f.writeJSON(w, http.StatusOK, f.components[proj.Key])
	case "component":
		list := f.components[proj.Key]
		startAt, _ := strconv.Atoi(r.URL.Query().Get("startAt"))
		maxRes, _ := strconv.Atoi(r.URL.Query().Get("maxResults"))
		if maxRes <= 0 || maxRes > f.pageSize {
			maxRes = f.pageSize
		}
		end := min(startAt+maxRes, len(list))
		var vals []jira.Component
		if startAt < len(list) {
			vals = list[startAt:end]
		}
		f.writeJSON(w, http.StatusOK, map[string]any{
			"startAt": startAt, "maxResults": maxRes, "total": len(list), "isLast": end >= len(list), "values": vals,
		})
	case "versions":
		f.writeJSON(w, http.StatusOK, f.versions[proj.Key])
	case "version":
		list := f.versions[proj.Key]
		startAt, _ := strconv.Atoi(r.URL.Query().Get("startAt"))
		maxRes, _ := strconv.Atoi(r.URL.Query().Get("maxResults"))
		if maxRes <= 0 || maxRes > f.pageSize {
			maxRes = f.pageSize
		}
		end := min(startAt+maxRes, len(list))
		var vals []jira.Version
		if startAt < len(list) {
			vals = list[startAt:end]
		}
		f.writeJSON(w, http.StatusOK, map[string]any{
			"startAt": startAt, "maxResults": maxRes, "total": len(list), "isLast": end >= len(list), "values": vals,
		})
	default:
		f.writeJSON(w, http.StatusNotFound, map[string]any{"errorMessages": []string{"not found"}})
	}
}

func (f *Fake) serveSprint(w http.ResponseWriter, idStr string) {
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		f.writeJSON(w, http.StatusBadRequest, map[string]any{"errorMessages": []string{"bad sprint id"}})
		return
	}
	sp, ok := f.sprints[id]
	if !ok {
		f.writeJSON(w, http.StatusNotFound, map[string]any{"errorMessages": []string{"sprint not found"}})
		return
	}
	f.writeJSON(w, http.StatusOK, sp)
}

func parseJQLProjectAndAfterKey(jql string) (projectKey, afterKey string) {
	for _, seg := range strings.Split(jql, "ORDER BY")[:1] {
		for _, clause := range strings.Split(seg, " AND ") {
			clause = strings.TrimSpace(clause)
			if k, v, ok := strings.Cut(clause, "="); ok && strings.EqualFold(strings.TrimSpace(k), "project") {
				projectKey = strings.Trim(strings.TrimSpace(v), `"`)
			}
			if k, v, ok := strings.Cut(clause, ">"); ok && strings.EqualFold(strings.TrimSpace(k), "key") {
				afterKey = strings.Trim(strings.TrimSpace(v), `"`)
			}
		}
	}
	return projectKey, afterKey
}

func jqlOrderKeyDesc(jql string) bool {
	upper := strings.ToUpper(jql)
	idx := strings.Index(upper, "ORDER BY")
	if idx < 0 {
		return false
	}
	return strings.HasPrefix(strings.TrimSpace(upper[idx+len("ORDER BY"):]), "KEY DESC")
}

func issueNum(key string) int {
	_, n, ok := strings.Cut(key, "-")
	if !ok {
		return 0
	}
	v, _ := strconv.Atoi(n)
	return v
}

func (f *Fake) liveIssues(projectKey string) []*FakeIssue {
	var out []*FakeIssue
	for _, iss := range f.issues[projectKey] {
		if !iss.Deleted && !iss.Moved {
			out = append(out, iss)
		}
	}
	slices.SortFunc(out, func(a, b *FakeIssue) int {
		na, nb := issueNum(a.Key), issueNum(b.Key)
		if na != nb {
			return na - nb
		}
		return strings.Compare(a.Key, b.Key)
	})
	return out
}

func (f *Fake) findIssue(keyOrID string) *FakeIssue {
	for _, list := range f.issues {
		for _, iss := range list {
			if !iss.Deleted && !iss.Moved && (iss.Key == keyOrID || iss.ID == keyOrID) {
				return iss
			}
		}
	}
	return nil
}

func (f *Fake) issueState(key string) (exists, deleted, moved bool) {
	for _, list := range f.issues {
		for _, iss := range list {
			if iss.Key == key {
				return true, iss.Deleted, iss.Moved
			}
		}
	}
	return false, false, false
}

func wantField(requested []string, name string) bool {
	if len(requested) == 0 {
		return true
	}
	for _, f := range requested {
		if f == "*all" || f == "*navigable" || f == name {
			return true
		}
	}
	return false
}

func (f *Fake) encodeIssue(iss *FakeIssue, requestedFields []string, includeChangelog bool) map[string]any {
	fields := map[string]any{}
	for k, v := range iss.Fields {
		if wantField(requestedFields, k) {
			fields[k] = v
		}
	}
	if len(iss.Comments) > 0 && wantField(requestedFields, "comment") {
		end := min(len(iss.Comments), f.embeddedLimit)
		fields["comment"] = map[string]any{
			"startAt": 0, "maxResults": f.embeddedLimit, "total": len(iss.Comments), "comments": iss.Comments[:end],
		}
	}
	if len(iss.Worklogs) > 0 && wantField(requestedFields, "worklog") {
		end := min(len(iss.Worklogs), f.embeddedLimit)
		fields["worklog"] = map[string]any{
			"startAt": 0, "maxResults": f.embeddedLimit, "total": len(iss.Worklogs), "worklogs": iss.Worklogs[:end],
		}
	}
	if len(iss.Attachments) > 0 && wantField(requestedFields, "attachment") {
		metas := make([]jira.Attachment, len(iss.Attachments))
		for i, a := range iss.Attachments {
			metas[i] = a.Meta
		}
		fields["attachment"] = metas
	}
	api := "/rest/api/2"
	if f.kind == jira.KindCloud {
		api = "/rest/api/3"
	}
	m := map[string]any{
		"id":     iss.ID,
		"key":    iss.Key,
		"self":   f.baseURL + api + "/issue/" + iss.ID,
		"fields": fields,
	}
	if includeChangelog {
		m["changelog"] = map[string]any{
			"startAt":    0,
			"maxResults": len(iss.Changelogs),
			"total":      len(iss.Changelogs),
			"histories":  iss.Changelogs,
		}
	}
	return m
}

func (f *Fake) serveApproxCount(w http.ResponseWriter, r *http.Request) {
	var body struct {
		JQL string `json:"jql"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	pk, _ := parseJQLProjectAndAfterKey(body.JQL)
	f.writeJSON(w, http.StatusOK, map[string]any{"count": len(f.liveIssues(pk))})
}

func (f *Fake) serveSearchCloud(w http.ResponseWriter, r *http.Request) {
	var body struct {
		JQL           string   `json:"jql"`
		MaxResults    int      `json:"maxResults"`
		NextPageToken string   `json:"nextPageToken"`
		Fields        []string `json:"fields"`
		Expand        string   `json:"expand"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		f.writeJSON(w, http.StatusBadRequest, map[string]any{"errorMessages": []string{"invalid body"}})
		return
	}
	startAt := 0
	if body.NextPageToken != "" {
		if f.expireTokens || f.expiredTokens[body.NextPageToken] {
			f.writeJSON(w, http.StatusBadRequest, map[string]any{"errorMessages": []string{"The provided next page token is invalid or expired."}})
			return
		}
		var ok bool
		startAt, ok = f.tokens[body.NextPageToken]
		if !ok {
			f.writeJSON(w, http.StatusBadRequest, map[string]any{"errorMessages": []string{"The provided next page token is invalid or expired."}})
			return
		}
	}
	pk, _ := parseJQLProjectAndAfterKey(body.JQL)
	list := f.liveIssues(pk)
	if jqlOrderKeyDesc(body.JQL) {
		slices.Reverse(list)
	}
	maxRes := body.MaxResults
	if maxRes <= 0 {
		maxRes = jira.DefaultPageSize
	}
	if maxRes > f.pageSize {
		maxRes = f.pageSize
	}
	end := min(startAt+maxRes, len(list))
	includeCL := strings.Contains(body.Expand, "changelog")
	encoded := make([]map[string]any, 0, max(end-startAt, 0))
	for _, iss := range list[startAt:end] {
		encoded = append(encoded, f.encodeIssue(iss, body.Fields, includeCL))
	}
	isLast := end >= len(list)
	resp := map[string]any{
		"issues": encoded,
		"isLast": isLast,
	}
	if !isLast {
		f.nextTokenSeq++
		tok := "tok-" + strconv.Itoa(f.nextTokenSeq)
		f.tokens[tok] = end
		resp["nextPageToken"] = tok
	}
	f.writeJSON(w, http.StatusOK, resp)
}

func (f *Fake) serveSearchServer(w http.ResponseWriter, r *http.Request) {
	var body struct {
		JQL        string   `json:"jql"`
		StartAt    int      `json:"startAt"`
		MaxResults *int     `json:"maxResults"`
		Fields     []string `json:"fields"`
		Expand     []string `json:"expand"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		f.writeJSON(w, http.StatusBadRequest, map[string]any{"errorMessages": []string{"invalid body"}})
		return
	}
	pk, afterKey := parseJQLProjectAndAfterKey(body.JQL)
	if afterKey != "" {
		exists, deleted, moved := f.issueState(afterKey)
		if !exists || deleted || moved {
			msg := f.cursorErrMsg
			if msg == "" {
				if moved {
					msg = "Operator cannot be applied to moved issue key"
				} else {
					msg = fmt.Sprintf("An issue with key '%s' does not exist for the field 'key'.", afterKey)
				}
			}
			f.writeJSON(w, http.StatusBadRequest, map[string]any{
				"errorMessages": []string{msg},
			})
			return
		}
	}
	all := f.liveIssues(pk)
	var list []*FakeIssue
	if afterKey != "" {
		afterNum := issueNum(afterKey)
		for _, iss := range all {
			if issueNum(iss.Key) > afterNum {
				list = append(list, iss)
			}
		}
	} else {
		list = all
	}
	if jqlOrderKeyDesc(body.JQL) {
		slices.Reverse(list)
	}
	maxRes := jira.DefaultPageSize
	if body.MaxResults != nil {
		maxRes = *body.MaxResults
	}
	if maxRes == 0 {
		f.writeJSON(w, http.StatusOK, map[string]any{
			"startAt": 0, "maxResults": 0, "total": len(list), "maxResultWindow": f.maxResultWindow, "issues": []any{},
		})
		return
	}
	if maxRes > f.pageSize {
		maxRes = f.pageSize
	}
	if f.maxResultWindow > 0 && body.StartAt+maxRes > f.maxResultWindow && body.StartAt >= f.maxResultWindow {
		f.writeJSON(w, http.StatusBadRequest, map[string]any{"errorMessages": []string{"exceeded maxResultWindow"}})
		return
	}
	if f.maxResultWindow > 0 && body.StartAt+maxRes > f.maxResultWindow {
		maxRes = f.maxResultWindow - body.StartAt
	}
	end := min(body.StartAt+maxRes, len(list))
	includeCL := slices.Contains(body.Expand, "changelog")
	encoded := make([]map[string]any, 0, max(end-body.StartAt, 0))
	if body.StartAt < len(list) {
		for _, iss := range list[body.StartAt:end] {
			encoded = append(encoded, f.encodeIssue(iss, body.Fields, includeCL))
		}
	}
	f.writeJSON(w, http.StatusOK, map[string]any{
		"startAt":         body.StartAt,
		"maxResults":      maxRes,
		"total":           len(list),
		"maxResultWindow": f.maxResultWindow,
		"issues":          encoded,
	})
}

func (f *Fake) serveBulkChangelog(w http.ResponseWriter, r *http.Request) {
	var body struct {
		IssueIDsOrKeys []string `json:"issueIdsOrKeys"`
		MaxResults     int      `json:"maxResults"`
		NextPageToken  string   `json:"nextPageToken"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.IssueIDsOrKeys) == 0 || len(body.IssueIDsOrKeys) > jira.MaxBulkIssues {
		f.writeJSON(w, http.StatusBadRequest, map[string]any{"errorMessages": []string{"invalid bulkfetch request"}})
		return
	}
	var all []jira.IssueChangelog
	for _, ref := range body.IssueIDsOrKeys {
		if iss := f.findIssue(ref); iss != nil && len(iss.Changelogs) > 0 {
			all = append(all, jira.IssueChangelog{IssueID: iss.ID, ChangeHistories: iss.Changelogs})
		}
	}
	startAt := 0
	if body.NextPageToken != "" {
		startAt = f.tokens[body.NextPageToken]
	}
	maxRes := body.MaxResults
	if maxRes <= 0 || maxRes > f.pageSize {
		maxRes = f.pageSize
	}
	end := min(startAt+maxRes, len(all))
	var slice []jira.IssueChangelog
	if startAt < len(all) {
		slice = all[startAt:end]
	}
	resp := map[string]any{"issueChangeLogs": slice}
	if end < len(all) {
		f.nextTokenSeq++
		tok := "cl-" + strconv.Itoa(f.nextTokenSeq)
		f.tokens[tok] = end
		resp["nextPageToken"] = tok
	}
	f.writeJSON(w, http.StatusOK, resp)
}

func (f *Fake) serveIssueSub(w http.ResponseWriter, r *http.Request, rest string) {
	parts := strings.Split(rest, "/")
	key := parts[0]
	iss := f.findIssue(key)
	if iss == nil {
		f.writeJSON(w, http.StatusNotFound, map[string]any{"errorMessages": []string{"issue not found"}})
		return
	}
	if len(parts) == 1 {
		includeCL := strings.Contains(r.URL.Query().Get("expand"), "changelog")
		var reqFields []string
		if rawF := r.URL.Query().Get("fields"); rawF != "" {
			reqFields = strings.Split(rawF, ",")
		}
		f.writeJSON(w, http.StatusOK, f.encodeIssue(iss, reqFields, includeCL))
		return
	}
	startAt, _ := strconv.Atoi(r.URL.Query().Get("startAt"))
	maxRes, _ := strconv.Atoi(r.URL.Query().Get("maxResults"))
	if maxRes <= 0 || maxRes > f.pageSize {
		maxRes = f.pageSize
	}
	switch parts[1] {
	case "comment":
		end := min(startAt+maxRes, len(iss.Comments))
		var list []jira.Comment
		if startAt < len(iss.Comments) {
			list = iss.Comments[startAt:end]
		}
		f.writeJSON(w, http.StatusOK, jira.CommentPage{
			StartAt: startAt, MaxResults: maxRes, Total: len(iss.Comments), Comments: list,
		})
	case "worklog":
		end := min(startAt+maxRes, len(iss.Worklogs))
		var list []jira.Worklog
		if startAt < len(iss.Worklogs) {
			list = iss.Worklogs[startAt:end]
		}
		f.writeJSON(w, http.StatusOK, jira.WorklogPage{
			StartAt: startAt, MaxResults: maxRes, Total: len(iss.Worklogs), Worklogs: list,
		})
	case "remotelink":
		links := iss.RemoteLinks
		if links == nil {
			links = []jira.RemoteLink{}
		}
		f.writeJSON(w, http.StatusOK, links)
	case "changelog":
		end := min(startAt+maxRes, len(iss.Changelogs))
		var list []jira.Changelog
		if startAt < len(iss.Changelogs) {
			list = iss.Changelogs[startAt:end]
		}
		f.writeJSON(w, http.StatusOK, map[string]any{
			"startAt": startAt, "maxResults": maxRes, "total": len(iss.Changelogs),
			"isLast": end >= len(iss.Changelogs), "values": list,
		})
	default:
		f.writeJSON(w, http.StatusNotFound, map[string]any{"errorMessages": []string{"not found"}})
	}
}

func (f *Fake) serveAttachmentContent(w http.ResponseWriter, r *http.Request, id string) {
	if f.kind == jira.KindCloud && r.URL.Query().Get("redirect") != "false" {
		w.Header().Set("Location", "https://media.example.net/file/"+id)
		w.WriteHeader(http.StatusSeeOther)
		return
	}
	f.serveAttachmentBytes(w, id)
}

func (f *Fake) serveAttachmentBytes(w http.ResponseWriter, id string) {
	att, ok := f.attachments[id]
	if !ok {
		f.writeJSON(w, http.StatusNotFound, map[string]any{"errorMessages": []string{"attachment not found"}})
		return
	}
	if att.Meta.MimeType != "" {
		w.Header().Set("Content-Type", att.Meta.MimeType)
	} else {
		w.Header().Set("Content-Type", "application/octet-stream")
	}
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, bytes.NewReader(att.Data))
}
