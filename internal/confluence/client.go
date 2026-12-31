package confluence

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/outbound"
)

// Options configures a read-only Confluence client.
type Options struct {
	Kind    Kind
	BaseURL string
	// Email is required for KindCloud Basic auth and must be empty for KindServer.
	Email string
	Token string
	// Policy enforces HTTPS, public addresses, KURA_IMPORT_PRIVATE_HOSTS, and metadata blocking.
	Policy outbound.Policy
	// HTTP overrides the transport client in tests.
	// Redirects, cookies, and client-level timeouts are always disabled.
	HTTP *http.Client
	// RedirectHTTP overrides the transport client used when following a single
	// Cloud attachment download redirect (tests only). The strict public-only
	// HTTPS check still runs, and redirects, cookies, and timeouts are disabled.
	RedirectHTTP *http.Client
	// Now, Sleep, and Jitter replace clock, backoff sleep, and 0.7..1.3 jitter in tests.
	Now    func() time.Time
	Sleep  func(ctx context.Context, d time.Duration) error
	Jitter func() float64
	// MaxAnswerBytes overrides MaxJSONBytes when > 0.
	MaxAnswerBytes int64
	// MaxItems overrides MaxItems for page-collecting helpers when > 0.
	MaxItems int
	// MaxPages overrides MaxPages for PageTree when > 0.
	MaxPages int
	// MaxInlineWait overrides MaxInlineWait when > 0.
	MaxInlineWait time.Duration
}

// Client talks to one Confluence Cloud or self-hosted instance. It only performs
// read operations, serializes requests, enforces the shared outbound limits and
// address rules, and never follows redirects.
type Client struct {
	kind     Kind
	reader   *outbound.Reader
	maxPages int
}

