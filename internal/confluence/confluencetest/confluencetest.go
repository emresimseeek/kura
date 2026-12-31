// Package confluencetest provides an in-memory fake Confluence supporting both
// Confluence Cloud (REST API v2 with v1 user/search endpoints under /wiki) and
// self-hosted Confluence Data Center / Server (REST API v1).
// All default names and credentials are made up.
package confluencetest

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/emresimseeek/kura/internal/confluence"
	"github.com/emresimseeek/kura/internal/outbound"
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

// FakeAttachment holds metadata and binary content for a fake page attachment.
type FakeAttachment struct {
	Meta confluence.Attachment
	Data []byte
	// OverrideDownloadLink replaces the generated download link when non-empty.
	OverrideDownloadLink string
}

// FakeContainer represents a Cloud non-page parent container (folder, whiteboard, database, embed).
type FakeContainer struct {
	ID         string
	Type       string
	Title      string
	ParentID   string
	ParentType string
	Position   *int
	State      confluence.RestrictionState
	Unreadable bool
}

// FakePage holds a simulated Confluence page with labels, attachments, and restrictions.
type FakePage struct {
	ID         string
	SpaceID    string
	SpaceKey   string
	Title      string
	Status     string
	ParentID   string
	ParentType string
	Ancestors  []string
	// Position stores an explicit tree position; nil simulates omitted / "none".
	Position        *int
	Author          confluence.User
	VersionAuthor   confluence.User
	CreatedAt       string
	UpdatedAt       string
	VersionNumber   int
	VersionMessage  string
	BodyStorage     string
	Labels          []confluence.Label
	Attachments     []FakeAttachment
	Unreadable      bool
	RestrictionFail int // When > 0, restriction endpoint returns this HTTP status.
	// RestrictionState applies to Cloud v2 restriction-state (OPEN, EDIT_RESTRICTED, VIEW_RESTRICTED).
	RestrictionState confluence.RestrictionState
	// ServerReadUsers / ServerReadGroups trigger read restriction on self-hosted Confluence.
	ServerReadUsers  []string
	ServerReadGroups []string
	// ServerEditUsers triggers update-only restriction on self-hosted Confluence.
	ServerEditUsers []string
	// ServerRestrictionSource overrides content.id in relevantViewRestrictions for inherited restrictions.
	ServerRestrictionSource string
}

// FakeSpace holds a simulated Confluence space.
type FakeSpace struct {
	ID          string
	Key         string
	Name        string
	Type        string
	Status      string
	Description string
	HomepageID  string
	Unreadable  bool
	// CloudOperations overrides GET /api/v2/spaces/{id}/operations when non-empty.
	CloudOperations []string
}

// Fake simulates Confluence Cloud or self-hosted Confluence in memory.
type Fake struct {
	mu                  sync.Mutex
	kind                confluence.Kind
	baseURL             string
	basePath            string
	email               string
	token               string
	now                 time.Time
	pageSize            int
	nearLimit           bool
	disableCQLSearch    bool
	omitSearchTotal     bool
	noRelevantView      bool
	serverRestrictFmt   string // "results", "wrapped", or "" (auto: results for relevantView, flat for byOperation/read)
	overrideNextLink    string
	nextLinkMode        string // "", "wiki_header", "wiki_body", "no_cursor"
	usersBulkPageSize   int
	cloudRedirectTarget string
	repeatCursor        bool
	spaces              []*FakeSpace
	pages               []*FakePage
	containers          map[string]*FakeContainer
	users               map[string]confluence.User
	myself              confluence.User
	faults              []Fault
	calls               []Call
	sleeps              []time.Duration
}

// New creates a Fake Confluence with made-up defaults.
func New(kind confluence.Kind) *Fake {
	base := "https://team.example.atlassian.net/wiki"
	basePath := "/wiki"
	email := "importer@example.com"
	tok := "fake-cloud-" + "conf-0001"
	me := confluence.User{
		AccountID:   "acc-importer",
		DisplayName: "Importer Bot",
		PublicName:  "Importer",
		Email:       email,
		AccountType: "atlassian",
	}
	if kind == confluence.KindServer {
		base = "https://confluence.example.internal"
		basePath = ""
		email = ""
		tok = "fake-server-" + "conf-0001"
		me = confluence.User{
			Username:    "importer",
			UserKey:     "key-importer",
			DisplayName: "Importer User",
			Email:       "importer@example.internal",
			AccountType: "known",
		}
	}
	return &Fake{
		kind:       kind,
		baseURL:    base,
		basePath:   basePath,
		email:      email,
		token:      tok,
		now:        time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC),
		pageSize:   2,
		containers: map[string]*FakeContainer{},
		users:      map[string]confluence.User{},
		myself:     me,
	}
}

func (f *Fake) SetBasePath(p string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p = strings.TrimRight(p, "/")
	f.basePath = p
	u, _ := url.Parse(f.baseURL)
	u.Path = p
	f.baseURL = strings.TrimRight(u.String(), "/")
}

func (f *Fake) SetBaseURL(raw string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	raw = strings.TrimRight(raw, "/")
	f.baseURL = raw
	u, _ := url.Parse(raw)
	f.basePath = strings.TrimRight(u.Path, "/")
}

func (f *Fake) SetCredentials(email, token string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.email = email
	f.token = token
}

func (f *Fake) Token() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.token
}

func (f *Fake) SetPageSize(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pageSize = n
}

func (f *Fake) SetNearLimit(v bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nearLimit = v
}

func (f *Fake) SetDisableCQLSearch(v bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.disableCQLSearch = v
}

func (f *Fake) SetOmitSearchTotal(v bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.omitSearchTotal = v
}

func (f *Fake) SetNextLinkMode(mode string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextLinkMode = mode
}

func (f *Fake) SetUsersBulkPageSize(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.usersBulkPageSize = n
}

func (f *Fake) SetCloudRedirectTarget(target string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cloudRedirectTarget = target
}

func (f *Fake) SetNoRelevantViewRestrictions(v bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.noRelevantView = v
}

func (f *Fake) SetServerRestrictionFormat(format string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.serverRestrictFmt = format
}

func (f *Fake) SetOverrideNextLink(link string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.overrideNextLink = link
}

func (f *Fake) SetRepeatCursor(v bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.repeatCursor = v
}

func (f *Fake) AddSpace(s *FakeSpace) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := *s
	if cp.Type == "" {
		cp.Type = "global"
	}
	if cp.Status == "" {
		cp.Status = "current"
	}
	f.spaces = append(f.spaces, &cp)
}

func (f *Fake) AddContainer(c *FakeContainer) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := *c
	if cp.State == "" {
		cp.State = confluence.RestrictionOpen
	}
	f.containers[strings.ToLower(cp.Type)+":"+cp.ID] = &cp
}

func (f *Fake) AddUser(u confluence.User) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if u.AccountID != "" {
		f.users[u.AccountID] = u
	}
}

func (f *Fake) AddPage(p *FakePage) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := *p
	if cp.Status == "" {
		cp.Status = "current"
	}
	if cp.RestrictionState == "" {
		cp.RestrictionState = confluence.RestrictionOpen
	}
	if cp.VersionNumber == 0 {
		cp.VersionNumber = 1
	}
	f.pages = append(f.pages, &cp)
}

func (f *Fake) QueueFault(fault Fault) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.faults = append(f.faults, fault)
}

func (f *Fake) Calls() []Call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func (f *Fake) Sleeps() []time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.sleeps)
}

func (f *Fake) ResetCalls() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = nil
	f.sleeps = nil
}

func (f *Fake) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

func (f *Fake) Advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
}

func (f *Fake) Sleep(_ context.Context, d time.Duration) error {
	f.mu.Lock()
	f.sleeps = append(f.sleeps, d)
	f.now = f.now.Add(d)
	f.mu.Unlock()
	return nil
}