// New validates opts and returns a read-only Confluence client.
func New(opts Options) (*Client, error) {
	if opts.Kind != KindCloud && opts.Kind != KindServer {
		return nil, &Error{Kind: ErrBadResponse, Message: "Confluence kind must be cloud or server"}
	}
	rawBase := strings.TrimSpace(opts.BaseURL)
	if rawBase == "" {
		return nil, blockedErr()
	}
	if err := opts.Policy.CheckURL(rawBase); err != nil {
		if errors.Is(err, outbound.ErrBlockedAddress) || strings.Contains(err.Error(), "https") {
			return nil, blockedErr()
		}
		return nil, &Error{Kind: ErrBadResponse, Message: "invalid Confluence URL"}
	}
	u, err := url.Parse(rawBase)
	if err != nil || u.RawQuery != "" || strings.ContainsAny(rawBase, "?#") || u.User != nil {
		return nil, &Error{Kind: ErrBadResponse, Message: "invalid Confluence URL"}
	}
	host, _, _, ok := outbound.NormalizeHostPort(u)
	if !ok {
		return nil, blockedErr()
	}
	basePath := strings.TrimRight(u.Path, "/")
	if outbound.HasDotSegment(basePath) {
		return nil, &Error{Kind: ErrBadResponse, Message: "invalid Confluence URL"}
	}
	authMode := outbound.AuthBearer
	var allowedPost []string
	if opts.Kind == KindCloud {
		authMode = outbound.AuthBasic
		allowedPost = []string{"/api/v2/users-bulk"}
		if host == "api.atlassian.com" {
			rest, found := strings.CutPrefix(basePath, "/ex/confluence/")
			rest = strings.TrimSuffix(rest, "/wiki")
			if !found || rest == "" || strings.Contains(rest, "/") {
				return nil, &Error{Kind: ErrBadResponse, Message: "invalid Confluence Cloud gateway URL"}
			}
		}
		if !strings.HasSuffix(basePath, "/wiki") {
			basePath += "/wiki"
		}
		u.Path = basePath
		u.RawPath = ""
		rawBase = strings.TrimRight(u.String(), "/")
	}
	reader, err := outbound.NewReader(outbound.ReaderOptions{
		Product:          "Confluence",
		BaseURL:          rawBase,
		AuthMode:         authMode,
		Email:            opts.Email,
		Token:            opts.Token,
		AllowedPostPaths: allowedPost,
		Policy:           opts.Policy,
		HTTP:             opts.HTTP,
		RedirectHTTP:     opts.RedirectHTTP,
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
	maxPages := opts.MaxPages
	if maxPages <= 0 {
		maxPages = MaxPages
	}
	return &Client{
		kind:     opts.Kind,
		reader:   reader,
		maxPages: maxPages,
	}, nil
}

// Kind returns KindCloud or KindServer.
func (c *Client) Kind() Kind { return c.kind }

// BaseURL returns the normalized Confluence base URL (ending in /wiki for Cloud).
func (c *Client) BaseURL() string { return c.reader.BaseURL() }

func (c *Client) doJSON(ctx context.Context, method, relPath string, in, out any) (outbound.ResponseMeta, error) {
	meta, err := c.reader.DoJSON(ctx, method, relPath, in, out)
	return meta, mapErr(err)
}

func pathSegment(s string) (string, error) {
	seg, ok := outbound.PathSegment(s)
	if !ok {
		return "", &Error{Kind: ErrBadResponse, Message: "invalid Confluence identifier"}
	}
	return seg, nil
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func quoteCQL(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return `"` + s + `"`
}

func (c *Client) pageSize(requested int) int {
	n := requested
	if n <= 0 {
		n = DefaultPageSize
	}
	if c.kind == KindCloud && n > MaxCloudPageSize {
		n = MaxCloudPageSize
	}
	return n
}

func extractNextLinkHeader(header http.Header) string {
	if header == nil {
		return ""
	}
	for _, line := range header.Values("Link") {
		rest := line
		for rest != "" {
			start := strings.IndexByte(rest, '<')
			if start < 0 {
				break
			}
			end := strings.IndexByte(rest[start+1:], '>')
			if end < 0 {
				break
			}
			linkURL := strings.TrimSpace(rest[start+1 : start+1+end])
			rest = rest[start+1+end+1:]
			params := rest
			if comma := strings.IndexByte(rest, ','); comma >= 0 {
				params = rest[:comma]
				rest = rest[comma+1:]
			} else {
				rest = ""
			}
			if linkHasRelNext(params) {
				return linkURL
			}
		}
	}
	return ""
}

func linkHasRelNext(params string) bool {
	for part := range strings.SplitSeq(params, ";") {
		k, v, ok := strings.Cut(part, "=")
		if !ok || !strings.EqualFold(strings.TrimSpace(k), "rel") {
			continue
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
			v = v[1 : len(v)-1]
		}
		for tok := range strings.FieldsSeq(v) {
			if strings.EqualFold(tok, "next") {
				return true
			}
		}
	}
	return false
}

func (c *Client) extractCursor(header http.Header, bodyNext string) (string, error) {
	rawNext := extractNextLinkHeader(header)
	if rawNext == "" {
		rawNext = strings.TrimSpace(bodyNext)
	}
	if rawNext == "" {
		return "", nil
	}
	if outbound.HasControl(rawNext) {
		return "", &Error{Kind: ErrBadResponse, Message: "invalid pagination link"}
	}
	var u *url.URL
	if strings.HasPrefix(rawNext, "//") || strings.Contains(rawNext, "://") {
		var ok bool
		u, ok = c.reader.SameOriginAndPrefix(rawNext)
		if !ok {
			return "", blockedErr()
		}
	} else {
		var err error
		u, err = url.Parse(rawNext)
		if err != nil || u.User != nil || u.Fragment != "" || strings.ContainsRune(rawNext, '#') {
			return "", blockedErr()
		}
		if outbound.HasDotSegment(u.Path) || outbound.HasDotSegment(u.EscapedPath()) {
			return "", blockedErr()
		}
		if u.Path != "" && strings.HasPrefix(u.Path, "/") && c.reader.BasePath() != "" {
			allowed := strings.HasPrefix(u.Path, c.reader.BasePath()+"/") ||
				strings.HasPrefix(u.Path, "/api/v2/") ||
				strings.HasPrefix(u.Path, "/rest/api/") ||
				(c.kind == KindCloud && (strings.HasPrefix(u.Path, "/wiki/api/v2/") || strings.HasPrefix(u.Path, "/wiki/rest/api/")))
			if !allowed {
				return "", blockedErr()
			}
		}
	}
	tok := u.Query().Get("cursor")
	if tok == "" {
		return "", &Error{Kind: ErrBadResponse, Message: "pagination link has no cursor"}
	}
	return tok, nil
}

func (c *Client) parseNextOffsetLink(bodyNext string) (nextStart int, hasStart, hasLink bool, err error) {
	rawNext := strings.TrimSpace(bodyNext)
	if rawNext == "" {
		return 0, false, false, nil
	}
	if outbound.HasControl(rawNext) {
		return 0, false, false, &Error{Kind: ErrBadResponse, Message: "invalid pagination link"}
	}
	var u *url.URL
	if strings.HasPrefix(rawNext, "//") || strings.Contains(rawNext, "://") {
		var ok bool
		u, ok = c.reader.SameOriginAndPrefix(rawNext)
		if !ok {
			return 0, false, false, blockedErr()
		}
	} else {
		var parseErr error
		u, parseErr = url.Parse(rawNext)
		if parseErr != nil || u.User != nil || u.Fragment != "" || strings.ContainsRune(rawNext, '#') {
			return 0, false, false, blockedErr()
		}
		if outbound.HasDotSegment(u.Path) || outbound.HasDotSegment(u.EscapedPath()) {
			return 0, false, false, blockedErr()
		}
		if u.Path != "" && strings.HasPrefix(u.Path, "/") && c.reader.BasePath() != "" {
			if !strings.HasPrefix(u.Path, c.reader.BasePath()+"/") && !strings.HasPrefix(u.Path, "/rest/api/") {
				return 0, false, false, blockedErr()
			}
		}
	}
	rawStart := strings.TrimSpace(u.Query().Get("start"))
	if rawStart == "" {
		return 0, false, true, nil
	}
	n, convErr := strconv.Atoi(rawStart)
	if convErr != nil || n < 0 {
		return 0, false, true, &Error{Kind: ErrBadResponse, Message: "invalid pagination offset"}
	}
	return n, true, true, nil
}

func (c *Client) serverNextOffset(bodyNext string, start, rawCount, totalCount int) (int, bool, error) {
	linkStart, hasStart, hasLink, err := c.parseNextOffsetLink(bodyNext)
	if err != nil {
		return 0, false, err
	}
	if hasLink {
		if !hasStart {
			return 0, false, &Error{Kind: ErrBadResponse, Message: "pagination link has no start offset"}
		}
		if linkStart <= start {
			return 0, false, &Error{Kind: ErrBadResponse, Message: "pagination offset did not advance"}
		}
		return linkStart, true, nil
	}
	if rawCount > 0 && totalCount > 0 && start+rawCount < totalCount {
		return start + rawCount, true, nil
	}
	return 0, false, nil
}

// Myself verifies credentials via GET /rest/api/user/current (prefixed with /wiki on Cloud).
func (c *Client) Myself(ctx context.Context) (User, error) {
	var raw struct {
		AccountID     string `json:"accountId"`
		Username      string `json:"username"`
		UserKey       string `json:"userKey"`
		DisplayName   string `json:"displayName"`
		PublicName    string `json:"publicName"`
		Email         string `json:"email"`
		Type          string `json:"type"`
		AccountType   string `json:"accountType"`
		AccountStatus string `json:"accountStatus"`
		TimeZone      string `json:"timeZone"`
	}
	if _, err := c.doJSON(ctx, http.MethodGet, "/rest/api/user/current", nil, &raw); err != nil {
		return User{}, err
	}
	accType := raw.AccountType
	if accType == "" {
		accType = raw.Type
	}
	return User{
		AccountID:     raw.AccountID,
		Username:      raw.Username,
		UserKey:       raw.UserKey,
		DisplayName:   raw.DisplayName,
		PublicName:    raw.PublicName,
		Email:         raw.Email,
		AccountType:   accType,
		AccountStatus: raw.AccountStatus,
		TimeZone:      raw.TimeZone,
	}, nil
}

type rawCloudSpace struct {
	ID           FlexID `json:"id"`
	Key          string `json:"key"`
	Name         string `json:"name"`
	Type         string `json:"type"`
	Status       string `json:"status"`
	AuthorID     string `json:"authorId"`
	SpaceOwnerID string `json:"spaceOwnerId"`
	CreatedAt    string `json:"createdAt"`
	HomepageID   FlexID `json:"homepageId"`
	Description  struct {
		Plain struct {
			Value string `json:"value"`
		} `json:"plain"`
	} `json:"description"`
	Links struct {
		WebUI string `json:"webui"`
	} `json:"_links"`
}

func (r rawCloudSpace) toSpace() Space {
	return Space{
		ID:          r.ID,
		Key:         r.Key,
		Name:        r.Name,
		Type:        r.Type,
		Status:      r.Status,
		Description: r.Description.Plain.Value,
		HomepageID:  r.HomepageID,
		AuthorID:    r.AuthorID,
		OwnerID:     r.SpaceOwnerID,
		CreatedAt:   r.CreatedAt,
		WebURL:      r.Links.WebUI,
	}
}

type rawServerSpace struct {
	ID          FlexID `json:"id"`
	Key         string `json:"key"`
	Name        string `json:"name"`
	Type        string `json:"type"`
	Status      string `json:"status"`
	Description struct {
		Plain struct {
			Value string `json:"value"`
		} `json:"plain"`
	} `json:"description"`
	Homepage *struct {
		ID FlexID `json:"id"`
	} `json:"homepage"`
	Creator *struct {
		UserKey  string `json:"userKey"`
		Username string `json:"username"`
	} `json:"creator"`
	CreationDate string `json:"creationDate"`
	Links        struct {
		WebUI string `json:"webui"`
	} `json:"_links"`
}

func (r rawServerSpace) toSpace() Space {
	sp := Space{
		ID:          r.ID,
		Key:         r.Key,
		Name:        r.Name,
		Type:        r.Type,
		Status:      r.Status,
		Description: r.Description.Plain.Value,
		CreatedAt:   r.CreationDate,
		WebURL:      r.Links.WebUI,
	}
	if r.Homepage != nil {
		sp.HomepageID = r.Homepage.ID
	}
	if r.Creator != nil {
		if r.Creator.UserKey != "" {
			sp.AuthorID = r.Creator.UserKey
		} else {
			sp.AuthorID = r.Creator.Username
		}
	}
	return sp
}

// ListSpacesPage reads one page of spaces visible to the token.
func (c *Client) ListSpacesPage(ctx context.Context, req SpaceRequest) (SpacesPage, error) {
	status := strings.TrimSpace(req.Status)
	if status == "" {
		status = "current"
	}
	limit := c.pageSize(req.PageSize)
	if c.kind == KindCloud {
		q := url.Values{
			"limit":              {strconv.Itoa(limit)},
			"description-format": {"plain"},
		}
		if status != "all" {
			q.Set("status", status)
		}
		if req.Cursor.Token != "" {
			q.Set("cursor", req.Cursor.Token)
		}
		var raw struct {
			Results []rawCloudSpace `json:"results"`
			Links   struct {
				Next string `json:"next"`
			} `json:"_links"`
		}
		meta, err := c.doJSON(ctx, http.MethodGet, "/api/v2/spaces?"+q.Encode(), nil, &raw)
		if err != nil {
			return SpacesPage{}, err
		}
		spaces := make([]Space, 0, len(raw.Results))
		for _, it := range raw.Results {
			spaces = append(spaces, it.toSpace())
		}
		nextTok, err := c.extractCursor(meta.Header, raw.Links.Next)
		if err != nil {
			return SpacesPage{}, err
		}
		var next Cursor
		if nextTok != "" {
			next.Token = nextTok
		}
		return SpacesPage{
			Spaces: spaces,
			IsLast: nextTok == "",
			Next:   next,
		}, nil
	}

	start := max(req.Cursor.Start, 0)
	q := url.Values{
		"limit":  {strconv.Itoa(limit)},
		"start":  {strconv.Itoa(start)},
		"expand": {"description.plain,homepage"},
	}
	var raw struct {
		Results    []rawServerSpace `json:"results"`
		Start      int              `json:"start"`
		Limit      int              `json:"limit"`
		Size       int              `json:"size"`
		TotalCount int              `json:"totalCount"`
		Links      struct {
			Next string `json:"next"`
		} `json:"_links"`
	}
	if _, err := c.doJSON(ctx, http.MethodGet, "/rest/api/space?"+q.Encode(), nil, &raw); err != nil {
		return SpacesPage{}, err
	}
	nextStart, hasMore, err := c.serverNextOffset(raw.Links.Next, start, len(raw.Results), raw.TotalCount)
	if err != nil {
		return SpacesPage{}, err
	}
	spaces := make([]Space, 0, len(raw.Results))
	for _, it := range raw.Results {
		sp := it.toSpace()
		if status != "all" && sp.Status != "" && !strings.EqualFold(sp.Status, status) {
			continue
		}
		spaces = append(spaces, sp)
	}
	var next Cursor
	if hasMore {
		next.Start = nextStart
	}
	return SpacesPage{
		Spaces: spaces,
		IsLast: !hasMore,
		Next:   next,
	}, nil
}

// Space reads one space by its key (never treating a digit-only key as an ID).
// ErrNotFound means the space does not exist or the token cannot read it.
func (c *Client) Space(ctx context.Context, key string) (Space, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return Space{}, &Error{Kind: ErrBadResponse, Message: "invalid Confluence space key"}
	}
	if c.kind == KindCloud {
		var cursor string
		seenCursors := map[string]bool{}
		var foldMatch *Space
		for {
			q := url.Values{
				"keys":               {key},
				"description-format": {"plain"},
				"limit":              {"25"},
			}
			if cursor != "" {
				q.Set("cursor", cursor)
			}
			var raw struct {
				Results []rawCloudSpace `json:"results"`
				Links   struct {
					Next string `json:"next"`
				} `json:"_links"`
			}
			meta, err := c.doJSON(ctx, http.MethodGet, "/api/v2/spaces?"+q.Encode(), nil, &raw)
			if err != nil {
				return Space{}, err
			}
			for _, it := range raw.Results {
				if it.Key == key {
					return it.toSpace(), nil
				}
				if foldMatch == nil && strings.EqualFold(it.Key, key) {
					sp := it.toSpace()
					foldMatch = &sp
				}
			}
			nextTok, err := c.extractCursor(meta.Header, raw.Links.Next)
			if err != nil {
				return Space{}, err
			}
			if nextTok == "" {
				break
			}
			if seenCursors[nextTok] {
				return Space{}, &Error{Kind: ErrBadResponse, Message: "pagination cursor did not advance"}
			}
			seenCursors[nextTok] = true
			cursor = nextTok
		}
		if foldMatch != nil {
			return *foldMatch, nil
		}
		return Space{}, &Error{Kind: ErrNotFound, Status: http.StatusNotFound, Message: "space not found or unreadable"}
	}
	seg, err := pathSegment(key)
	if err != nil {
		return Space{}, err
	}
	var raw rawServerSpace
	if _, err := c.doJSON(ctx, http.MethodGet, "/rest/api/space/"+seg+"?expand=description.plain,homepage", nil, &raw); err != nil {
		return Space{}, err
	}
	if raw.Key != "" && !strings.EqualFold(raw.Key, key) {
		return Space{}, &Error{Kind: ErrNotFound, Status: http.StatusNotFound, Message: "space not found or unreadable"}
	}
	return raw.toSpace(), nil
}

// SpaceByID reads one Confluence Cloud space by its numeric ID.
// ErrNotFound means the space does not exist or the token cannot read it.
func (c *Client) SpaceByID(ctx context.Context, id string) (Space, error) {
	if c.kind != KindCloud {
		return Space{}, &Error{Kind: ErrBadResponse, Message: "space lookup by ID is only available on Confluence Cloud"}
	}
	id = strings.TrimSpace(id)
	if !isDigits(id) {
		return Space{}, &Error{Kind: ErrBadResponse, Message: "invalid Confluence space ID"}
	}
	seg, err := pathSegment(id)
	if err != nil {
		return Space{}, err
	}
	var raw rawCloudSpace
	if _, err := c.doJSON(ctx, http.MethodGet, "/api/v2/spaces/"+seg+"?description-format=plain", nil, &raw); err != nil {
		return Space{}, err
	}
	return raw.toSpace(), nil
}

// CheckSpaceAccess verifies that the token can read the space identified by key.
// Missing or unreadable spaces return a SkippedItem with Reason SkipUnreadable
// instead of an error; authentication, rate-limit, redirect, and address errors
// are returned directly.
func (c *Client) CheckSpaceAccess(ctx context.Context, key string) (Space, *SkippedItem, error) {
	sp, err := c.Space(ctx, key)
	return c.finishSpaceAccess(ctx, sp, err, "", key)
}

// CheckSpaceAccessByID verifies that the token can read the Cloud space identified
// by numeric ID. Missing or unreadable spaces return a SkippedItem with Reason
// SkipUnreadable instead of an error.
func (c *Client) CheckSpaceAccessByID(ctx context.Context, id string) (Space, *SkippedItem, error) {
	sp, err := c.SpaceByID(ctx, id)
	return c.finishSpaceAccess(ctx, sp, err, id, "")
}

func (c *Client) finishSpaceAccess(ctx context.Context, sp Space, err error, fallbackID, fallbackKey string) (Space, *SkippedItem, error) {
	if err != nil {
		if KindOf(err) == ErrNotFound {
			item := &SkippedItem{
				Kind:   "space",
				ID:     FlexID(strings.TrimSpace(fallbackID)),
				Key:    strings.TrimSpace(fallbackKey),
				Reason: SkipUnreadable,
				Detail: "space not found or token cannot read it",
			}
			return Space{}, item, nil
		}
		return Space{}, nil, err
	}
	if c.kind == KindCloud && sp.ID != "" {
		seg, err := pathSegment(string(sp.ID))
		if err != nil {
			return Space{}, nil, err
		}
		var ops struct {
			Operations []struct {
				Operation  string `json:"operation"`
				TargetType string `json:"targetType"`
			} `json:"operations"`
		}
		if _, err := c.doJSON(ctx, http.MethodGet, "/api/v2/spaces/"+seg+"/operations", nil, &ops); err != nil {
			if KindOf(err) == ErrNotFound {
				return Space{}, &SkippedItem{
					Kind:   "space",
					ID:     sp.ID,
					Key:    sp.Key,
					Title:  sp.Name,
					Reason: SkipUnreadable,
					Detail: "token cannot read this space",
				}, nil
			}
			return Space{}, nil, err
		}
		if len(ops.Operations) > 0 {
			canRead := false
			for _, op := range ops.Operations {
				if strings.EqualFold(op.Operation, "read") && (op.TargetType == "" || strings.EqualFold(op.TargetType, "space")) {
					canRead = true
					break
				}
			}
			if !canRead {
				return Space{}, &SkippedItem{
					Kind:   "space",
					ID:     sp.ID,
					Key:    sp.Key,
					Title:  sp.Name,
					Reason: SkipUnreadable,
					Detail: "token lacks read permission on this space",
				}, nil
			}
		}
	}
	return sp, nil, nil
}

// CountPages returns a dry-run page count using CQL search with limit=0 so no
// page bodies are fetched. Cloud uses /rest/api/search (which documents totalSize);
// self-hosted uses /rest/api/content/search. If the endpoint does not expose a
// total or returns 404/410, HasTotal is false and err is nil.
func (c *Client) CountPages(ctx context.Context, spaceKey string) (PageCount, error) {
	spaceKey = strings.TrimSpace(spaceKey)
	if spaceKey == "" || outbound.HasControl(spaceKey) {
		return PageCount{}, &Error{Kind: ErrBadResponse, Message: "invalid Confluence space key"}
	}
	cql := "space = " + quoteCQL(spaceKey) + " AND type = page"
	q := url.Values{
		"cql":   {cql},
		"limit": {"0"},
	}
	searchPath := "/rest/api/content/search?"
	if c.kind == KindCloud {
		searchPath = "/rest/api/search?"
	}
	var raw struct {
		TotalSize  *int64 `json:"totalSize"`
		TotalCount *int64 `json:"totalCount"`
	}
	if _, err := c.doJSON(ctx, http.MethodGet, searchPath+q.Encode(), nil, &raw); err != nil {
		if KindOf(err) == ErrNotFound {
			return PageCount{HasTotal: false}, nil
		}
		return PageCount{}, err
	}
	if raw.TotalSize != nil {
		return PageCount{Total: *raw.TotalSize, HasTotal: true, Exact: true, Source: "cql_search"}, nil
	}
	if raw.TotalCount != nil {
		return PageCount{Total: *raw.TotalCount, HasTotal: true, Exact: true, Source: "cql_search"}, nil
	}
	return PageCount{HasTotal: false}, nil
}

type rawCloudPage struct {
	ID         FlexID          `json:"id"`
	Status     string          `json:"status"`
	Title      string          `json:"title"`
	SpaceID    FlexID          `json:"spaceId"`
	ParentID   FlexID          `json:"parentId"`
	ParentType string          `json:"parentType"`
	Position   FlexOptionalInt `json:"position"`
	AuthorID   string          `json:"authorId"`
	OwnerID    string          `json:"ownerId"`
	Subtype    string          `json:"subtype"`
	CreatedAt  string          `json:"createdAt"`
	Version    struct {
		CreatedAt string `json:"createdAt"`
		Message   string `json:"message"`
		Number    int    `json:"number"`
		MinorEdit bool   `json:"minorEdit"`
		AuthorID  string `json:"authorId"`
	} `json:"version"`
	Body struct {
		Storage struct {
			Representation string `json:"representation"`
			Value          string `json:"value"`
		} `json:"storage"`
	} `json:"body"`
	Links struct {
		WebUI string `json:"webui"`
	} `json:"_links"`
}

func (r rawCloudPage) toPage() Page {
	return Page{
		ID:         r.ID,
		SpaceID:    r.SpaceID,
		Title:      r.Title,
		Status:     r.Status,
		ParentID:   r.ParentID,
		ParentType: r.ParentType,
		Position:   r.Position.Ptr(),
		Subtype:    r.Subtype,
		AuthorID:   r.AuthorID,
		OwnerID:    r.OwnerID,
		CreatedAt:  r.CreatedAt,
		Version: PageVersion{
			Number:    r.Version.Number,
			CreatedAt: r.Version.CreatedAt,
			Message:   r.Version.Message,
			MinorEdit: r.Version.MinorEdit,
			AuthorID:  r.Version.AuthorID,
		},
		BodyStorage: r.Body.Storage.Value,
		WebURL:      r.Links.WebUI,
	}
}

type rawServerUser struct {
	AccountID   string `json:"accountId"`
	Username    string `json:"username"`
	UserKey     string `json:"userKey"`
	DisplayName string `json:"displayName"`
	PublicName  string `json:"publicName"`
	Email       string `json:"email"`
	Type        string `json:"type"`
	TimeZone    string `json:"timeZone"`
}

func (u *rawServerUser) toUser() *User {
	if u == nil {
		return nil
	}
	return &User{
		AccountID:   u.AccountID,
		Username:    u.Username,
		UserKey:     u.UserKey,
		DisplayName: u.DisplayName,
		PublicName:  u.PublicName,
		Email:       u.Email,
		AccountType: u.Type,
		TimeZone:    u.TimeZone,
	}
}

type rawServerPage struct {
	ID     FlexID `json:"id"`
	Type   string `json:"type"`
	Status string `json:"status"`
	Title  string `json:"title"`
	Space  *struct {
		ID  FlexID `json:"id"`
		Key string `json:"key"`
	} `json:"space"`
	Ancestors []struct {
		ID FlexID `json:"id"`
	} `json:"ancestors"`
	Position   FlexOptionalInt `json:"position"`
	Extensions struct {
		Position FlexOptionalInt `json:"position"`
	} `json:"extensions"`
	History *struct {
		CreatedBy   *rawServerUser `json:"createdBy"`
		CreatedDate string         `json:"createdDate"`
	} `json:"history"`
	Version *struct {
		By        *rawServerUser `json:"by"`
		When      string         `json:"when"`
		Message   string         `json:"message"`
		Number    int            `json:"number"`
		MinorEdit bool           `json:"minorEdit"`
	} `json:"version"`
	Body struct {
		Storage struct {
			Representation string `json:"representation"`
			Value          string `json:"value"`
		} `json:"storage"`
	} `json:"body"`
	Links struct {
		WebUI string `json:"webui"`
	} `json:"_links"`
}

func (r rawServerPage) toPage() Page {
	p := Page{
		ID:          r.ID,
		Title:       r.Title,
		Status:      r.Status,
		Position:    r.Extensions.Position.Ptr(),
		BodyStorage: r.Body.Storage.Value,
		WebURL:      r.Links.WebUI,
	}
	if p.Position == nil {
		p.Position = r.Position.Ptr()
	}
	if r.Space != nil {
		p.SpaceID = r.Space.ID
		p.SpaceKey = r.Space.Key
	}
	if len(r.Ancestors) > 0 {
		p.AncestorIDs = make([]FlexID, 0, len(r.Ancestors))
		for _, a := range r.Ancestors {
			if a.ID != "" {
				p.AncestorIDs = append(p.AncestorIDs, a.ID)
			}
		}
		if len(p.AncestorIDs) > 0 {
			p.ParentID = p.AncestorIDs[len(p.AncestorIDs)-1]
			p.ParentType = "page"
		}
	}
	if r.History != nil {
		p.CreatedAt = r.History.CreatedDate
		if r.History.CreatedBy != nil {
			u := r.History.CreatedBy.toUser()
			p.Author = u
			if u.UserKey != "" {
				p.AuthorID = u.UserKey
			} else if u.Username != "" {
				p.AuthorID = u.Username
			} else {
				p.AuthorID = u.AccountID
			}
		}
	}
	if r.Version != nil {
		p.Version = PageVersion{
			Number:    r.Version.Number,
			CreatedAt: r.Version.When,
			Message:   r.Version.Message,
			MinorEdit: r.Version.MinorEdit,
		}
		if r.Version.By != nil {
			u := r.Version.By.toUser()
			p.Version.Author = u
			if u.UserKey != "" {
				p.Version.AuthorID = u.UserKey
			} else if u.Username != "" {
				p.Version.AuthorID = u.Username
			} else {
				p.Version.AuthorID = u.AccountID
			}
		}
	}
	return p
}

// ListPagesPage reads one page of pages in a space. If the JSON answer exceeds
// MaxAnswerBytes, it halves the page size down to 1. If a single page with
// IncludeBody still exceeds the limit, it re-reads that position without the
// body and returns the single page metadata stub and next cursor alongside
// ErrTooLarge so the caller can report it and continue.
func (c *Client) ListPagesPage(ctx context.Context, req PageListRequest) (PagesPage, error) {
	limit := c.pageSize(req.PageSize)
	halved := 0
	for {
		page, err := c.listPagesOnce(ctx, req, limit)
		if err != nil && KindOf(err) == ErrTooLarge {
			if limit > 1 {
				limit = max(limit/2, 1)
				halved = limit
				continue
			}
			if req.IncludeBody {
				stubReq := req
				stubReq.IncludeBody = false
				stubPage, stubErr := c.listPagesOnce(ctx, stubReq, 1)
				if stubErr == nil {
					stubPage.HalvedTo = 1
					if len(stubPage.Pages) > 0 {
						return stubPage, &Error{Kind: ErrTooLarge, Status: http.StatusOK, Message: "page exceeded size limit"}
					}
					return stubPage, err
				}
				return PagesPage{}, stubErr
			}
			return PagesPage{}, err
		}
		if err != nil {
			return PagesPage{}, err
		}
		page.HalvedTo = halved
		return page, nil
	}
}

func (c *Client) listPagesOnce(ctx context.Context, req PageListRequest, limit int) (PagesPage, error) {
	status := strings.TrimSpace(req.Status)
	if status == "" {
		status = "current"
	}
	if c.kind == KindCloud {
		if req.SpaceID == "" {
			return PagesPage{}, &Error{Kind: ErrBadResponse, Message: "Confluence Cloud requires a space ID"}
		}
		seg, err := pathSegment(string(req.SpaceID))
		if err != nil {
			return PagesPage{}, err
		}
		q := url.Values{
			"limit": {strconv.Itoa(limit)},
		}
		if status != "all" {
			q.Set("status", status)
		}
		if req.Depth == "root" || req.Depth == "all" {
			q.Set("depth", req.Depth)
		}
		if req.IncludeBody {
			q.Set("body-format", "storage")
		}
		if req.Cursor.Token != "" {
			q.Set("cursor", req.Cursor.Token)
		}
		var raw struct {
			Results []rawCloudPage `json:"results"`
			Links   struct {
				Next string `json:"next"`
			} `json:"_links"`
		}
		meta, err := c.doJSON(ctx, http.MethodGet, "/api/v2/spaces/"+seg+"/pages?"+q.Encode(), nil, &raw)
		if err != nil {
			return PagesPage{}, err
		}
		pages := make([]Page, 0, len(raw.Results))
		for _, it := range raw.Results {
			p := it.toPage()
			if p.SpaceKey == "" {
				p.SpaceKey = req.SpaceKey
			}
			pages = append(pages, p)
		}
		nextTok, err := c.extractCursor(meta.Header, raw.Links.Next)
		if err != nil {
			return PagesPage{}, err
		}
		var next Cursor
		if nextTok != "" {
			next.Token = nextTok
		}
		return PagesPage{
			Pages:  pages,
			IsLast: nextTok == "",
			Next:   next,
		}, nil
	}

	if strings.TrimSpace(req.SpaceKey) == "" {
		return PagesPage{}, &Error{Kind: ErrBadResponse, Message: "self-hosted Confluence requires a space key"}
	}
	start := max(req.Cursor.Start, 0)
	expand := "ancestors,extensions.position,history,version"
	if req.IncludeBody {
		expand += ",body.storage"
	}
	q := url.Values{
		"spaceKey": {req.SpaceKey},
		"type":     {"page"},
		"limit":    {strconv.Itoa(limit)},
		"start":    {strconv.Itoa(start)},
		"expand":   {expand},
	}
	if status != "all" {
		q.Set("status", status)
	}
	var raw struct {
		Results    []rawServerPage `json:"results"`
		Start      int             `json:"start"`
		Limit      int             `json:"limit"`
		Size       int             `json:"size"`
		TotalCount int             `json:"totalCount"`
		Links      struct {
			Next string `json:"next"`
		} `json:"_links"`
	}
	if _, err := c.doJSON(ctx, http.MethodGet, "/rest/api/content?"+q.Encode(), nil, &raw); err != nil {
		return PagesPage{}, err
	}
	nextStart, hasMore, err := c.serverNextOffset(raw.Links.Next, start, len(raw.Results), raw.TotalCount)
	if err != nil {
		return PagesPage{}, err
	}
	pages := make([]Page, 0, len(raw.Results))
	for _, it := range raw.Results {
		p := it.toPage()
		if p.SpaceKey == "" {
			p.SpaceKey = req.SpaceKey
		}
		if req.Depth == "root" && p.ParentID != "" {
			continue
		}
		pages = append(pages, p)
	}
	var next Cursor
	if hasMore {
		next.Start = nextStart
	}
	return PagesPage{
		Pages:  pages,
		IsLast: !hasMore,
		Next:   next,
	}, nil
}

// ListChildPagesPage reads one page of direct child pages for pageID.
func (c *Client) ListChildPagesPage(ctx context.Context, pageID string, req PageCursorRequest) (ChildPagesPage, error) {
	seg, err := pathSegment(pageID)
	if err != nil {
		return ChildPagesPage{}, err
	}
	limit := c.pageSize(req.PageSize)
	if c.kind == KindCloud {
		q := url.Values{
			"limit": {strconv.Itoa(limit)},
		}
		if req.Cursor.Token != "" {
			q.Set("cursor", req.Cursor.Token)
		}
		var raw struct {
			Results []struct {
				ID            FlexID          `json:"id"`
				SpaceID       FlexID          `json:"spaceId"`
				Title         string          `json:"title"`
				Status        string          `json:"status"`
				ChildPosition FlexOptionalInt `json:"childPosition"`
			} `json:"results"`
			Links struct {
				Next string `json:"next"`
			} `json:"_links"`
		}
		meta, err := c.doJSON(ctx, http.MethodGet, "/api/v2/pages/"+seg+"/children?"+q.Encode(), nil, &raw)
		if err != nil {
			return ChildPagesPage{}, err
		}
		children := make([]ChildPage, 0, len(raw.Results))
		for _, it := range raw.Results {
			children = append(children, ChildPage{
				ID:       it.ID,
				SpaceID:  it.SpaceID,
				Title:    it.Title,
				Status:   it.Status,
				Type:     "page",
				Position: it.ChildPosition.Ptr(),
			})
		}
		nextTok, err := c.extractCursor(meta.Header, raw.Links.Next)
		if err != nil {
			return ChildPagesPage{}, err
		}
		var next Cursor
		if nextTok != "" {
			next.Token = nextTok
		}
		return ChildPagesPage{
			Children: children,
			IsLast:   nextTok == "",
			Next:     next,
		}, nil
	}

	start := max(req.Cursor.Start, 0)
	q := url.Values{
		"limit":  {strconv.Itoa(limit)},
		"start":  {strconv.Itoa(start)},
		"expand": {"extensions.position"},
	}
	var raw struct {
		Results    []rawServerPage `json:"results"`
		TotalCount int             `json:"totalCount"`
		Links      struct {
			Next string `json:"next"`
		} `json:"_links"`
	}
	if _, err := c.doJSON(ctx, http.MethodGet, "/rest/api/content/"+seg+"/child/page?"+q.Encode(), nil, &raw); err != nil {
		return ChildPagesPage{}, err
	}
	nextStart, hasMore, err := c.serverNextOffset(raw.Links.Next, start, len(raw.Results), raw.TotalCount)
	if err != nil {
		return ChildPagesPage{}, err
	}
	children := make([]ChildPage, 0, len(raw.Results))
	for _, it := range raw.Results {
		p := it.toPage()
		typ := it.Type
		if typ == "" {
			typ = "page"
		}
		children = append(children, ChildPage{
			ID:       p.ID,
			SpaceID:  p.SpaceID,
			Title:    p.Title,
			Status:   p.Status,
			Type:     typ,
			Position: p.Position,
		})
	}
	var next Cursor
	if hasMore {
		next.Start = nextStart
	}
	return ChildPagesPage{
		Children: children,
		IsLast:   !hasMore,
		Next:     next,
	}, nil
}

// Page reads a single Confluence page. ErrNotFound means it does not exist or
// the token cannot read it.
func (c *Client) Page(ctx context.Context, pageID string, includeBody bool) (Page, error) {
	seg, err := pathSegment(pageID)
	if err != nil {
		return Page{}, err
	}
	if c.kind == KindCloud {
		rel := "/api/v2/pages/" + seg
		if includeBody {
			rel += "?body-format=storage"
		}
		var raw rawCloudPage
		if _, err := c.doJSON(ctx, http.MethodGet, rel, nil, &raw); err != nil {
			return Page{}, err
		}
		return raw.toPage(), nil
	}
	expand := "ancestors,extensions.position,history,version"
	if includeBody {
		expand += ",body.storage"
	}
	var raw rawServerPage
	if _, err := c.doJSON(ctx, http.MethodGet, "/rest/api/content/"+seg+"?expand="+url.QueryEscape(expand), nil, &raw); err != nil {
		return Page{}, err
	}
	return raw.toPage(), nil
}

// PageLabelsPage reads one page of labels attached to pageID.
func (c *Client) PageLabelsPage(ctx context.Context, pageID string, req PageCursorRequest) (LabelsPage, error) {
	page, _, err := c.pageLabelsPageSized(ctx, pageID, req)
	return page, err
}

func (c *Client) pageLabelsPageSized(ctx context.Context, pageID string, req PageCursorRequest) (LabelsPage, int64, error) {
	seg, err := pathSegment(pageID)
	if err != nil {
		return LabelsPage{}, 0, err
	}
	limit := c.pageSize(req.PageSize)
	if c.kind == KindCloud {
		q := url.Values{
			"limit": {strconv.Itoa(limit)},
		}
		if req.Cursor.Token != "" {
			q.Set("cursor", req.Cursor.Token)
		}
		var raw struct {
			Results []Label `json:"results"`
			Links   struct {
				Next string `json:"next"`
			} `json:"_links"`
		}
		meta, err := c.doJSON(ctx, http.MethodGet, "/api/v2/pages/"+seg+"/labels?"+q.Encode(), nil, &raw)
		if err != nil {
			return LabelsPage{}, meta.Bytes, err
		}
		nextTok, err := c.extractCursor(meta.Header, raw.Links.Next)
		if err != nil {
			return LabelsPage{}, meta.Bytes, err
		}
		var next Cursor
		if nextTok != "" {
			next.Token = nextTok
		}
		return LabelsPage{
			Labels: raw.Results,
			IsLast: nextTok == "",
			Next:   next,
		}, meta.Bytes, nil
	}

	start := max(req.Cursor.Start, 0)
	q := url.Values{
		"limit": {strconv.Itoa(limit)},
		"start": {strconv.Itoa(start)},
	}
	var raw struct {
		Results    []Label `json:"results"`
		TotalCount int     `json:"totalCount"`
		Links      struct {
			Next string `json:"next"`
		} `json:"_links"`
	}
	meta, err := c.doJSON(ctx, http.MethodGet, "/rest/api/content/"+seg+"/label?"+q.Encode(), nil, &raw)
	if err != nil {
		return LabelsPage{}, meta.Bytes, err
	}
	nextStart, hasMore, err := c.serverNextOffset(raw.Links.Next, start, len(raw.Results), raw.TotalCount)
	if err != nil {
		return LabelsPage{}, meta.Bytes, err
	}
	var next Cursor
	if hasMore {
		next.Start = nextStart
	}
	return LabelsPage{
		Labels: raw.Results,
		IsLast: !hasMore,
		Next:   next,
	}, meta.Bytes, nil
}

// AllPageLabels collects all labels for pageID, deduplicated and bounded by
// MaxItems and MaxAnswerBytes.
func (c *Client) AllPageLabels(ctx context.Context, pageID string) ([]Label, error) {
	var out []Label
	seen := map[string]bool{}
	seenCursors := map[string]bool{}
	var totalBytes int64
	var cursor Cursor
	for {
		page, n, err := c.pageLabelsPageSized(ctx, pageID, PageCursorRequest{PageSize: DefaultPageSize, Cursor: cursor})
		if err != nil {
			return nil, err
		}
		totalBytes += n
		if totalBytes > c.reader.MaxAnswerBytes() {
			return nil, &Error{Kind: ErrTooLarge, Message: "label list exceeded size limit"}
		}
		for _, lb := range page.Labels {
			key := string(lb.ID)
			if key == "" {
				key = lb.Prefix + ":" + lb.Name
			}
			if seen[key] {
				continue
			}
			if len(out) >= c.reader.MaxItems() {
				return nil, &Error{Kind: ErrTooLarge, Message: "label list exceeded item limit"}
			}
			seen[key] = true
			out = append(out, lb)
		}
		if page.IsLast {
			return out, nil
		}
		if c.kind == KindCloud {
			if page.Next.Token == "" || seenCursors[page.Next.Token] {
				return nil, &Error{Kind: ErrBadResponse, Message: "pagination cursor did not advance"}
			}
			seenCursors[page.Next.Token] = true
		} else if page.Next.Start <= cursor.Start {
			return nil, &Error{Kind: ErrBadResponse, Message: "pagination offset did not advance"}
		}
		cursor = page.Next
	}
}

type rawCloudAttachment struct {
	ID           FlexID `json:"id"`
	Status       string `json:"status"`
	Title        string `json:"title"`
	CreatedAt    string `json:"createdAt"`
	PageID       FlexID `json:"pageId"`
	MediaType    string `json:"mediaType"`
	Comment      string `json:"comment"`
	FileID       string `json:"fileId"`
	FileSize     int64  `json:"fileSize"`
	WebUILink    string `json:"webuiLink"`
	DownloadLink string `json:"downloadLink"`
	Version      struct {
		CreatedAt string `json:"createdAt"`
		Message   string `json:"message"`
		Number    int    `json:"number"`
		MinorEdit bool   `json:"minorEdit"`
		AuthorID  string `json:"authorId"`
	} `json:"version"`
	Links struct {
		WebUI    string `json:"webui"`
		Download string `json:"download"`
	} `json:"_links"`
}

func (r rawCloudAttachment) toAttachment(fallbackPageID FlexID) Attachment {
	dl := r.DownloadLink
	if dl == "" {
		dl = r.Links.Download
	}
	web := r.WebUILink
	if web == "" {
		web = r.Links.WebUI
	}
	pageID := r.PageID
	if pageID == "" {
		pageID = fallbackPageID
	}
	return Attachment{
		ID:        r.ID,
		PageID:    pageID,
		Title:     r.Title,
		Status:    r.Status,
		MediaType: r.MediaType,
		Comment:   r.Comment,
		FileID:    r.FileID,
		Size:      r.FileSize,
		CreatedAt: r.CreatedAt,
		Version: PageVersion{
			Number:    r.Version.Number,
			CreatedAt: r.Version.CreatedAt,
			Message:   r.Version.Message,
			MinorEdit: r.Version.MinorEdit,
			AuthorID:  r.Version.AuthorID,
		},
		DownloadLink: dl,
		WebURL:       web,
	}
}

type rawServerAttachment struct {
	ID         FlexID `json:"id"`
	Status     string `json:"status"`
	Title      string `json:"title"`
	Extensions struct {
		MediaType string `json:"mediaType"`
		FileSize  int64  `json:"fileSize"`
		Comment   string `json:"comment"`
	} `json:"extensions"`
	Metadata struct {
		MediaType string `json:"mediaType"`
	} `json:"metadata"`
	History *struct {
		CreatedDate string `json:"createdDate"`
	} `json:"history"`
	Version *struct {
		By        *rawServerUser `json:"by"`
		When      string         `json:"when"`
		Message   string         `json:"message"`
		Number    int            `json:"number"`
		MinorEdit bool           `json:"minorEdit"`
	} `json:"version"`
	Links struct {
		WebUI    string `json:"webui"`
		Download string `json:"download"`
	} `json:"_links"`
}

func (r rawServerAttachment) toAttachment(pageID FlexID) Attachment {
	media := r.Extensions.MediaType
	if media == "" {
		media = r.Metadata.MediaType
	}
	att := Attachment{
		ID:           r.ID,
		PageID:       pageID,
		Title:        r.Title,
		Status:       r.Status,
		MediaType:    media,
		Comment:      r.Extensions.Comment,
		Size:         r.Extensions.FileSize,
		DownloadLink: r.Links.Download,
		WebURL:       r.Links.WebUI,
	}
	if r.History != nil {
		att.CreatedAt = r.History.CreatedDate
	}
	if r.Version != nil {
		att.Version = PageVersion{
			Number:    r.Version.Number,
			CreatedAt: r.Version.When,
			Message:   r.Version.Message,
			MinorEdit: r.Version.MinorEdit,
		}
		if r.Version.By != nil {
			u := r.Version.By.toUser()
			att.Version.Author = u
			if u.UserKey != "" {
				att.Version.AuthorID = u.UserKey
			} else if u.Username != "" {
				att.Version.AuthorID = u.Username
			} else {
				att.Version.AuthorID = u.AccountID
			}
		}
		if att.CreatedAt == "" {
			att.CreatedAt = r.Version.When
		}
	}
	return att
}

// PageAttachmentsPage reads one page of attachments belonging to pageID.
func (c *Client) PageAttachmentsPage(ctx context.Context, pageID string, req PageCursorRequest) (AttachmentsPage, error) {
	page, _, err := c.pageAttachmentsPageSized(ctx, pageID, req)
	return page, err
}

func (c *Client) pageAttachmentsPageSized(ctx context.Context, pageID string, req PageCursorRequest) (AttachmentsPage, int64, error) {
	seg, err := pathSegment(pageID)
	if err != nil {
		return AttachmentsPage{}, 0, err
	}
	limit := c.pageSize(req.PageSize)
	if c.kind == KindCloud {
		q := url.Values{
			"limit":  {strconv.Itoa(limit)},
			"status": {"current"},
		}
		if req.Cursor.Token != "" {
			q.Set("cursor", req.Cursor.Token)
		}
		var raw struct {
			Results []rawCloudAttachment `json:"results"`
			Links   struct {
				Next string `json:"next"`
			} `json:"_links"`
		}
		meta, err := c.doJSON(ctx, http.MethodGet, "/api/v2/pages/"+seg+"/attachments?"+q.Encode(), nil, &raw)
		if err != nil {
			return AttachmentsPage{}, meta.Bytes, err
		}
		atts := make([]Attachment, 0, len(raw.Results))
		for _, it := range raw.Results {
			atts = append(atts, it.toAttachment(FlexID(pageID)))
		}
		nextTok, err := c.extractCursor(meta.Header, raw.Links.Next)
		if err != nil {
			return AttachmentsPage{}, meta.Bytes, err
		}
		var next Cursor
		if nextTok != "" {
			next.Token = nextTok
		}
		return AttachmentsPage{
			Attachments: atts,
			IsLast:      nextTok == "",
			Next:        next,
		}, meta.Bytes, nil
	}

	start := max(req.Cursor.Start, 0)
	q := url.Values{
		"limit":  {strconv.Itoa(limit)},
		"start":  {strconv.Itoa(start)},
		"expand": {"version,history"},
	}
	var raw struct {
		Results    []rawServerAttachment `json:"results"`
		TotalCount int                   `json:"totalCount"`
		Links      struct {
			Next string `json:"next"`
		} `json:"_links"`
	}
	meta, err := c.doJSON(ctx, http.MethodGet, "/rest/api/content/"+seg+"/child/attachment?"+q.Encode(), nil, &raw)
	if err != nil {
		return AttachmentsPage{}, meta.Bytes, err
	}
	nextStart, hasMore, err := c.serverNextOffset(raw.Links.Next, start, len(raw.Results), raw.TotalCount)
	if err != nil {
		return AttachmentsPage{}, meta.Bytes, err
	}
	atts := make([]Attachment, 0, len(raw.Results))
	for _, it := range raw.Results {
		atts = append(atts, it.toAttachment(FlexID(pageID)))
	}
	var next Cursor
	if hasMore {
		next.Start = nextStart
	}
	return AttachmentsPage{
		Attachments: atts,
		IsLast:      !hasMore,
		Next:        next,
	}, meta.Bytes, nil
}

// AllPageAttachments collects all attachments for pageID, deduplicated and
// bounded by MaxItems and MaxAnswerBytes.
func (c *Client) AllPageAttachments(ctx context.Context, pageID string) ([]Attachment, error) {
	var out []Attachment
	seen := map[string]bool{}
	seenCursors := map[string]bool{}
	var totalBytes int64
	var cursor Cursor
	for {
		page, n, err := c.pageAttachmentsPageSized(ctx, pageID, PageCursorRequest{PageSize: DefaultPageSize, Cursor: cursor})
		if err != nil {
			return nil, err
		}
		totalBytes += n
		if totalBytes > c.reader.MaxAnswerBytes() {
			return nil, &Error{Kind: ErrTooLarge, Message: "attachment list exceeded size limit"}
		}
		for _, att := range page.Attachments {
			key := string(att.ID)
			if key == "" {
				key = att.Title
			}
			if seen[key] {
				continue
			}
			if len(out) >= c.reader.MaxItems() {
				return nil, &Error{Kind: ErrTooLarge, Message: "attachment list exceeded item limit"}
			}
			seen[key] = true
			out = append(out, att)
		}
		if page.IsLast {
			return out, nil
		}
		if c.kind == KindCloud {
			if page.Next.Token == "" || seenCursors[page.Next.Token] {
				return nil, &Error{Kind: ErrBadResponse, Message: "pagination cursor did not advance"}
			}
			seenCursors[page.Next.Token] = true
		} else if page.Next.Start <= cursor.Start {
			return nil, &Error{Kind: ErrBadResponse, Message: "pagination offset did not advance"}
		}
		cursor = page.Next
	}
}

func (c *Client) resolveDownloadURL(att Attachment) (string, error) {
	raw := strings.TrimSpace(att.DownloadLink)
	if raw == "" {
		if c.kind == KindCloud && att.PageID != "" && att.ID != "" {
			pseg, err := pathSegment(string(att.PageID))
			if err != nil {
				return "", err
			}
			aseg, err := pathSegment(string(att.ID))
			if err != nil {
				return "", err
			}
			return c.reader.BaseURL() + "/rest/api/content/" + pseg + "/child/attachment/" + aseg + "/download", nil
		}
		return "", &Error{Kind: ErrBadResponse, Message: "attachment has no download address"}
	}
	if outbound.HasControl(raw) {
		return "", &Error{Kind: ErrBadResponse, Message: "attachment has invalid download address"}
	}
	if strings.HasPrefix(raw, "//") || strings.Contains(raw, "://") {
		if _, ok := c.reader.SameOriginAndPrefix(raw); !ok {
			return "", blockedErr()
		}
		return raw, nil
	}
	if !strings.HasPrefix(raw, "/") {
		return "", &Error{Kind: ErrBadResponse, Message: "attachment has invalid download address"}
	}
	var target string
	basePath := c.reader.BasePath()
	switch {
	case basePath != "" && strings.HasPrefix(raw, basePath+"/"):
		target = c.reader.Origin() + raw
	case c.kind == KindCloud && strings.HasPrefix(raw, "/wiki/"):
		sitePrefix := strings.TrimSuffix(basePath, "/wiki")
		target = c.reader.Origin() + sitePrefix + raw
	default:
		target = c.reader.BaseURL() + raw
	}
	if _, ok := c.reader.SameOriginAndPrefix(target); !ok {
		return "", blockedErr()
	}
	return target, nil
}

// DownloadAttachment streams att into dst up to maxBytes (no limit if maxBytes <= 0).
// Oversized attachments are rejected upfront when att.Size > maxBytes and while
// streaming if the server sends more bytes. Download URLs must stay on the
// configured origin and base path prefix. On Confluence Cloud only, one https
// redirect to a public non-metadata address is followed without credentials,
// cookies, or Referer; self-hosted Confluence refuses every redirect.
func (c *Client) DownloadAttachment(ctx context.Context, att Attachment, maxBytes int64, dst io.Writer) (int64, error) {
	if maxBytes > 0 && att.Size > maxBytes {
		return 0, &Error{Kind: ErrTooLarge, Message: "attachment exceeded size limit"}
	}
	target, err := c.resolveDownloadURL(att)
	if err != nil {
		return 0, err
	}
	var n int64
	if c.kind == KindCloud {
		n, err = c.reader.DownloadWithOneRedirect(ctx, target, maxBytes, dst)
	} else {
		n, err = c.reader.Download(ctx, target, maxBytes, dst)
	}
	return n, mapErr(err)
}

func (c *Client) cloudRestrictionState(ctx context.Context, pluralType, id string) (RestrictionInfo, error) {
	seg, err := pathSegment(id)
	if err != nil {
		return RestrictionInfo{}, err
	}
	var raw struct {
		State string `json:"state"`
	}
	if _, err := c.doJSON(ctx, http.MethodGet, "/api/v2/"+pluralType+"/"+seg+"/restriction-state", nil, &raw); err != nil {
		return RestrictionInfo{}, err
	}
	switch RestrictionState(strings.ToUpper(strings.TrimSpace(raw.State))) {
	case RestrictionOpen:
		return RestrictionInfo{State: RestrictionOpen, Known: true}, nil
	case RestrictionEdit:
		return RestrictionInfo{State: RestrictionEdit, Known: true}, nil
	case RestrictionView:
		return RestrictionInfo{State: RestrictionView, SourceID: FlexID(id), Known: true}, nil
	default:
		return RestrictionInfo{}, &Error{Kind: ErrBadResponse, Message: "unexpected restriction state from Confluence"}
	}
}

type rawServerRestrictionPrincipalSet struct {
	Size      *int              `json:"size"`
	TotalSize *int              `json:"totalSize"`
	Results   []json.RawMessage `json:"results"`
}

func (s *rawServerRestrictionPrincipalSet) nonEmpty() bool {
	if s == nil {
		return false
	}
	return (s.Size != nil && *s.Size > 0) || (s.TotalSize != nil && *s.TotalSize > 0) || len(s.Results) > 0
}

func (s *rawServerRestrictionPrincipalSet) validEmpty() bool {
	if s == nil || s.Results == nil || len(s.Results) != 0 {
		return false
	}
	if s.Size != nil && *s.Size != 0 {
		return false
	}
	if s.TotalSize != nil && *s.TotalSize != 0 {
		return false
	}
	return true
}

type rawServerRestrictionSet struct {
	User  *rawServerRestrictionPrincipalSet `json:"user"`
	Group *rawServerRestrictionPrincipalSet `json:"group"`
	Read  *rawServerOperationRestriction    `json:"read"`
}

type rawServerOperationRestriction struct {
	Operation    string                   `json:"operation"`
	Restrictions *rawServerRestrictionSet `json:"restrictions"`
	Content      *struct {
		ID FlexID `json:"id"`
	} `json:"content"`
}

func checkServerReadEntry(pageID string, entry rawServerOperationRestriction) (RestrictionInfo, bool, error) {
	if entry.Restrictions == nil {
		return RestrictionInfo{}, false, &Error{Kind: ErrBadResponse, Message: "restriction response is missing user and group sets"}
	}
	if entry.Restrictions.User.nonEmpty() || entry.Restrictions.Group.nonEmpty() {
		info := RestrictionInfo{State: RestrictionView, SourceID: FlexID(pageID), Known: true}
		if entry.Content != nil && entry.Content.ID != "" {
			info.SourceID = entry.Content.ID
			if string(entry.Content.ID) != pageID {
				info.Inherited = true
			}
		}
		return info, true, nil
	}
	if entry.Restrictions.User.validEmpty() && entry.Restrictions.Group.validEmpty() {
		return RestrictionInfo{State: RestrictionOpen, Known: true}, false, nil
	}
	return RestrictionInfo{}, false, &Error{Kind: ErrBadResponse, Message: "restriction response is missing expanded user or group sets"}
}

func parseServerReadRestriction(pageID string, data json.RawMessage) (RestrictionInfo, error) {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" || trimmed[0] != '{' {
		return RestrictionInfo{}, &Error{Kind: ErrBadResponse, Message: "restriction response could not be read"}
	}
	var raw struct {
		Operation    string                          `json:"operation"`
		Restrictions *rawServerRestrictionSet        `json:"restrictions"`
		Results      []rawServerOperationRestriction `json:"results"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return RestrictionInfo{}, &Error{Kind: ErrBadResponse, Message: "restriction response could not be read"}
	}
	// Shape 1: results array (documented empty list or explicit read entries).
	if raw.Results != nil {
		if len(raw.Results) == 0 {
			return RestrictionInfo{State: RestrictionOpen, Known: true}, nil
		}
		sawValidEmptyRead := false
		for _, r := range raw.Results {
			switch {
			case strings.EqualFold(r.Operation, "read"):
				info, restricted, err := checkServerReadEntry(pageID, r)
				if err != nil {
					return RestrictionInfo{}, err
				}
				if restricted {
					return info, nil
				}
				sawValidEmptyRead = true
			case strings.EqualFold(r.Operation, "update"):
				continue
			default:
				return RestrictionInfo{}, &Error{Kind: ErrBadResponse, Message: "unexpected operation in restriction response"}
			}
		}
		if sawValidEmptyRead {
			return RestrictionInfo{State: RestrictionOpen, Known: true}, nil
		}
		return RestrictionInfo{}, &Error{Kind: ErrBadResponse, Message: "restriction response has no read entry"}
	}
	// Shape 2: wrapped map {"restrictions": {"read": {...}}}.
	if raw.Restrictions != nil && raw.Restrictions.Read != nil {
		op := raw.Restrictions.Read.Operation
		if op != "" && !strings.EqualFold(op, "read") {
			return RestrictionInfo{}, &Error{Kind: ErrBadResponse, Message: "unexpected operation in restriction response"}
		}
		info, _, err := checkServerReadEntry(pageID, *raw.Restrictions.Read)
		return info, err
	}
	// Shape 3: flat operation restriction {"operation": "read", "restrictions": {"user": ..., "group": ...}}.
	if strings.EqualFold(raw.Operation, "read") {
		info, _, err := checkServerReadEntry(pageID, rawServerOperationRestriction{
			Operation:    raw.Operation,
			Restrictions: raw.Restrictions,
		})
		return info, err
	}
	return RestrictionInfo{}, &Error{Kind: ErrBadResponse, Message: "unrecognized restriction response"}
}

// PageRestriction reports the view restriction state of pageID.
// On Cloud it checks direct restrictions via /api/v2/pages/{id}/restriction-state
// (inherited restrictions are propagated by PageTree). On self-hosted Confluence
// it calls relevantViewRestrictions first (direct and inherited) and falls back
// to byOperation/read when relevantViewRestrictions returns 404/410.
func (c *Client) PageRestriction(ctx context.Context, pageID string) (RestrictionInfo, error) {
	info, _, err := c.pageRestrictionWithFallback(ctx, pageID)
	return info, err
}

func (c *Client) pageRestrictionWithFallback(ctx context.Context, pageID string) (RestrictionInfo, bool, error) {
	if c.kind == KindCloud {
		info, err := c.cloudRestrictionState(ctx, "pages", pageID)
		return info, false, err
	}
	seg, err := pathSegment(pageID)
	if err != nil {
		return RestrictionInfo{}, false, err
	}
	usedFallback := false
	var body json.RawMessage
	_, err = c.doJSON(ctx, http.MethodGet, "/rest/api/content/"+seg+"/restriction/relevantViewRestrictions", nil, &body)
	if err != nil {
		if KindOf(err) != ErrNotFound {
			return RestrictionInfo{}, false, err
		}
		usedFallback = true
		body = nil
		if _, err := c.doJSON(ctx, http.MethodGet, "/rest/api/content/"+seg+"/restriction/byOperation/read", nil, &body); err != nil {
			return RestrictionInfo{}, true, err
		}
	}
	info, err := parseServerReadRestriction(pageID, body)
	return info, usedFallback, err
}

func normalizeCloudNodeKind(raw string) (kind, plural string, ok bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "page":
		return "page", "pages", true
	case "folder":
		return "folder", "folders", true
	case "whiteboard":
		return "whiteboard", "whiteboards", true
	case "database":
		return "database", "databases", true
	case "embed":
		return "embed", "embeds", true
	default:
		return "", "", false
	}
}

func nodeKey(kind string, id FlexID) string {
	return kind + ":" + string(id)
}

// UsersBulk resolves Atlassian Cloud account IDs to user profiles via
// POST /api/v2/users-bulk in batches of MaxUserBulk. Only available on Cloud.
func (c *Client) UsersBulk(ctx context.Context, accountIDs []string) (map[string]User, error) {
	if c.kind != KindCloud {
		return nil, &Error{Kind: ErrBadResponse, Message: "bulk user lookup is only available on Confluence Cloud"}
	}
	seen := map[string]bool{}
	unique := make([]string, 0, len(accountIDs))
	for _, id := range accountIDs {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		unique = append(unique, id)
	}
	out := make(map[string]User, len(unique))
	if len(unique) == 0 {
		return out, nil
	}
	var totalBytes int64
	for start := 0; start < len(unique); start += MaxUserBulk {
		end := min(start+MaxUserBulk, len(unique))
		batch := unique[start:end]
		var cursor string
		seenCursors := map[string]bool{}
		for {
			rel := "/api/v2/users-bulk"
			if cursor != "" {
				rel += "?cursor=" + url.QueryEscape(cursor)
			}
			var raw struct {
				Results []User `json:"results"`
				Links   struct {
					Next string `json:"next"`
				} `json:"_links"`
			}
			meta, err := c.doJSON(ctx, http.MethodPost, rel, map[string]any{"accountIds": batch}, &raw)
			if err != nil {
				return nil, err
			}
			totalBytes += meta.Bytes
			if totalBytes > c.reader.MaxAnswerBytes() {
				return nil, &Error{Kind: ErrTooLarge, Message: "user list exceeded size limit"}
			}
			for _, u := range raw.Results {
				if u.AccountID == "" {
					continue
				}
				if _, exists := out[u.AccountID]; !exists && len(out) >= c.reader.MaxItems() {
					return nil, &Error{Kind: ErrTooLarge, Message: "user list exceeded item limit"}
				}
				out[u.AccountID] = u
			}
			nextTok, err := c.extractCursor(meta.Header, raw.Links.Next)
			if err != nil {
				return nil, err
			}
			if nextTok == "" {
				break
			}
			if seenCursors[nextTok] {
				return nil, &Error{Kind: ErrBadResponse, Message: "pagination cursor did not advance"}
			}
			seenCursors[nextTok] = true
			cursor = nextTok
		}
	}
	return out, nil
}

type rawCloudContainer struct {
	ID         FlexID          `json:"id"`
	Type       string          `json:"type"`
	Status     string          `json:"status"`
	Title      string          `json:"title"`
	SpaceID    FlexID          `json:"spaceId"`
	ParentID   FlexID          `json:"parentId"`
	ParentType string          `json:"parentType"`
	Position   FlexOptionalInt `json:"position"`
	AuthorID   string          `json:"authorId"`
	OwnerID    string          `json:"ownerId"`
	CreatedAt  string          `json:"createdAt"`
	Version    struct {
		CreatedAt string `json:"createdAt"`
		Message   string `json:"message"`
		Number    int    `json:"number"`
		MinorEdit bool   `json:"minorEdit"`
		AuthorID  string `json:"authorId"`
	} `json:"version"`
}

func (r rawCloudContainer) toPage(fallbackID FlexID, fallbackType string) Page {
	id := r.ID
	if id == "" {
		id = fallbackID
	}
	return Page{
		ID:         id,
		SpaceID:    r.SpaceID,
		Title:      r.Title,
		Status:     r.Status,
		ParentID:   r.ParentID,
		ParentType: r.ParentType,
		Position:   r.Position.Ptr(),
		AuthorID:   r.AuthorID,
		OwnerID:    r.OwnerID,
		CreatedAt:  r.CreatedAt,
		Version: PageVersion{
			Number:    r.Version.Number,
			CreatedAt: r.Version.CreatedAt,
			Message:   r.Version.Message,
			MinorEdit: r.Version.MinorEdit,
			AuthorID:  r.Version.AuthorID,
		},
		Subtype: fallbackType,
	}
}

type restrictionOutcome struct {
	state    RestrictionState
	sourceID FlexID
	srcType  string
	skip     SkippedReason
	detail   string
}

type cloudTreeState struct {
	nodesMeta   map[string]Page
	containers  map[string]Page
	outcomes    map[string]restrictionOutcome
	directKnown map[string]bool
	active      map[string]bool
}

func (c *Client) resolveCloudNode(ctx context.Context, st *cloudTreeState, rawKind string, id FlexID, depth int) (restrictionOutcome, error) {
	if depth > MaxTreeDepth {
		return restrictionOutcome{skip: SkipRestrictionUnknown, detail: "parent chain exceeded depth limit"}, nil
	}
	kind, plural, ok := normalizeCloudNodeKind(rawKind)
	if !ok {
		return restrictionOutcome{skip: SkipRestrictionUnknown, detail: "unknown parent type " + strings.TrimSpace(rawKind)}, nil
	}
	if id == "" {
		return restrictionOutcome{skip: SkipRestrictionUnknown, detail: "missing parent identifier"}, nil
	}
	key := nodeKey(kind, id)
	if cached, found := st.outcomes[key]; found {
		return cached, nil
	}
	if st.active[key] {
		return restrictionOutcome{skip: SkipRestrictionUnknown, detail: "parent chain cycle detected"}, nil
	}
	st.active[key] = true
	defer delete(st.active, key)

	meta, haveMeta := st.nodesMeta[key]
	if !haveMeta {
		if kind == "page" {
			pg, err := c.Page(ctx, string(id), false)
			if err != nil {
				if KindOf(err) == ErrNotFound {
					res := restrictionOutcome{
						skip:   SkipRestrictionUnknown,
						detail: "could not read parent page " + string(id),
					}
					st.outcomes[key] = res
					return res, nil
				}
				return restrictionOutcome{}, err
			}
			meta = pg
			st.nodesMeta[key] = meta
		} else {
			seg, err := pathSegment(string(id))
			if err != nil {
				return restrictionOutcome{}, err
			}
			var raw rawCloudContainer
			if _, err := c.doJSON(ctx, http.MethodGet, "/api/v2/"+plural+"/"+seg, nil, &raw); err != nil {
				if KindOf(err) == ErrNotFound {
					res := restrictionOutcome{
						skip:   SkipRestrictionUnknown,
						detail: "could not read parent " + kind + " " + string(id),
					}
					st.outcomes[key] = res
					return res, nil
				}
				return restrictionOutcome{}, err
			}
			meta = raw.toPage(id, kind)
			st.nodesMeta[key] = meta
			st.containers[key] = meta
		}
	}

	info, err := c.cloudRestrictionState(ctx, plural, string(id))
	if err != nil {
		if KindOf(err) == ErrNotFound {
			res := restrictionOutcome{
				skip:   SkipRestrictionUnknown,
				detail: "could not verify view restrictions on " + kind + " " + string(id),
			}
			st.outcomes[key] = res
			return res, nil
		}
		return restrictionOutcome{}, err
	}
	st.directKnown[key] = info.Known
	if info.State == RestrictionView {
		res := restrictionOutcome{
			state:    RestrictionView,
			sourceID: id,
			srcType:  kind,
			skip:     SkipViewRestricted,
			detail:   kind + " has view restrictions",
		}
		st.outcomes[key] = res
		return res, nil
	}

	if meta.ParentID != "" {
		parentKind, _, ok := normalizeCloudNodeKind(meta.ParentType)
		if !ok {
			res := restrictionOutcome{
				skip:   SkipRestrictionUnknown,
				detail: "unknown parent type for " + kind + " " + string(id),
			}
			st.outcomes[key] = res
			return res, nil
		}
		parentOut, err := c.resolveCloudNode(ctx, st, parentKind, meta.ParentID, depth+1)
		if err != nil {
			return restrictionOutcome{}, err
		}
		if parentOut.skip != "" {
			res := parentOut
			if res.skip == SkipViewRestricted && res.sourceID != "" {
				res.detail = "inherited view restriction from " + res.srcType + " " + string(res.sourceID)
			}
			st.outcomes[key] = res
			return res, nil
		}
	}

	res := restrictionOutcome{state: info.State}
	st.outcomes[key] = res
	return res, nil
}

// PageTree reads metadata for all pages in space page by page, checks view
// restrictions (walking the full ancestor chain through pages and Cloud
// non-page containers), excludes restricted or unverifiable items into Skipped,
// and returns the ordered tree in Roots (including Cloud container nodes) and
// the ordered readable pages in Pages. Read page bodies page by page via
// ListPagesPage or Page.
func (c *Client) PageTree(ctx context.Context, space Space, opts PageTreeOptions) (PageTree, error) {
	status := strings.TrimSpace(opts.Status)
	if status == "" {
		status = "current"
	}
	pageSize := c.pageSize(opts.PageSize)

	var all []Page
	seenIDs := map[FlexID]bool{}
	seenCursors := map[string]bool{}
	var cursor Cursor
	for {
		pg, err := c.ListPagesPage(ctx, PageListRequest{
			SpaceID:     space.ID,
			SpaceKey:    space.Key,
			Status:      status,
			IncludeBody: false,
			PageSize:    pageSize,
			Cursor:      cursor,
		})
		if err != nil {
			return PageTree{}, err
		}
		if pg.HalvedTo > 0 {
			pageSize = pg.HalvedTo
		}
		for _, p := range pg.Pages {
			if p.ID != "" && seenIDs[p.ID] {
				continue
			}
			if len(all) >= c.maxPages {
				return PageTree{}, &Error{Kind: ErrTooLarge, Message: "space page count exceeded limit"}
			}
			if p.ID != "" {
				seenIDs[p.ID] = true
			}
			all = append(all, p)
		}
		if pg.IsLast {
			break
		}
		if c.kind == KindCloud {
			if pg.Next.Token == "" || seenCursors[pg.Next.Token] {
				return PageTree{}, &Error{Kind: ErrBadResponse, Message: "pagination cursor did not advance"}
			}
			seenCursors[pg.Next.Token] = true
		} else if pg.Next.Start <= cursor.Start {
			return PageTree{}, &Error{Kind: ErrBadResponse, Message: "pagination offset did not advance"}
		}
		cursor = pg.Next
	}

	if c.kind == KindCloud {
		return c.buildCloudPageTree(ctx, space, all)
	}
	return c.buildServerPageTree(ctx, space, all)
}

func (c *Client) buildCloudPageTree(ctx context.Context, space Space, all []Page) (PageTree, error) {
	st := &cloudTreeState{
		nodesMeta:   make(map[string]Page, len(all)),
		containers:  map[string]Page{},
		outcomes:    make(map[string]restrictionOutcome, len(all)),
		directKnown: make(map[string]bool, len(all)),
		active:      map[string]bool{},
	}
	for i := range all {
		if all[i].ID != "" {
			st.nodesMeta[nodeKey("page", all[i].ID)] = all[i]
		}
	}

	var skipped []SkippedItem
	nodes := make(map[string]*PageNode, len(all))
	for i := range all {
		p := all[i]
		if p.ID == "" {
			continue
		}
		key := nodeKey("page", p.ID)
		out, err := c.resolveCloudNode(ctx, st, "page", p.ID, 0)
		if err != nil {
			return PageTree{}, err
		}
		p.RestrictionsKnown = st.directKnown[key]
		if out.skip != "" {
			if out.skip == SkipViewRestricted {
				p.ViewRestricted = true
			}
			detail := out.detail
			if out.skip == SkipViewRestricted && out.sourceID == p.ID && out.srcType == "page" {
				detail = "page has view restrictions"
			}
			skipped = append(skipped, SkippedItem{
				Kind:     "page",
				ID:       p.ID,
				Title:    p.Title,
				ParentID: p.ParentID,
				Reason:   out.skip,
				Detail:   detail,
			})
			continue
		}
		nodes[key] = &PageNode{Kind: "page", Page: p}
	}

	// Include Cloud non-page containers in deterministic order so child pages
	// keep their place and restricted containers are named in Skipped.
	containerKeys := make([]string, 0, len(st.containers))
	for k := range st.containers {
		containerKeys = append(containerKeys, k)
	}
	slices.Sort(containerKeys)
	for _, key := range containerKeys {
		ct := st.containers[key]
		kind := ct.Subtype
		ct.Subtype = ""
		ct.RestrictionsKnown = st.directKnown[key]
		out := st.outcomes[key]
		if out.skip != "" {
			if out.skip == SkipViewRestricted {
				ct.ViewRestricted = true
			}
			skipped = append(skipped, SkippedItem{
				Kind:     kind,
				ID:       ct.ID,
				Title:    ct.Title,
				ParentID: ct.ParentID,
				Reason:   out.skip,
				Detail:   out.detail,
			})
			continue
		}
		nodes[key] = &PageNode{Kind: kind, Page: ct}
	}

	// Link all readable nodes (pages and containers) into the ordered tree.
	orderedKeys := make([]string, 0, len(nodes))
	for i := range all {
		if all[i].ID == "" {
			continue
		}
		k := nodeKey("page", all[i].ID)
		if nodes[k] != nil {
			orderedKeys = append(orderedKeys, k)
		}
	}
	for _, k := range containerKeys {
		if nodes[k] != nil {
			orderedKeys = append(orderedKeys, k)
		}
	}

	var roots []*PageNode
	for _, k := range orderedKeys {
		node := nodes[k]
		parentKind, _, ok := normalizeCloudNodeKind(node.Page.ParentType)
		if !ok || node.Page.ParentID == "" {
			roots = append(roots, node)
			continue
		}
		parentKey := nodeKey(parentKind, node.Page.ParentID)
		parent := nodes[parentKey]
		if parent == nil || parent == node || hasAncestorNode(nodes, parent, k) {
			roots = append(roots, node)
			continue
		}
		parent.Children = append(parent.Children, node)
	}

	sortNodes(roots)
	flat := make([]Page, 0, len(all))
	flattenNodes(roots, &flat)

	return PageTree{
		Space:                space,
		Roots:                roots,
		Pages:                flat,
		Skipped:              skipped,
		OlderVersionsSkipped: true,
	}, nil
}

func (c *Client) buildServerPageTree(ctx context.Context, space Space, all []Page) (PageTree, error) {
	byID := make(map[FlexID]*Page, len(all))
	for i := range all {
		byID[all[i].ID] = &all[i]
	}

	directSkip := make(map[FlexID]SkippedItem)
	ancestorCache := make(map[FlexID]restrictionOutcome)
	for i := range all {
		p := &all[i]
		if p.ID == "" {
			continue
		}
		info, usedFallback, err := c.pageRestrictionWithFallback(ctx, string(p.ID))
		if err != nil {
			if KindOf(err) == ErrNotFound {
				directSkip[p.ID] = SkippedItem{
					Kind:     "page",
					ID:       p.ID,
					Title:    p.Title,
					ParentID: p.ParentID,
					Reason:   SkipRestrictionUnknown,
					Detail:   "could not verify view restrictions for this page",
				}
				continue
			}
			return PageTree{}, err
		}
		p.RestrictionsKnown = info.Known
		if info.State == RestrictionView {
			p.ViewRestricted = true
			detail := "page has view restrictions"
			if info.Inherited && info.SourceID != "" {
				detail = "inherited view restriction from " + string(info.SourceID)
			}
			directSkip[p.ID] = SkippedItem{
				Kind:     "page",
				ID:       p.ID,
				Title:    p.Title,
				ParentID: p.ParentID,
				Reason:   SkipViewRestricted,
				Detail:   detail,
			}
			continue
		}
		// In fallback mode (byOperation/read), check ancestors missing from the list fail-closed.
		if usedFallback {
			for _, aid := range p.AncestorIDs {
				if aid == "" || byID[aid] != nil {
					continue
				}
				out, ok := ancestorCache[aid]
				if !ok {
					ainfo, err := c.PageRestriction(ctx, string(aid))
					if err != nil {
						if KindOf(err) == ErrNotFound {
							out = restrictionOutcome{
								skip:   SkipRestrictionUnknown,
								detail: "could not verify view restrictions on ancestor " + string(aid),
							}
						} else {
							return PageTree{}, err
						}
					} else if ainfo.State == RestrictionView {
						out = restrictionOutcome{
							state:    RestrictionView,
							sourceID: aid,
							skip:     SkipViewRestricted,
							detail:   "inherited view restriction from " + string(aid),
						}
					} else {
						out = restrictionOutcome{state: ainfo.State}
					}
					ancestorCache[aid] = out
				}
				if out.skip != "" {
					if out.skip == SkipViewRestricted {
						p.ViewRestricted = true
					}
					directSkip[p.ID] = SkippedItem{
						Kind:     "page",
						ID:       p.ID,
						Title:    p.Title,
						ParentID: p.ParentID,
						Reason:   out.skip,
						Detail:   out.detail,
					}
					break
				}
			}
		}
	}

	// Propagate direct skips (view restrictions or unverifiable restrictions) to all descendants.
	finalSkip := make(map[FlexID]SkippedItem, len(directSkip))
	for id, item := range directSkip {
		finalSkip[id] = item
	}
	resolveInherited := func(p *Page) {
		if _, already := finalSkip[p.ID]; already {
			return
		}
		seen := map[FlexID]bool{p.ID: true}
		cur := p.ParentID
		for cur != "" && !seen[cur] {
			seen[cur] = true
			if sk, bad := finalSkip[cur]; bad {
				reason := sk.Reason
				detail := "inherited restriction check failure from " + string(cur)
				if reason == SkipViewRestricted {
					p.ViewRestricted = true
					detail = "inherited view restriction from " + string(cur)
				}
				finalSkip[p.ID] = SkippedItem{
					Kind:     "page",
					ID:       p.ID,
					Title:    p.Title,
					ParentID: p.ParentID,
					Reason:   reason,
					Detail:   detail,
				}
				return
			}
			parentPage := byID[cur]
			if parentPage == nil {
				break
			}
			cur = parentPage.ParentID
		}
		for _, aid := range p.AncestorIDs {
			if sk, bad := finalSkip[aid]; bad {
				reason := sk.Reason
				detail := "inherited restriction check failure from " + string(aid)
				if reason == SkipViewRestricted {
					p.ViewRestricted = true
					detail = "inherited view restriction from " + string(aid)
				}
				finalSkip[p.ID] = SkippedItem{
					Kind:     "page",
					ID:       p.ID,
					Title:    p.Title,
					ParentID: p.ParentID,
					Reason:   reason,
					Detail:   detail,
				}
				return
			}
		}
	}
	for i := range all {
		resolveInherited(&all[i])
	}

	var skipped []SkippedItem
	nodes := make(map[string]*PageNode, len(all))
	for i := range all {
		p := all[i]
		if sk, excluded := finalSkip[p.ID]; excluded {
			skipped = append(skipped, sk)
			continue
		}
		nodes[nodeKey("page", p.ID)] = &PageNode{Kind: "page", Page: p}
	}

	var roots []*PageNode
	for i := range all {
		p := all[i]
		k := nodeKey("page", p.ID)
		node := nodes[k]
		if node == nil {
			continue
		}
		if p.ParentID == "" {
			roots = append(roots, node)
			continue
		}
		parent := nodes[nodeKey("page", p.ParentID)]
		if parent == nil || parent == node || hasAncestorNode(nodes, parent, k) {
			roots = append(roots, node)
			continue
		}
		parent.Children = append(parent.Children, node)
	}

	sortNodes(roots)
	flat := make([]Page, 0, len(nodes))
	flattenNodes(roots, &flat)

	return PageTree{
		Space:                space,
		Roots:                roots,
		Pages:                flat,
		Skipped:              skipped,
		OlderVersionsSkipped: true,
	}, nil
}

func hasAncestorNode(nodes map[string]*PageNode, start *PageNode, targetKey string) bool {
	seen := map[string]bool{}
	cur := start
	for cur != nil {
		k := nodeKey(cur.Kind, cur.Page.ID)
		if k == targetKey {
			return true
		}
		if seen[k] {
			return false
		}
		seen[k] = true
		if cur.Page.ParentID == "" {
			return false
		}
		parentKind, _, ok := normalizeCloudNodeKind(cur.Page.ParentType)
		if !ok {
			return false
		}
		cur = nodes[nodeKey(parentKind, cur.Page.ParentID)]
	}
	return false
}

func sortNodes(nodes []*PageNode) {
	slices.SortFunc(nodes, func(a, b *PageNode) int {
		pa, pb := a.Page.Position, b.Page.Position
		if (pa != nil) != (pb != nil) {
			if pa != nil {
				return -1
			}
			return 1
		}
		if pa != nil && *pa != *pb {
			if *pa < *pb {
				return -1
			}
			return 1
		}
		if c := strings.Compare(strings.ToLower(a.Page.Title), strings.ToLower(b.Page.Title)); c != 0 {
			return c
		}
		if c := strings.Compare(a.Page.Title, b.Page.Title); c != 0 {
			return c
		}
		if c := strings.Compare(a.Kind, b.Kind); c != 0 {
			return c
		}
		return strings.Compare(string(a.Page.ID), string(b.Page.ID))
	})
	for _, n := range nodes {
		if len(n.Children) > 0 {
			sortNodes(n.Children)
		}
	}
}

func flattenNodes(nodes []*PageNode, out *[]Page) {
	for _, n := range nodes {
		if n.Kind == "" || n.Kind == "page" {
			*out = append(*out, n.Page)
		}
		if len(n.Children) > 0 {
			flattenNodes(n.Children, out)
		}
	}
}