// Client returns a confluence.Client wired directly to f's in-process HTTP handler.
func (f *Fake) Client(extra ...func(*confluence.Options)) (*confluence.Client, error) {
	f.mu.Lock()
	baseURL := f.baseURL
	email := f.email
	tok := f.token
	kind := f.kind
	f.mu.Unlock()

	opts := confluence.Options{
		Kind:    kind,
		BaseURL: baseURL,
		Email:   email,
		Token:   tok,
		Policy:  outbound.Policy{AllowPrivate: true},
		HTTP: &http.Client{
			Transport: roundTripFunc(f.roundTrip),
		},
		Now:    f.Now,
		Sleep:  f.Sleep,
		Jitter: func() float64 { return 1.0 },
	}
	for _, fn := range extra {
		if fn != nil {
			fn(&opts)
		}
	}
	return confluence.New(opts)
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

var errSimulatedDrop = errors.New("simulated connection drop")

func (f *Fake) roundTrip(req *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	drop := f.serve(rec, req)
	if drop {
		return nil, errSimulatedDrop
	}
	res := rec.Result()
	res.Request = req
	return res, nil
}

func (f *Fake) expectedAuth() string {
	if f.kind == confluence.KindCloud {
		return "Basic " + base64.StdEncoding.EncodeToString([]byte(f.email+":"+f.token))
	}
	return "Bearer " + f.token
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *Fake) popFault(path string) (Fault, bool) {
	for i, ft := range f.faults {
		if ft.MatchPath == "" || ft.MatchPath == path {
			f.faults = append(f.faults[:i], f.faults[i+1:]...)
			return ft, true
		}
	}
	return Fault{}, false
}

func (f *Fake) serve(w http.ResponseWriter, r *http.Request) bool {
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

	relPath := r.URL.Path
	if f.basePath != "" {
		if !strings.HasPrefix(relPath, f.basePath+"/") {
			writeJSON(w, http.StatusNotFound, map[string]any{"message": "outside base path"})
			return false
		}
		relPath = strings.TrimPrefix(relPath, f.basePath)
	}

	ft, ok := f.popFault(r.URL.Path)
	if !ok && relPath != r.URL.Path {
		ft, ok = f.popFault(relPath)
	}
	if ok {
		if ft.NearLimit {
			w.Header().Set("X-RateLimit-NearLimit", "true")
		}
		if ft.CloseConn {
			return true
		}
		if ft.RetryAfter != "" {
			w.Header().Set("Retry-After", ft.RetryAfter)
		}
		if ft.Location != "" {
			w.Header().Set("Location", ft.Location)
		}
		status := ft.Status
		if status == 0 {
			status = http.StatusInternalServerError
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if ft.TruncateBody {
			_, _ = io.WriteString(w, `{"results":[{"id":"1"`)
			return false
		}
		if ft.Body != "" {
			_, _ = io.WriteString(w, ft.Body)
		} else {
			_, _ = io.WriteString(w, `{"message":"fault"}`)
		}
		return false
	}

	if r.Header.Get("Authorization") != f.expectedAuth() {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"message": "unauthorized"})
		return false
	}

	// Shared endpoints (prefixed by /wiki on Cloud).
	if r.Method == http.MethodGet && relPath == "/rest/api/user/current" {
		writeJSON(w, http.StatusOK, map[string]any{
			"accountId":     f.myself.AccountID,
			"username":      f.myself.Username,
			"userKey":       f.myself.UserKey,
			"displayName":   f.myself.DisplayName,
			"publicName":    f.myself.PublicName,
			"email":         f.myself.Email,
			"type":          f.myself.AccountType,
			"accountType":   f.myself.AccountType,
			"accountStatus": f.myself.AccountStatus,
			"timeZone":      f.myself.TimeZone,
		})
		return false
	}
	if r.Method == http.MethodGet && ((f.kind == confluence.KindCloud && relPath == "/rest/api/search") || (f.kind == confluence.KindServer && relPath == "/rest/api/content/search")) {
		f.serveCQLSearch(w, r)
		return false
	}
	if r.Method == http.MethodGet && strings.HasPrefix(relPath, "/download/attachments/") {
		f.serveDownload(w, relPath)
		return false
	}

	if f.kind == confluence.KindCloud {
		f.serveCloud(w, r, relPath)
		return false
	}
	f.serveServer(w, r, relPath)
	return false
}

func (f *Fake) serveCQLSearch(w http.ResponseWriter, r *http.Request) {
	if f.disableCQLSearch {
		writeJSON(w, http.StatusNotFound, map[string]any{"message": "search disabled"})
		return
	}
	cql := r.URL.Query().Get("cql")
	var spaceKey string
	if _, rest, ok := strings.Cut(cql, `space = "`); ok {
		if k, _, ok := strings.Cut(rest, `"`); ok {
			spaceKey = strings.ReplaceAll(k, `\"`, `"`)
			spaceKey = strings.ReplaceAll(spaceKey, `\\`, `\`)
		}
	}
	var count int64
	for _, p := range f.pages {
		if p.Unreadable {
			continue
		}
		if p.Status != "current" {
			continue
		}
		if spaceKey != "" && !strings.EqualFold(p.SpaceKey, spaceKey) {
			continue
		}
		count++
	}
	resp := map[string]any{
		"results": []any{},
		"start":   0,
		"limit":   0,
		"size":    0,
	}
	if !f.omitSearchTotal {
		if f.kind == confluence.KindCloud {
			resp["totalSize"] = count
		} else {
			resp["totalCount"] = count
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (f *Fake) serveDownload(w http.ResponseWriter, relPath string) {
	rest := strings.TrimPrefix(relPath, "/download/attachments/")
	pageID, fileName, ok := strings.Cut(rest, "/")
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"message": "missing attachment"})
		return
	}
	decodedName, _ := url.PathUnescape(fileName)
	for _, p := range f.pages {
		if p.ID != pageID || p.Unreadable {
			continue
		}
		for _, att := range p.Attachments {
			if att.Meta.Title == decodedName || string(att.Meta.ID) == decodedName {
				if f.kind == confluence.KindCloud && f.cloudRedirectTarget != "" {
					w.Header().Set("Location", f.cloudRedirectTarget)
					w.WriteHeader(http.StatusFound)
					return
				}
				if att.Meta.MediaType != "" {
					w.Header().Set("Content-Type", att.Meta.MediaType)
				} else {
					w.Header().Set("Content-Type", "application/octet-stream")
				}
				w.WriteHeader(http.StatusOK)
				_, _ = io.Copy(w, bytes.NewReader(att.Data))
				return
			}
		}
	}
	writeJSON(w, http.StatusNotFound, map[string]any{"message": "attachment not found"})
}

func (f *Fake) limitOf(r *http.Request) int {
	lim := f.pageSize
	if lim <= 0 {
		lim = 2
	}
	if v, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && v > 0 && v < lim {
		lim = v
	}
	return lim
}

func (f *Fake) cursorOffset(r *http.Request) int {
	cur := r.URL.Query().Get("cursor")
	if cur == "" {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimPrefix(cur, "c-"))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func (f *Fake) setCloudNext(w http.ResponseWriter, relPath string, q url.Values, nextOffset, total int) string {
	if f.overrideNextLink != "" {
		link := f.overrideNextLink
		w.Header().Set("Link", `<`+link+`>; rel="next"`)
		return link
	}
	if nextOffset >= total {
		return ""
	}
	tok := fmt.Sprintf("c-%d", nextOffset)
	if f.repeatCursor {
		tok = rCursorOrDefault(q.Get("cursor"), tok)
	}
	nq := make(url.Values, len(q))
	for k, v := range q {
		nq[k] = slices.Clone(v)
	}
	if f.nextLinkMode == "no_cursor" {
		nq.Del("cursor")
	} else {
		nq.Set("cursor", tok)
	}
	prefix := f.basePath
	if f.nextLinkMode == "wiki_header" || f.nextLinkMode == "wiki_body" {
		prefix = "/wiki"
	}
	link := prefix + relPath
	if encoded := nq.Encode(); encoded != "" {
		link += "?" + encoded
	}
	if f.nextLinkMode != "wiki_body" {
		w.Header().Set("Link", `<`+link+`>; rel="next"`)
	}
	if f.nextLinkMode == "wiki_header" {
		return ""
	}
	return link
}

func rCursorOrDefault(cur, def string) string {
	if cur != "" {
		return cur
	}
	return def
}

func (f *Fake) cloudSpaceJSON(s *FakeSpace) map[string]any {
	return map[string]any{
		"id":         s.ID,
		"key":        s.Key,
		"name":       s.Name,
		"type":       s.Type,
		"status":     s.Status,
		"homepageId": s.HomepageID,
		"description": map[string]any{
			"plain": map[string]any{
				"representation": "plain",
				"value":          s.Description,
			},
		},
		"_links": map[string]any{
			"webui": "/spaces/" + s.Key,
		},
	}
}

func (f *Fake) cloudPageJSON(p *FakePage, includeBody bool) map[string]any {
	obj := map[string]any{
		"id":        p.ID,
		"status":    p.Status,
		"title":     p.Title,
		"spaceId":   p.SpaceID,
		"authorId":  p.Author.AccountID,
		"createdAt": p.CreatedAt,
		"version": map[string]any{
			"number":    p.VersionNumber,
			"createdAt": p.UpdatedAt,
			"message":   p.VersionMessage,
			"authorId":  p.VersionAuthor.AccountID,
		},
		"_links": map[string]any{
			"webui": "/spaces/" + p.SpaceKey + "/pages/" + p.ID,
		},
	}
	if p.ParentID != "" {
		obj["parentId"] = p.ParentID
		pt := p.ParentType
		if pt == "" {
			pt = "page"
		}
		obj["parentType"] = pt
	} else {
		obj["parentId"] = nil
	}
	if p.Position != nil {
		obj["position"] = *p.Position
	} else {
		obj["position"] = nil
	}
	if includeBody {
		obj["body"] = map[string]any{
			"storage": map[string]any{
				"representation": "storage",
				"value":          p.BodyStorage,
			},
		}
	}
	return obj
}

func (f *Fake) serveCloud(w http.ResponseWriter, r *http.Request, relPath string) {
	if r.Method == http.MethodPost && relPath == "/api/v2/users-bulk" {
		var body struct {
			AccountIDs []string `json:"accountIds"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"message": "bad body"})
			return
		}
		var matched []confluence.User
		for _, id := range body.AccountIDs {
			if u, ok := f.users[id]; ok {
				matched = append(matched, u)
			}
		}
		start := f.cursorOffset(r)
		lim := len(matched)
		if f.usersBulkPageSize > 0 && f.usersBulkPageSize < lim {
			lim = f.usersBulkPageSize
		}
		end := min(start+lim, len(matched))
		results := make([]confluence.User, 0, max(0, end-start))
		if start < len(matched) {
			results = matched[start:end]
		}
		links := map[string]any{"base": f.baseURL}
		if next := f.setCloudNext(w, relPath, r.URL.Query(), end, len(matched)); next != "" {
			links["next"] = next
		}
		writeJSON(w, http.StatusOK, map[string]any{"results": results, "_links": links})
		return
	}
	if r.Method == http.MethodGet && strings.HasPrefix(relPath, "/rest/api/content/") && strings.HasSuffix(relPath, "/download") {
		trimmed := strings.TrimPrefix(relPath, "/rest/api/content/")
		pageID, rest, ok := strings.Cut(trimmed, "/child/attachment/")
		if ok {
			attID := strings.TrimSuffix(rest, "/download")
			f.serveDownload(w, "/download/attachments/"+pageID+"/"+attID)
			return
		}
	}
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"message": "read-only fake"})
		return
	}

	if relPath == "/api/v2/spaces" {
		status := r.URL.Query().Get("status")
		keysFilter := r.URL.Query().Get("keys")
		var matched []*FakeSpace
		for _, s := range f.spaces {
			if s.Unreadable {
				continue
			}
			if status != "" && !strings.EqualFold(s.Status, status) {
				continue
			}
			if keysFilter != "" && !slices.Contains(strings.Split(keysFilter, ","), s.Key) {
				continue
			}
			matched = append(matched, s)
		}
		start := f.cursorOffset(r)
		lim := f.limitOf(r)
		end := min(start+lim, len(matched))
		results := make([]map[string]any, 0, max(0, end-start))
		if start < len(matched) {
			for _, s := range matched[start:end] {
				results = append(results, f.cloudSpaceJSON(s))
			}
		}
		links := map[string]any{"base": f.baseURL}
		if next := f.setCloudNext(w, relPath, r.URL.Query(), end, len(matched)); next != "" {
			links["next"] = next
		}
		writeJSON(w, http.StatusOK, map[string]any{"results": results, "_links": links})
		return
	}

	if strings.HasPrefix(relPath, "/api/v2/spaces/") {
		rest := strings.TrimPrefix(relPath, "/api/v2/spaces/")
		spaceID, sub, hasSub := strings.Cut(rest, "/")
		var sp *FakeSpace
		for _, s := range f.spaces {
			if s.ID == spaceID {
				sp = s
				break
			}
		}
		if sp == nil || sp.Unreadable {
			writeJSON(w, http.StatusNotFound, map[string]any{"message": "space not found"})
			return
		}
		if !hasSub {
			writeJSON(w, http.StatusOK, f.cloudSpaceJSON(sp))
			return
		}
		if sub == "operations" {
			ops := sp.CloudOperations
			if len(ops) == 0 {
				ops = []string{"read"}
			}
			list := make([]map[string]any, 0, len(ops))
			for _, op := range ops {
				list = append(list, map[string]any{"operation": op, "targetType": "space"})
			}
			writeJSON(w, http.StatusOK, map[string]any{"operations": list})
			return
		}
		if sub == "pages" {
			status := r.URL.Query().Get("status")
			depth := r.URL.Query().Get("depth")
			includeBody := r.URL.Query().Get("body-format") == "storage"
			var matched []*FakePage
			for _, p := range f.pages {
				if p.SpaceID != sp.ID || p.Unreadable {
					continue
				}
				if status != "" && !strings.EqualFold(p.Status, status) {
					continue
				}
				if depth == "root" && p.ParentID != "" {
					continue
				}
				matched = append(matched, p)
			}
			start := f.cursorOffset(r)
			lim := f.limitOf(r)
			end := min(start+lim, len(matched))
			results := make([]map[string]any, 0, max(0, end-start))
			if start < len(matched) {
				for _, p := range matched[start:end] {
					results = append(results, f.cloudPageJSON(p, includeBody))
				}
			}
			links := map[string]any{"base": f.baseURL}
			if next := f.setCloudNext(w, relPath, r.URL.Query(), end, len(matched)); next != "" {
				links["next"] = next
			}
			writeJSON(w, http.StatusOK, map[string]any{"results": results, "_links": links})
			return
		}
	}

	if strings.HasPrefix(relPath, "/api/v2/pages/") {
		rest := strings.TrimPrefix(relPath, "/api/v2/pages/")
		pageID, sub, hasSub := strings.Cut(rest, "/")
		var pg *FakePage
		for _, p := range f.pages {
			if p.ID == pageID {
				pg = p
				break
			}
		}
		if pg == nil || pg.Unreadable {
			writeJSON(w, http.StatusNotFound, map[string]any{"message": "page not found"})
			return
		}
		if !hasSub {
			includeBody := r.URL.Query().Get("body-format") == "storage"
			writeJSON(w, http.StatusOK, f.cloudPageJSON(pg, includeBody))
			return
		}
		switch sub {
		case "restriction-state":
			if pg.RestrictionFail > 0 {
				writeJSON(w, pg.RestrictionFail, map[string]any{"message": "restriction unavailable"})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"state": string(pg.RestrictionState)})
			return
		case "children":
			var matched []*FakePage
			for _, p := range f.pages {
				if p.ParentID == pg.ID && !p.Unreadable {
					matched = append(matched, p)
				}
			}
			start := f.cursorOffset(r)
			lim := f.limitOf(r)
			end := min(start+lim, len(matched))
			results := make([]map[string]any, 0, max(0, end-start))
			if start < len(matched) {
				for _, ch := range matched[start:end] {
					row := map[string]any{
						"id":      ch.ID,
						"spaceId": ch.SpaceID,
						"title":   ch.Title,
						"status":  ch.Status,
					}
					if ch.Position != nil {
						row["childPosition"] = *ch.Position
					}
					results = append(results, row)
				}
			}
			links := map[string]any{"base": f.baseURL}
			if next := f.setCloudNext(w, relPath, r.URL.Query(), end, len(matched)); next != "" {
				links["next"] = next
			}
			writeJSON(w, http.StatusOK, map[string]any{"results": results, "_links": links})
			return
		case "labels":
			start := f.cursorOffset(r)
			lim := f.limitOf(r)
			end := min(start+lim, len(pg.Labels))
			var results []confluence.Label
			if start < len(pg.Labels) {
				results = pg.Labels[start:end]
			} else {
				results = []confluence.Label{}
			}
			links := map[string]any{"base": f.baseURL}
			if next := f.setCloudNext(w, relPath, r.URL.Query(), end, len(pg.Labels)); next != "" {
				links["next"] = next
			}
			writeJSON(w, http.StatusOK, map[string]any{"results": results, "_links": links})
			return
		case "attachments":
			start := f.cursorOffset(r)
			lim := f.limitOf(r)
			end := min(start+lim, len(pg.Attachments))
			results := make([]map[string]any, 0, max(0, end-start))
			if start < len(pg.Attachments) {
				for _, att := range pg.Attachments[start:end] {
					dl := att.OverrideDownloadLink
					if dl == "" {
						dl = "/download/attachments/" + pg.ID + "/" + url.PathEscape(att.Meta.Title) + "?version=1&api=v2"
					}
					results = append(results, map[string]any{
						"id":           att.Meta.ID,
						"pageId":       pg.ID,
						"status":       "current",
						"title":        att.Meta.Title,
						"mediaType":    att.Meta.MediaType,
						"comment":      att.Meta.Comment,
						"fileId":       att.Meta.FileID,
						"fileSize":     att.Meta.Size,
						"createdAt":    att.Meta.CreatedAt,
						"downloadLink": dl,
						"version": map[string]any{
							"number":    max(att.Meta.Version.Number, 1),
							"createdAt": att.Meta.Version.CreatedAt,
							"authorId":  att.Meta.Version.AuthorID,
						},
						"_links": map[string]any{"download": dl},
					})
				}
			}
			links := map[string]any{"base": f.baseURL}
			if next := f.setCloudNext(w, relPath, r.URL.Query(), end, len(pg.Attachments)); next != "" {
				links["next"] = next
			}
			writeJSON(w, http.StatusOK, map[string]any{"results": results, "_links": links})
			return
		}
	}

	// Non-page containers on Cloud v2.
	for _, pair := range []struct {
		plural   string
		singular string
	}{
		{"folders", "folder"},
		{"whiteboards", "whiteboard"},
		{"databases", "database"},
		{"embeds", "embed"},
	} {
		prefix := "/api/v2/" + pair.plural + "/"
		if !strings.HasPrefix(relPath, prefix) {
			continue
		}
		rest := strings.TrimPrefix(relPath, prefix)
		cid, sub, hasSub := strings.Cut(rest, "/")
		ct := f.containers[pair.singular+":"+cid]
		if ct == nil || ct.Unreadable {
			writeJSON(w, http.StatusNotFound, map[string]any{"message": "container not found"})
			return
		}
		if hasSub && sub == "restriction-state" {
			writeJSON(w, http.StatusOK, map[string]any{"state": string(ct.State)})
			return
		}
		if !hasSub {
			obj := map[string]any{
				"id":         ct.ID,
				"type":       ct.Type,
				"title":      ct.Title,
				"parentId":   ct.ParentID,
				"parentType": ct.ParentType,
			}
			if ct.Position != nil {
				obj["position"] = *ct.Position
			} else {
				obj["position"] = nil
			}
			writeJSON(w, http.StatusOK, obj)
			return
		}
	}

	writeJSON(w, http.StatusNotFound, map[string]any{"message": "not found"})
}

func (f *Fake) serverUserJSON(u confluence.User) map[string]any {
	if u.DisplayName == "" && u.Username == "" && u.UserKey == "" {
		return nil
	}
	return map[string]any{
		"type":        "known",
		"username":    u.Username,
		"userKey":     u.UserKey,
		"displayName": u.DisplayName,
		"email":       u.Email,
		"timeZone":    u.TimeZone,
	}
}

func (f *Fake) serverSpaceJSON(s *FakeSpace) map[string]any {
	obj := map[string]any{
		"id":     s.ID,
		"key":    s.Key,
		"name":   s.Name,
		"type":   s.Type,
		"status": s.Status,
		"description": map[string]any{
			"plain": map[string]any{
				"representation": "plain",
				"value":          s.Description,
			},
		},
		"_links": map[string]any{
			"webui": "/display/" + s.Key,
		},
	}
	if s.HomepageID != "" {
		obj["homepage"] = map[string]any{"id": s.HomepageID}
	}
	return obj
}

func (f *Fake) serverPageJSON(p *FakePage, includeBody bool) map[string]any {
	anc := make([]map[string]any, 0, len(p.Ancestors))
	for _, id := range p.Ancestors {
		anc = append(anc, map[string]any{"id": id})
	}
	var pos any = "none"
	if p.Position != nil {
		pos = *p.Position
	}
	obj := map[string]any{
		"id":     p.ID,
		"type":   "page",
		"status": p.Status,
		"title":  p.Title,
		"space": map[string]any{
			"id":  p.SpaceID,
			"key": p.SpaceKey,
		},
		"ancestors":  anc,
		"extensions": map[string]any{"position": pos},
		"history": map[string]any{
			"createdDate": p.CreatedAt,
			"createdBy":   f.serverUserJSON(p.Author),
		},
		"version": map[string]any{
			"number":  p.VersionNumber,
			"when":    p.UpdatedAt,
			"message": p.VersionMessage,
			"by":      f.serverUserJSON(p.VersionAuthor),
		},
		"_links": map[string]any{
			"webui": "/display/" + p.SpaceKey + "/" + url.PathEscape(p.Title),
		},
	}
	if includeBody {
		obj["body"] = map[string]any{
			"storage": map[string]any{
				"representation": "storage",
				"value":          p.BodyStorage,
			},
		}
	}
	return obj
}

func (f *Fake) serverStart(r *http.Request) int {
	n, err := strconv.Atoi(r.URL.Query().Get("start"))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func (f *Fake) serveServer(w http.ResponseWriter, r *http.Request, relPath string) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"message": "read-only fake"})
		return
	}

	if relPath == "/rest/api/space" {
		var matched []*FakeSpace
		for _, s := range f.spaces {
			if !s.Unreadable {
				matched = append(matched, s)
			}
		}
		start := f.serverStart(r)
		lim := f.limitOf(r)
		end := min(start+lim, len(matched))
		results := make([]map[string]any, 0, max(0, end-start))
		if start < len(matched) {
			for _, s := range matched[start:end] {
				results = append(results, f.serverSpaceJSON(s))
			}
		}
		links := map[string]any{"base": f.baseURL}
		if end < len(matched) {
			links["next"] = fmt.Sprintf("%s/rest/api/space?limit=%d&start=%d", f.basePath, lim, end)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"results": results,
			"start":   start,
			"limit":   lim,
			"size":    len(results),
			"_links":  links,
		})
		return
	}

	if strings.HasPrefix(relPath, "/rest/api/space/") {
		key := strings.TrimPrefix(relPath, "/rest/api/space/")
		key, _ = url.PathUnescape(key)
		for _, s := range f.spaces {
			if strings.EqualFold(s.Key, key) && !s.Unreadable {
				writeJSON(w, http.StatusOK, f.serverSpaceJSON(s))
				return
			}
		}
		writeJSON(w, http.StatusNotFound, map[string]any{"message": "space not found"})
		return
	}

	if relPath == "/rest/api/content" {
		spaceKey := r.URL.Query().Get("spaceKey")
		status := r.URL.Query().Get("status")
		expand := r.URL.Query().Get("expand")
		includeBody := strings.Contains(expand, "body.storage")
		var matched []*FakePage
		for _, p := range f.pages {
			if p.Unreadable {
				continue
			}
			if spaceKey != "" && !strings.EqualFold(p.SpaceKey, spaceKey) {
				continue
			}
			if status != "" && !strings.EqualFold(p.Status, status) {
				continue
			}
			matched = append(matched, p)
		}
		start := f.serverStart(r)
		lim := f.limitOf(r)
		end := min(start+lim, len(matched))
		results := make([]map[string]any, 0, max(0, end-start))
		if start < len(matched) {
			for _, p := range matched[start:end] {
				results = append(results, f.serverPageJSON(p, includeBody))
			}
		}
		links := map[string]any{"base": f.baseURL}
		if f.overrideNextLink != "" {
			links["next"] = f.overrideNextLink
		} else if end < len(matched) {
			links["next"] = fmt.Sprintf("%s/rest/api/content?spaceKey=%s&type=page&limit=%d&start=%d", f.basePath, url.QueryEscape(spaceKey), lim, end)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"results": results,
			"start":   start,
			"limit":   lim,
			"size":    len(results),
			"_links":  links,
		})
		return
	}

	if strings.HasPrefix(relPath, "/rest/api/content/") {
		rest := strings.TrimPrefix(relPath, "/rest/api/content/")
		pageID, sub, hasSub := strings.Cut(rest, "/")
		var pg *FakePage
		for _, p := range f.pages {
			if p.ID == pageID {
				pg = p
				break
			}
		}
		if pg == nil || pg.Unreadable {
			writeJSON(w, http.StatusNotFound, map[string]any{"message": "content not found"})
			return
		}
		if !hasSub {
			includeBody := strings.Contains(r.URL.Query().Get("expand"), "body.storage")
			writeJSON(w, http.StatusOK, f.serverPageJSON(pg, includeBody))
			return
		}
		switch sub {
		case "child/page":
			var matched []*FakePage
			for _, p := range f.pages {
				if p.ParentID == pg.ID && !p.Unreadable {
					matched = append(matched, p)
				}
			}
			start := f.serverStart(r)
			lim := f.limitOf(r)
			end := min(start+lim, len(matched))
			results := make([]map[string]any, 0, max(0, end-start))
			if start < len(matched) {
				for _, ch := range matched[start:end] {
					results = append(results, f.serverPageJSON(ch, false))
				}
			}
			links := map[string]any{"base": f.baseURL}
			if end < len(matched) {
				links["next"] = fmt.Sprintf("%s/rest/api/content/%s/child/page?limit=%d&start=%d", f.basePath, pg.ID, lim, end)
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"results": results,
				"start":   start,
				"limit":   lim,
				"size":    len(results),
				"_links":  links,
			})
			return
		case "label":
			start := f.serverStart(r)
			lim := f.limitOf(r)
			end := min(start+lim, len(pg.Labels))
			var results []confluence.Label
			if start < len(pg.Labels) {
				results = pg.Labels[start:end]
			} else {
				results = []confluence.Label{}
			}
			links := map[string]any{"base": f.baseURL}
			if end < len(pg.Labels) {
				links["next"] = fmt.Sprintf("%s/rest/api/content/%s/label?limit=%d&start=%d", f.basePath, pg.ID, lim, end)
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"results": results,
				"start":   start,
				"limit":   lim,
				"size":    len(results),
				"_links":  links,
			})
			return
		case "child/attachment":
			start := f.serverStart(r)
			lim := f.limitOf(r)
			end := min(start+lim, len(pg.Attachments))
			results := make([]map[string]any, 0, max(0, end-start))
			if start < len(pg.Attachments) {
				for _, att := range pg.Attachments[start:end] {
					dl := att.OverrideDownloadLink
					if dl == "" {
						dl = "/download/attachments/" + pg.ID + "/" + url.PathEscape(att.Meta.Title) + "?version=1&api=v2"
					}
					results = append(results, map[string]any{
						"id":     att.Meta.ID,
						"type":   "attachment",
						"status": "current",
						"title":  att.Meta.Title,
						"extensions": map[string]any{
							"mediaType": att.Meta.MediaType,
							"fileSize":  att.Meta.Size,
							"comment":   att.Meta.Comment,
						},
						"history": map[string]any{"createdDate": att.Meta.CreatedAt},
						"version": map[string]any{
							"number": max(att.Meta.Version.Number, 1),
							"when":   att.Meta.Version.CreatedAt,
						},
						"_links": map[string]any{"download": dl},
					})
				}
			}
			links := map[string]any{"base": f.baseURL}
			if end < len(pg.Attachments) {
				links["next"] = fmt.Sprintf("%s/rest/api/content/%s/child/attachment?limit=%d&start=%d", f.basePath, pg.ID, lim, end)
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"results": results,
				"start":   start,
				"limit":   lim,
				"size":    len(results),
				"_links":  links,
			})
			return
		case "restriction/relevantViewRestrictions":
			if f.noRelevantView {
				writeJSON(w, http.StatusNotFound, map[string]any{"message": "not supported"})
				return
			}
			if pg.RestrictionFail > 0 {
				writeJSON(w, pg.RestrictionFail, map[string]any{"message": "restriction unavailable"})
				return
			}
			f.writeServerRestriction(w, pg, true)
			return
		case "restriction/byOperation/read":
			if pg.RestrictionFail > 0 {
				writeJSON(w, pg.RestrictionFail, map[string]any{"message": "restriction unavailable"})
				return
			}
			f.writeServerRestriction(w, pg, false)
			return
		}
	}

	writeJSON(w, http.StatusNotFound, map[string]any{"message": "not found"})
}

func (f *Fake) writeServerRestriction(w http.ResponseWriter, pg *FakePage, relevant bool) {
	userRes := make([]map[string]any, 0, len(pg.ServerReadUsers))
	for _, u := range pg.ServerReadUsers {
		userRes = append(userRes, map[string]any{"username": u})
	}
	groupRes := make([]map[string]any, 0, len(pg.ServerReadGroups))
	for _, g := range pg.ServerReadGroups {
		groupRes = append(groupRes, map[string]any{"name": g})
	}
	editRes := make([]map[string]any, 0, len(pg.ServerEditUsers))
	for _, u := range pg.ServerEditUsers {
		editRes = append(editRes, map[string]any{"username": u})
	}
	readEntry := map[string]any{
		"operation": "read",
		"restrictions": map[string]any{
			"user":  map[string]any{"results": userRes, "size": len(userRes)},
			"group": map[string]any{"results": groupRes, "size": len(groupRes)},
		},
	}
	if pg.ServerRestrictionSource != "" {
		readEntry["content"] = map[string]any{"id": pg.ServerRestrictionSource}
	} else {
		readEntry["content"] = map[string]any{"id": pg.ID}
	}
	if f.serverRestrictFmt == "wrapped" {
		writeJSON(w, http.StatusOK, map[string]any{
			"restrictions": map[string]any{
				"read": readEntry,
				"update": map[string]any{
					"operation": "update",
					"restrictions": map[string]any{
						"user":  map[string]any{"results": editRes, "size": len(editRes)},
						"group": map[string]any{"results": []any{}, "size": 0},
					},
				},
			},
		})
		return
	}
	if relevant {
		results := []map[string]any{}
		if len(userRes) > 0 || len(groupRes) > 0 {
			results = append(results, readEntry)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"results": results,
			"start":   0,
			"limit":   50,
			"size":    len(results),
		})
		return
	}
	writeJSON(w, http.StatusOK, readEntry)
}
