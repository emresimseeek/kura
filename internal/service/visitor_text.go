package service

import (
	"context"
	"html"
	"maps"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/emresimseeek/kura/internal/refs"
	"github.com/emresimseeek/kura/internal/store"
)

const (
	visitorSignInURL          = "/sign-in"
	visitorPlaceholderGeneric = "Sign in to view"
	visitorPlaceholderIssue   = "Sign in to view issue"
	visitorPlaceholderPage    = "Sign in to view page"
	visitorPlaceholderFile    = "Sign in to view file"
	visitorMaxLabelDepth      = 4
)

func visitorLink(text string) string {
	return "[" + text + "](" + visitorSignInURL + ")"
}

// visitorResolver controls which internal links are visible to an unauthenticated
// visitor. Public wiki supplies publicSpaceID and fileURL; public release notes
// leave them empty/nil so no wiki page or file is exposed.
type visitorResolver struct {
	workspaceID   string
	publicSpaceID string
	pageURL       func(id, fragment string) (string, bool)
	fileURL       func(id string) (string, bool)
	wikiURL       func(slug, projectKey string) (string, bool)
	// A preview shows what visitors get once a switch is on: this wiki or page, or
	// the release notes of this project, counts as public although it is still off.
	as               asIf
	previewProjectID string
}

type visitorPublicWikiSpace struct {
	ID         string  `db:"id"`
	ProjectID  *string `db:"project_id"`
	ProjectKey *string `db:"project_key"`
	Slug       string  `db:"slug"`
}

type visitorPublicWikiPage struct {
	ID          string  `db:"id"`
	SpaceID     string  `db:"space_id"`
	WorkspaceID string  `db:"workspace_id"`
	ProjectID   *string `db:"project_id"`
	ProjectKey  *string `db:"project_key"`
	Slug        string  `db:"slug"`
}

type visitorPublicIssue struct {
	ID        string `db:"id"`
	ProjectID string `db:"project_id"`
	Key       string `db:"key"`
	Number    int64  `db:"number"`
	Slug      string `db:"slug"`
}

func (i visitorPublicIssue) currentKey() string {
	return issueKey(i.Key, i.Number)
}

func (i visitorPublicIssue) publicURL() string {
	return "/public/" + i.ProjectID + "?issue=" + i.currentKey()
}

type visitorTargetKind int

const (
	vtExternal visitorTargetKind = iota
	vtSafeOwn                    // /sign-in, #anchor
	vtIssueID
	vtIssueSlugRef
	vtIssueWorkspaceRef
	vtPageID
	vtPageSlugID
	vtPageProjectID
	vtFileID
	vtUserID
	vtShortLink
	vtPublicProject
	vtPublicIssue
	vtPublicReleases
	vtPublicRelease
	vtPublicWiki
	vtPublicWikiPage
	vtPublicSpaceFile
	vtProjectReleases
	vtProjectRelease
	vtWorkspaceWiki
	vtProjectWiki
	vtInternalPrivate
	vtFilePrivate
)

type visitorTarget struct {
	kind       visitorTargetKind
	slug       string
	projectID  string
	projectKey string
	spaceID    string
	id         string
	ref        string
	fragment   string
}

type visitorAction int

const (
	vaKeep visitorAction = iota
	vaRewrite
	vaRedact
)

type visitorDecision struct {
	action      visitorAction
	url         string
	placeholder string
}

type visitorContext struct {
	work     *visitorWork
	baseHost string // normalized host[:non-default-port], lowercase
	basePath string // "" or "/subpath" without trailing slash
	resolver visitorResolver

	shortLinks            map[string]string // code -> safe stored path
	publicIssuesByID      map[string]visitorPublicIssue
	publicIssuesBySlugKey map[string]visitorPublicIssue // lower(slug)+"\x00"+upper(key) or projID+"\x00"+upper(key) -> issue
	bareIssues            map[string]string             // key -> issue ID in workspace
	publicProjects        map[string]bool
	publicReleaseProjects map[string]bool
	publicReleases        map[string]string            // release ID -> project ID
	publicReleaseBySlug   map[string]map[string]string // lower(slug)+"\x00"+upper(key) -> project IDs
	publicReleaseIDBySlug map[string]visitorPublicRel
	publicPagesByID       map[string]visitorPublicWikiPage
	publicWikisByID       map[string]visitorPublicWikiSpace
	publicWikisByProject  map[string]visitorPublicWikiSpace
	publicSharedWikiSlug  map[string]visitorPublicWikiSpace
	publicWikisBySlugKey  map[string]visitorPublicWikiSpace
	seenDefs              map[string]bool // normalized ref label of every definition in the text
	maxSeenDefLen         int
	redactedDefs          map[string]string // normalized ref label -> placeholder text
	redactedIssueDefs     map[string]bool   // normalized ref label -> true if redacted issue or short link to issue
	maxRedactedDefLen     int
	rewrittenURLs         map[string]bool // exact URLs approved/emitted during Pass 1
}

type visitorPublicRel struct {
	projectID string
	releaseID string
}

// filterTextForVisitor rewrites Markdown so links, images, mentions, short links,
// HTML tags, reference definitions, bare keys, and list items beginning with a
// non-public issue key reveal only that sign-in is required. Both rendered pages
// and plain Markdown responses call this single function.
func (s *Service) filterTextForVisitor(ctx context.Context, q *store.Q, md string, vr visitorResolver) (string, error) {
	if md == "" {
		return "", nil
	}
	var out string
	err := s.prepareForVisitors(ctx, func(w *visitorWork) (err error) {
		out, err = s.filterForVisitor(w, q, md, vr)
		return err
	})
	if err != nil {
		return "", err
	}
	return out, nil
}

// filterForVisitor is filterTextForVisitor once it is its turn.
func (s *Service) filterForVisitor(w *visitorWork, q *store.Q, md string, vr visitorResolver) (string, error) {
	ctx := w.ctx
	vc := newVisitorContext(s.Cfg.BaseURL, vr)
	vc.work = w
	// Strip HTML comments outside code first so nothing hidden inside or split by
	// a comment leaks or evades scanning.
	md = refs.WithoutComments(md)
	if !w.step(len(md)) {
		return "", w.err
	}

	// Pass 1a: collect every candidate reference across Markdown links, short links,
	// bare URLs/paths, HTML tags, inline targets refused by refs.Links, and bare issue keys.
	links := refs.Links(md)
	if !w.step(len(md)) {
		return "", w.err
	}
	var shortCodes []string
	seenCodes := map[string]bool{}
	addCode := func(code string) {
		if shortCodeRe.MatchString(code) && !seenCodes[code] {
			seenCodes[code] = true
			shortCodes = append(shortCodes, code)
		}
	}
	var bareKeys []string
	seenBare := map[string]bool{}
	addKey := func(key string) {
		if !seenBare[key] {
			seenBare[key] = true
			bareKeys = append(bareKeys, key)
		}
	}

	var targets []visitorTarget
	recordTarget := func(t visitorTarget) {
		targets = append(targets, t)
		if t.kind == vtShortLink {
			addCode(t.id)
		} else if t.kind == vtIssueWorkspaceRef {
			if _, _, ok := splitKey(t.ref); ok {
				addKey(strings.ToUpper(strings.TrimSpace(t.ref)))
			}
		}
	}
	for _, l := range links {
		if !w.step(1) {
			return "", w.err
		}
		recordTarget(vc.parseTarget(l.Address(md)))
	}

	// Also scan outside code for bare URLs/paths, HTML tag URLs, malformed/nested
	// inline link targets refused by refs.Links, and bare issue keys (including
	// leading code-wrapped keys in list items).
	refs.OutsideCodeWithSpans(md, func(text string, spans []string) string {
		vc.collectProseTargets(text, spans, recordTarget, addKey)
		return text
	})

	if !w.step(len(md)) {
		return "", w.err
	}

	// Resolve collected short links from DB and inspect their stored targets too.
	if err := vc.loadShortLinks(ctx, q, shortCodes); err != nil {
		return "", err
	}
	for _, stored := range vc.shortLinks {
		t := vc.parseTarget(stored)
		targets = append(targets, t)
		if t.kind == vtIssueWorkspaceRef {
			if _, _, ok := splitKey(t.ref); ok {
				addKey(strings.ToUpper(strings.TrimSpace(t.ref)))
			}
		}
	}

	if err := vc.loadTargets(ctx, q, targets, bareKeys); err != nil {
		return "", err
	}

	// Pass 1b: rewrite/redact refs.Links spans, redact full list items that begin
	// with a non-public issue link, and collect redacted reference definitions.
	md = vc.rewriteLinks(md, links)
	if !w.step(len(md)) {
		return "", w.err
	}

	// Pass 2: outside code blocks and inline code spans, redact list items starting
	// with a non-public issue key/link, redacted reference link usages, malformed or
	// nested inline links, HTML tags referencing Kura, bare Kura URLs/paths, and
	// bare issue keys.
	out := refs.OutsideCodeWithSpans(md, func(text string, spans []string) string {
		pi := newProseIndex(text, len(vc.redactedDefs) > 0)
		pi.work = w
		return vc.rewriteProseRange(text, 0, len(text), 0, false, spans, pi)
	})
	return out, w.err
}

func newVisitorContext(baseURL string, vr visitorResolver) *visitorContext {
	vc := &visitorContext{
		resolver:              vr,
		shortLinks:            map[string]string{},
		publicIssuesByID:      map[string]visitorPublicIssue{},
		publicIssuesBySlugKey: map[string]visitorPublicIssue{},
		bareIssues:            map[string]string{},
		publicProjects:        map[string]bool{},
		publicReleaseProjects: map[string]bool{},
		publicReleases:        map[string]string{},
		publicReleaseBySlug:   map[string]map[string]string{},
		publicReleaseIDBySlug: map[string]visitorPublicRel{},
		publicPagesByID:       map[string]visitorPublicWikiPage{},
		publicWikisByID:       map[string]visitorPublicWikiSpace{},
		publicWikisByProject:  map[string]visitorPublicWikiSpace{},
		publicSharedWikiSlug:  map[string]visitorPublicWikiSpace{},
		publicWikisBySlugKey:  map[string]visitorPublicWikiSpace{},
		seenDefs:              map[string]bool{},
		redactedDefs:          map[string]string{},
		redactedIssueDefs:     map[string]bool{},
		rewrittenURLs:         map[string]bool{},
	}
	if baseURL != "" {
		if u, err := url.Parse(strings.TrimSpace(baseURL)); err == nil && u.Host != "" {
			vc.baseHost = normalizeHostPort(u.Scheme, u.Host)
			p := strings.TrimSuffix(path.Clean("/"+u.Path), "/")
			if p != "" && p != "/" {
				vc.basePath = p
			}
		}
	}
	return vc
}

func normalizeHostPort(scheme, host string) string {
	h := strings.ToLower(strings.TrimSpace(host))
	switch strings.ToLower(scheme) {
	case "http":
		h = strings.TrimSuffix(h, ":80")
	case "https":
		h = strings.TrimSuffix(h, ":443")
	}
	return h
}

func stripURLControls(s string) string {
	if !strings.ContainsAny(s, "\t\r\n") && !strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return strings.TrimSpace(s)
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			continue
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

func unescapePathTwice(p string) string {
	cur := p
	for range 2 {
		next, err := url.PathUnescape(cur)
		if err != nil || next == cur {
			break
		}
		cur = next
	}
	return cur
}

func (vc *visitorContext) stripBasePath(p string) (string, bool) {
	if vc.basePath == "" {
		return p, true
	}
	lowerP, lowerBase := strings.ToLower(p), strings.ToLower(vc.basePath)
	if lowerP == lowerBase {
		return "/", true
	}
	if strings.HasPrefix(lowerP, lowerBase+"/") {
		return p[len(vc.basePath):], true
	}
	return "", false
}

// parseTarget normalizes raw (a link target, bare URL/path, or HTML attribute value)
// and classifies whether it points into this Kura server.
func (vc *visitorContext) parseTarget(raw string) visitorTarget {
	if len(raw) > visitorMaxTarget || raw == visitorHiddenTarget {
		return visitorTarget{kind: vtInternalPrivate}
	}
	vc.work.step(len(raw))
	clean := stripURLControls(html.UnescapeString(raw))
	if clean == "" || strings.HasPrefix(clean, "#") {
		return visitorTarget{kind: vtSafeOwn}
	}
	// Browsers normalize backslashes to slashes in scheme- and path-relative URLs.
	if strings.HasPrefix(clean, "/\\") || strings.HasPrefix(clean, "\\/") {
		return visitorTarget{kind: vtInternalPrivate}
	}
	norm := strings.ReplaceAll(clean, "\\", "/")
	if strings.HasPrefix(strings.ToLower(norm), "mailto:") {
		return visitorTarget{kind: vtExternal}
	}
	u, err := url.Parse(norm)
	if err != nil {
		// Unparseable target that still looks like an internal path or query must be redacted.
		if strings.HasPrefix(norm, "/") || strings.HasPrefix(norm, "?") {
			return visitorTarget{kind: vtInternalPrivate}
		}
		return visitorTarget{kind: vtExternal}
	}

	var rawPath string
	switch {
	case u.Scheme != "":
		if !strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https") {
			return visitorTarget{kind: vtExternal}
		}
		if vc.baseHost == "" || normalizeHostPort(u.Scheme, u.Host) != vc.baseHost {
			return visitorTarget{kind: vtExternal}
		}
		var ok bool
		rawPath, ok = vc.stripBasePath(unescapePathTwice(u.Path))
		if !ok {
			return visitorTarget{kind: vtExternal}
		}
	case strings.HasPrefix(norm, "//"):
		if u.Host != "" && vc.baseHost != "" &&
			normalizeHostPort("http", u.Host) != vc.baseHost &&
			normalizeHostPort("https", u.Host) != vc.baseHost {
			return visitorTarget{kind: vtExternal}
		}
		if u.Host != "" && vc.baseHost == "" {
			return visitorTarget{kind: vtExternal}
		}
		if u.Host == "" {
			// "//p/123" has an empty host and acts as a local path.
			rawPath = unescapePathTwice(strings.TrimPrefix(norm, "/"))
			rawPath, _, _ = strings.Cut(rawPath, "?")
			rawPath, _, _ = strings.Cut(rawPath, "#")
		} else {
			var ok bool
			rawPath, ok = vc.stripBasePath(unescapePathTwice(u.Path))
			if !ok {
				return visitorTarget{kind: vtExternal}
			}
		}
	case strings.HasPrefix(norm, "?"):
		query, _ := url.ParseQuery(u.RawQuery)
		if issueParam := firstQueryValue(query, "issue"); issueParam != "" {
			return visitorTarget{kind: vtIssueWorkspaceRef, ref: issueParam}
		}
		return visitorTarget{kind: vtInternalPrivate}
	case strings.HasPrefix(norm, "/"):
		rawPath = unescapePathTwice(u.Path)
		if stripped, ok := vc.stripBasePath(rawPath); ok {
			rawPath = stripped
		}
	case strings.HasPrefix(norm, "./") || strings.HasPrefix(norm, "../"):
		rawPath = unescapePathTwice(u.Path)
	default:
		return visitorTarget{kind: vtExternal}
	}

	rawPath = strings.ReplaceAll(rawPath, "\\", "/")
	cleanPath := path.Clean("/" + rawPath)
	if cleanPath == "/" {
		return visitorTarget{kind: vtExternal}
	}
	query, _ := url.ParseQuery(u.RawQuery)
	issueParam := firstQueryValue(query, "issue")
	frag := strings.TrimSpace(u.Fragment)

	parts := strings.Split(strings.TrimPrefix(cleanPath, "/"), "/")
	first := strings.ToLower(parts[0])
	switch first {
	case "sign-in":
		if len(parts) == 1 {
			return visitorTarget{kind: vtSafeOwn}
		}
		return visitorTarget{kind: vtInternalPrivate}
	case "i":
		if len(parts) == 2 && parts[1] != "" {
			return visitorTarget{kind: vtIssueID, id: parts[1]}
		}
		return visitorTarget{kind: vtInternalPrivate}
	case "p":
		if len(parts) == 2 && parts[1] != "" {
			return visitorTarget{kind: vtPageID, id: parts[1], fragment: frag}
		}
		return visitorTarget{kind: vtInternalPrivate}
	case "u":
		if len(parts) == 2 && parts[1] != "" {
			return visitorTarget{kind: vtUserID, id: parts[1]}
		}
		return visitorTarget{kind: vtInternalPrivate}
	case "s":
		if len(parts) == 2 && parts[1] != "" {
			return visitorTarget{kind: vtShortLink, id: parts[1], fragment: frag}
		}
		return visitorTarget{kind: vtInternalPrivate}
	case "api":
		if len(parts) >= 4 && strings.EqualFold(parts[1], "v1") {
			sub := strings.ToLower(parts[2])
			switch sub {
			case "files":
				if len(parts) == 4 && parts[3] != "" {
					return visitorTarget{kind: vtFileID, id: parts[3], fragment: frag}
				}
				return visitorTarget{kind: vtFilePrivate}
			case "uploads", "downloads":
				return visitorTarget{kind: vtFilePrivate}
			case "public":
				if len(parts) >= 5 {
					switch strings.ToLower(parts[3]) {
					case "projects":
						return parsePublicSubpath(parts[4:], frag, issueParam)
					case "spaces":
						return parsePublicSpaceSubpath(parts[4:], frag)
					case "html-pages":
						if len(parts) == 6 && parts[4] != "" && parts[5] != "" {
							return visitorTarget{kind: vtPublicWikiPage, spaceID: parts[4], id: parts[5], fragment: frag}
						}
					}
				}
			}
		}
		return visitorTarget{kind: vtInternalPrivate}
	case "public":
		if len(parts) >= 2 && parts[1] != "" {
			switch strings.ToLower(parts[1]) {
			case "spaces":
				return parsePublicSpaceSubpath(parts[2:], frag)
			case "html-pages":
				if len(parts) == 4 && parts[2] != "" && parts[3] != "" {
					return visitorTarget{kind: vtPublicWikiPage, spaceID: parts[2], id: parts[3], fragment: frag}
				}
				return visitorTarget{kind: vtInternalPrivate}
			}
			return parsePublicSubpath(parts[1:], frag, issueParam)
		}
		return visitorTarget{kind: vtInternalPrivate}
	case "w":
		if len(parts) >= 3 && parts[1] != "" {
			slug := parts[1]
			switch strings.ToLower(parts[2]) {
			case "issue":
				if len(parts) == 4 && parts[3] != "" {
					return visitorTarget{kind: vtIssueSlugRef, slug: slug, ref: parts[3]}
				}
			case "wiki":
				if len(parts) == 3 {
					return visitorTarget{kind: vtWorkspaceWiki, slug: slug}
				}
				if len(parts) == 4 && parts[3] != "" {
					return visitorTarget{kind: vtPageSlugID, slug: slug, id: parts[3], fragment: frag}
				}
			case "p":
				if len(parts) >= 5 {
					projKey := parts[3]
					section := strings.ToLower(parts[4])
					switch section {
					case "wiki":
						if len(parts) == 5 {
							return visitorTarget{kind: vtProjectWiki, slug: slug, projectKey: projKey}
						}
						if len(parts) == 6 && parts[5] != "" {
							return visitorTarget{kind: vtPageProjectID, slug: slug, projectKey: projKey, id: parts[5], fragment: frag}
						}
					case "releases":
						if issueParam != "" {
							return visitorTarget{kind: vtIssueSlugRef, slug: slug, ref: issueParam}
						}
						if len(parts) == 5 {
							return visitorTarget{kind: vtProjectReleases, slug: slug, projectKey: projKey}
						}
						if len(parts) == 6 && parts[5] != "" {
							return visitorTarget{kind: vtProjectRelease, slug: slug, projectKey: projKey, id: parts[5]}
						}
					case "board", "list", "backlog", "calendar", "timeline", "sprints", "reports":
						if issueParam != "" {
							return visitorTarget{kind: vtIssueSlugRef, slug: slug, ref: issueParam}
						}
					}
				}
			}
		}
		return visitorTarget{kind: vtInternalPrivate}
	case "settings", "admin", "oauth", "mcp", "calendar", "invitations", "releases", "downloads", "uploads":
		return visitorTarget{kind: vtInternalPrivate}
	}
	return visitorTarget{kind: vtExternal}
}

func parsePublicSubpath(parts []string, frag, issueParam string) visitorTarget {
	projID := parts[0]
	if projID == "" {
		return visitorTarget{kind: vtInternalPrivate}
	}
	if len(parts) == 1 {
		if issueParam != "" {
			return visitorTarget{kind: vtPublicIssue, projectID: projID, ref: issueParam}
		}
		return visitorTarget{kind: vtPublicProject, projectID: projID}
	}
	switch strings.ToLower(parts[1]) {
	case "issues":
		if len(parts) == 3 && parts[2] != "" {
			return visitorTarget{kind: vtPublicIssue, projectID: projID, ref: parts[2]}
		}
		if len(parts) == 2 {
			return visitorTarget{kind: vtPublicProject, projectID: projID}
		}
	case "releases":
		if len(parts) == 2 {
			return visitorTarget{kind: vtPublicReleases, projectID: projID}
		}
		if (len(parts) == 3 || (len(parts) == 4 && strings.EqualFold(parts[3], "markdown"))) && parts[2] != "" {
			return visitorTarget{kind: vtPublicRelease, projectID: projID, id: parts[2]}
		}
	case "wiki":
		if len(parts) == 2 {
			return visitorTarget{kind: vtPublicWiki, projectID: projID}
		}
		if len(parts) == 3 && parts[2] != "" {
			return visitorTarget{kind: vtPublicWikiPage, projectID: projID, id: parts[2], fragment: frag}
		}
	}
	return visitorTarget{kind: vtInternalPrivate}
}

func parsePublicSpaceSubpath(parts []string, frag string) visitorTarget {
	if len(parts) == 0 || parts[0] == "" {
		return visitorTarget{kind: vtInternalPrivate}
	}
	spaceID := parts[0]
	if len(parts) == 1 {
		return visitorTarget{kind: vtPublicWiki, spaceID: spaceID}
	}
	switch strings.ToLower(parts[1]) {
	case "pages":
		if len(parts) == 2 {
			return visitorTarget{kind: vtPublicWiki, spaceID: spaceID}
		}
		if (len(parts) == 3 || (len(parts) == 4 && strings.EqualFold(parts[3], "markdown"))) && parts[2] != "" {
			return visitorTarget{kind: vtPublicWikiPage, spaceID: spaceID, id: parts[2], fragment: frag}
		}
	case "files":
		if len(parts) == 3 && parts[2] != "" {
			return visitorTarget{kind: vtPublicSpaceFile, spaceID: spaceID, id: parts[2], fragment: frag}
		}
		return visitorTarget{kind: vtFilePrivate}
	}
	return visitorTarget{kind: vtInternalPrivate}
}

func (vc *visitorContext) addPublicWikiSpace(r visitorPublicWikiSpace) {
	vc.publicWikisByID[r.ID] = r
	if r.ProjectID != nil && *r.ProjectID != "" {
		vc.publicWikisByProject[*r.ProjectID] = r
		if r.ProjectKey != nil && *r.ProjectKey != "" {
			vc.publicWikisBySlugKey[strings.ToLower(r.Slug)+"\x00"+strings.ToUpper(*r.ProjectKey)] = r
		}
		return
	}
	vc.publicSharedWikiSlug[strings.ToLower(r.Slug)] = r
}

func (vc *visitorContext) loadShortLinks(ctx context.Context, q *store.Q, codes []string) error {
	for chunk := range slices.Chunk(codes, maxInQuery) {
		var rows []struct {
			Code string `db:"code"`
			Path string `db:"path"`
		}
		if err := q.SelectIn(ctx, &rows, `SELECT code, path FROM short_links WHERE code IN (?)`, chunk); err != nil {
			return err
		}
		for _, r := range rows {
			if isSafeShortLinkPath(r.Path) {
				vc.shortLinks[r.Code] = r.Path
			}
		}
	}
	return nil
}

func (vc *visitorContext) addPublicIssueRow(r visitorPublicIssue) {
	vc.publicIssuesByID[r.ID] = r
	cur := strings.ToUpper(r.currentKey())
	vc.publicIssuesBySlugKey[strings.ToLower(r.Slug)+"\x00"+cur] = r
	vc.publicIssuesBySlugKey[r.ProjectID+"\x00"+cur] = r
}

func (vc *visitorContext) loadTargets(ctx context.Context, q *store.Q, targets []visitorTarget, bareKeys []string) error {
	var issueIDs, projIDs, relIDs []string
	var pageIDs, wikiSpaceIDs, wikiProjIDs, sharedWikiSlugs []string
	slugKeyNums := map[string]map[string][]int64{} // lower(slug) -> upper(projKey) -> numbers
	projKeyNums := map[string]map[string][]int64{} // projectID -> upper(projKey) -> numbers
	slugProjKeys := map[string][]string{}          // lower(slug) -> upper(projKey)s
	wikiSlugProjKeys := map[string][]string{}      // lower(slug) -> upper(projKey)s

	addRefNum := func(dst map[string]map[string][]int64, scope, ref string) {
		projKey, num, ok := splitKey(ref)
		if !ok {
			return
		}
		if dst[scope] == nil {
			dst[scope] = map[string][]int64{}
		}
		dst[scope][projKey] = append(dst[scope][projKey], num)
	}

	for _, t := range targets {
		switch t.kind {
		case vtIssueID:
			issueIDs = append(issueIDs, t.id)
		case vtIssueWorkspaceRef:
			issueIDs = append(issueIDs, t.ref)
		case vtIssueSlugRef:
			issueIDs = append(issueIDs, t.ref)
			addRefNum(slugKeyNums, strings.ToLower(t.slug), t.ref)
		case vtPublicProject:
			projIDs = append(projIDs, t.projectID)
		case vtPublicIssue:
			projIDs = append(projIDs, t.projectID)
			issueIDs = append(issueIDs, t.ref)
			addRefNum(projKeyNums, t.projectID, t.ref)
		case vtPublicReleases:
			projIDs = append(projIDs, t.projectID)
		case vtPublicRelease:
			projIDs = append(projIDs, t.projectID)
			relIDs = append(relIDs, t.id)
		case vtProjectReleases:
			slug := strings.ToLower(t.slug)
			slugProjKeys[slug] = append(slugProjKeys[slug], strings.ToUpper(t.projectKey))
		case vtProjectRelease:
			slug := strings.ToLower(t.slug)
			slugProjKeys[slug] = append(slugProjKeys[slug], strings.ToUpper(t.projectKey))
			relIDs = append(relIDs, t.id)
		case vtPageID, vtPageSlugID, vtPageProjectID, vtPublicWikiPage:
			pageIDs = append(pageIDs, t.id)
		case vtWorkspaceWiki:
			sharedWikiSlugs = append(sharedWikiSlugs, strings.ToLower(t.slug))
		case vtProjectWiki:
			slug := strings.ToLower(t.slug)
			wikiSlugProjKeys[slug] = append(wikiSlugProjKeys[slug], strings.ToUpper(t.projectKey))
		case vtPublicWiki:
			if t.spaceID != "" {
				wikiSpaceIDs = append(wikiSpaceIDs, t.spaceID)
			} else if t.projectID != "" {
				wikiProjIDs = append(wikiProjIDs, t.projectID)
			}
		}
	}

	if vc.resolver.workspaceID != "" && len(bareKeys) > 0 {
		found, err := issuesByKeys(ctx, q, vc.resolver.workspaceID, compactStrings(bareKeys))
		if err != nil {
			return err
		}
		for k, is := range found {
			vc.bareIssues[k] = is.ID
			issueIDs = append(issueIDs, is.ID)
		}
	}

	// Load public issues by exact ID (deduplicated).
	issueIDs = compactStrings(issueIDs)
	for chunk := range slices.Chunk(issueIDs, maxInQuery) {
		var rows []visitorPublicIssue
		if err := q.SelectIn(ctx, &rows, `SELECT i.id, i.project_id, p.key, i.number, w.slug
			FROM issues i
			JOIN projects p ON p.id = i.project_id
			JOIN workspaces w ON w.id = p.workspace_id
			WHERE i.id IN (?) AND p.visibility = 'public' AND p.archived_at IS NULL AND i.archived_at IS NULL AND i.deleted_at IS NULL`, chunk); err != nil {
			return err
		}
		for _, r := range rows {
			vc.addPublicIssueRow(r)
		}
	}

	// Load public issues referenced by /w/<slug>/issue/<KEY-NUM> (or board?issue=...),
	// scoped strictly to the named workspace slug and exact issue numbers.
	for _, slug := range slices.Sorted(maps.Keys(slugKeyNums)) {
		if err := vc.work.look(); err != nil {
			return err
		}
		keyNums := slugKeyNums[slug]
		for keyChunk := range slices.Chunk(slices.Sorted(maps.Keys(keyNums)), maxInQuery) {
			var projects []struct {
				ID         string `db:"id"`
				MatchKey   string `db:"match_key"`
				Visibility string `db:"visibility"`
				ArchivedAt *int64 `db:"archived_at"`
			}
			// Match projects regardless of their own visibility/archive state so an issue
			// moved FROM a private/archived project TO a public project still resolves via
			// its former key while the destination visibility check gates exposure.
			if err := q.SelectIn(ctx, &projects, `SELECT p.id, p.key AS match_key, p.visibility, p.archived_at
				FROM projects p
				JOIN workspaces w ON w.id = p.workspace_id
				WHERE LOWER(w.slug) = ? AND p.key IN (?)
				UNION
				SELECT p.id, pk.key AS match_key, p.visibility, p.archived_at
				FROM project_keys pk
				JOIN projects p ON p.id = pk.project_id
				JOIN workspaces w ON w.id = p.workspace_id
				WHERE LOWER(w.slug) = ? AND pk.key IN (?)`, slug, keyChunk, slug, keyChunk); err != nil {
				return err
			}
			for _, mp := range projects {
				nums := compactInt64s(keyNums[mp.MatchKey])
				for numChunk := range slices.Chunk(nums, maxInQuery) {
					if mp.Visibility == "public" && mp.ArchivedAt == nil {
						var rows []visitorPublicIssue
						if err := q.SelectIn(ctx, &rows, `SELECT i.id, i.project_id, p.key, i.number, w.slug
							FROM issues i
							JOIN projects p ON p.id = i.project_id
							JOIN workspaces w ON w.id = p.workspace_id
							WHERE i.project_id = ? AND i.number IN (?) AND i.archived_at IS NULL AND i.deleted_at IS NULL`, mp.ID, numChunk); err != nil {
							return err
						}
						for _, r := range rows {
							vc.addPublicIssueRow(r)
							oldK := strings.ToUpper(issueKey(mp.MatchKey, r.Number))
							vc.publicIssuesBySlugKey[slug+"\x00"+oldK] = r
							vc.publicIssuesBySlugKey[r.ProjectID+"\x00"+oldK] = r
						}
					}
					var former []struct {
						ID        string `db:"id"`
						ProjectID string `db:"project_id"`
						Key       string `db:"key"`
						Number    int64  `db:"number"`
						Slug      string `db:"slug"`
						OldNumber int64  `db:"old_number"`
					}
					if err := q.SelectIn(ctx, &former, `SELECT i.id, i.project_id, p.key, i.number, w.slug, ik.number AS old_number
						FROM issue_keys ik
						JOIN issues i ON i.id = ik.issue_id
						JOIN projects p ON p.id = i.project_id
						JOIN workspaces w ON w.id = p.workspace_id
						WHERE ik.project_id = ? AND ik.number IN (?) AND p.visibility = 'public' AND p.archived_at IS NULL AND i.archived_at IS NULL AND i.deleted_at IS NULL`, mp.ID, numChunk); err != nil {
						return err
					}
					for _, r := range former {
						pub := visitorPublicIssue{ID: r.ID, ProjectID: r.ProjectID, Key: r.Key, Number: r.Number, Slug: r.Slug}
						vc.addPublicIssueRow(pub)
						oldK := strings.ToUpper(issueKey(mp.MatchKey, r.OldNumber))
						vc.publicIssuesBySlugKey[slug+"\x00"+oldK] = pub
						vc.publicIssuesBySlugKey[r.ProjectID+"\x00"+oldK] = pub
					}
				}
			}
		}
	}

	// Load public issues referenced by /public/<projectID>?issue=<KEY-NUM> or
	// /public/<projectID>/issues/<KEY-NUM>, scoped strictly to that project and
	// exact issue numbers.
	for _, projID := range slices.Sorted(maps.Keys(projKeyNums)) {
		if err := vc.work.look(); err != nil {
			return err
		}
		var proj struct {
			ID          string `db:"id"`
			WorkspaceID string `db:"workspace_id"`
			Key         string `db:"key"`
		}
		err := q.Get(ctx, &proj, `SELECT id, workspace_id, key FROM projects WHERE id = ? AND visibility = 'public' AND archived_at IS NULL`, projID)
		if err != nil {
			if isNoRows(err) {
				continue
			}
			return err
		}
		keyNums := projKeyNums[projID]
		for keyChunk := range slices.Chunk(slices.Sorted(maps.Keys(keyNums)), maxInQuery) {
			var ownKeys []string
			if slices.Contains(keyChunk, proj.Key) {
				ownKeys = append(ownKeys, proj.Key)
			}
			var renamed []string
			if err := q.SelectIn(ctx, &renamed, `SELECT key FROM project_keys WHERE project_id = ? AND key IN (?)`, proj.ID, keyChunk); err != nil {
				return err
			}
			ownKeys = compactStrings(append(ownKeys, renamed...))
			for _, mk := range ownKeys {
				for numChunk := range slices.Chunk(compactInt64s(keyNums[mk]), maxInQuery) {
					var rows []visitorPublicIssue
					if err := q.SelectIn(ctx, &rows, `SELECT i.id, i.project_id, p.key, i.number, w.slug
						FROM issues i
						JOIN projects p ON p.id = i.project_id
						JOIN workspaces w ON w.id = p.workspace_id
						WHERE i.project_id = ? AND i.number IN (?) AND i.archived_at IS NULL AND i.deleted_at IS NULL`, proj.ID, numChunk); err != nil {
						return err
					}
					for _, r := range rows {
						vc.addPublicIssueRow(r)
						oldK := strings.ToUpper(issueKey(mk, r.Number))
						vc.publicIssuesBySlugKey[proj.ID+"\x00"+oldK] = r
						vc.publicIssuesBySlugKey[strings.ToLower(r.Slug)+"\x00"+oldK] = r
					}
				}
			}

			// Issues moved into proj.ID from another project (or renamed project) in the same workspace.
			var oldProjects []struct {
				ID       string `db:"id"`
				MatchKey string `db:"match_key"`
			}
			if err := q.SelectIn(ctx, &oldProjects, `SELECT id, key AS match_key FROM projects WHERE workspace_id = ? AND key IN (?)
				UNION SELECT project_id, key AS match_key FROM project_keys WHERE workspace_id = ? AND key IN (?)`, proj.WorkspaceID, keyChunk, proj.WorkspaceID, keyChunk); err != nil {
				return err
			}
			for _, op := range oldProjects {
				for numChunk := range slices.Chunk(compactInt64s(keyNums[op.MatchKey]), maxInQuery) {
					var former []struct {
						ID        string `db:"id"`
						ProjectID string `db:"project_id"`
						Key       string `db:"key"`
						Number    int64  `db:"number"`
						Slug      string `db:"slug"`
						OldNumber int64  `db:"old_number"`
					}
					if err := q.SelectIn(ctx, &former, `SELECT i.id, i.project_id, p.key, i.number, w.slug, ik.number AS old_number
						FROM issue_keys ik
						JOIN issues i ON i.id = ik.issue_id
						JOIN projects p ON p.id = i.project_id
						JOIN workspaces w ON w.id = p.workspace_id
						WHERE i.project_id = ? AND ik.project_id = ? AND ik.number IN (?) AND i.archived_at IS NULL AND i.deleted_at IS NULL`, proj.ID, op.ID, numChunk); err != nil {
						return err
					}
					for _, r := range former {
						pub := visitorPublicIssue{ID: r.ID, ProjectID: r.ProjectID, Key: r.Key, Number: r.Number, Slug: r.Slug}
						vc.addPublicIssueRow(pub)
						oldK := strings.ToUpper(issueKey(op.MatchKey, r.OldNumber))
						vc.publicIssuesBySlugKey[proj.ID+"\x00"+oldK] = pub
						vc.publicIssuesBySlugKey[strings.ToLower(r.Slug)+"\x00"+oldK] = pub
					}
				}
			}
		}
	}

	projIDs = compactStrings(projIDs)
	for chunk := range slices.Chunk(projIDs, maxInQuery) {
		var rows []struct {
			ID         string `db:"id"`
			Visibility string `db:"visibility"`
			RelNotes   bool   `db:"rel_notes"`
		}
		if err := q.SelectIn(ctx, &rows, `SELECT p.id, p.visibility, COALESCE(pprn.enabled, FALSE) AS rel_notes
			FROM projects p
			LEFT JOIN project_public_release_notes pprn ON pprn.project_id = p.id
			WHERE p.id IN (?) AND p.archived_at IS NULL`, chunk); err != nil {
			return err
		}
		for _, r := range rows {
			if r.Visibility == "public" {
				vc.publicProjects[r.ID] = true
			}
			if r.RelNotes || r.ID == vc.resolver.previewProjectID {
				vc.publicReleaseProjects[r.ID] = true
			}
		}
	}

	for _, slug := range slices.Sorted(maps.Keys(slugProjKeys)) {
		if err := vc.work.look(); err != nil {
			return err
		}
		for chunk := range slices.Chunk(compactStrings(slugProjKeys[slug]), maxInQuery) {
			var rows []struct {
				ID   string `db:"id"`
				Key  string `db:"key"`
				Slug string `db:"slug"`
			}
			if err := q.SelectIn(ctx, &rows, `SELECT p.id, p.key, w.slug
				FROM projects p
				JOIN workspaces w ON w.id = p.workspace_id
				LEFT JOIN project_public_release_notes pprn ON pprn.project_id = p.id
				WHERE LOWER(w.slug) = ? AND p.key IN (?) AND (pprn.enabled = TRUE OR p.id = ?) AND p.archived_at IS NULL`, slug, chunk, vc.resolver.previewProjectID); err != nil {
				return err
			}
			for _, r := range rows {
				k := strings.ToLower(r.Slug) + "\x00" + strings.ToUpper(r.Key)
				if vc.publicReleaseBySlug[k] == nil {
					vc.publicReleaseBySlug[k] = map[string]string{}
				}
				vc.publicReleaseBySlug[k][r.ID] = r.ID
				vc.publicReleaseProjects[r.ID] = true
			}
		}
	}

	relIDs = compactStrings(relIDs)
	for chunk := range slices.Chunk(relIDs, maxInQuery) {
		var rows []struct {
			ID        string `db:"id"`
			ProjectID string `db:"project_id"`
			Key       string `db:"key"`
			Slug      string `db:"slug"`
		}
		if err := q.SelectIn(ctx, &rows, `SELECT r.id, r.project_id, p.key, w.slug
			FROM releases r
			JOIN projects p ON p.id = r.project_id
			JOIN workspaces w ON w.id = p.workspace_id
			LEFT JOIN project_public_release_notes pprn ON pprn.project_id = p.id
			WHERE r.id IN (?) AND r.state = 'released' AND (pprn.enabled = TRUE OR p.id = ?) AND p.archived_at IS NULL`, chunk, vc.resolver.previewProjectID); err != nil {
			return err
		}
		for _, r := range rows {
			vc.publicReleases[r.ID] = r.ProjectID
			vc.publicReleaseProjects[r.ProjectID] = true
			sk := strings.ToLower(r.Slug) + "\x00" + strings.ToUpper(r.Key) + "\x00" + r.ID
			vc.publicReleaseIDBySlug[sk] = visitorPublicRel{projectID: r.ProjectID, releaseID: r.ID}
		}
	}

	if vc.resolver.publicSpaceID != "" && vc.resolver.workspaceID != "" {
		if err := vc.loadPublicWikiTargets(ctx, q, pageIDs, wikiSpaceIDs, wikiProjIDs, sharedWikiSlugs, wikiSlugProjKeys); err != nil {
			return err
		}
	}
	return nil
}

func (vc *visitorContext) loadPublicWikiTargets(ctx context.Context, q *store.Q, pageIDs, wikiSpaceIDs, wikiProjIDs, sharedWikiSlugs []string, wikiSlugProjKeys map[string][]string) error {
	readable, err := visitorsRead(ctx, q, pageIDs, vc.resolver.as)
	if err != nil {
		return err
	}
	for id, r := range readable {
		if r.WorkspaceID == vc.resolver.workspaceID {
			vc.publicPagesByID[id] = r
		}
	}

	// A wiki with single public pages is private itself: a link to it says so.
	const wikiSpaceSelect = `SELECT sp.id, sp.project_id, p.key AS project_key, w.slug
		FROM spaces sp
		JOIN workspaces w ON w.id = sp.workspace_id
		LEFT JOIN space_public_wiki spw ON spw.space_id = sp.id
		LEFT JOIN projects p ON p.id = sp.project_id
		WHERE sp.workspace_id = ? AND (spw.enabled = TRUE OR sp.id = ?) AND (p.id IS NULL OR p.archived_at IS NULL)`

	for chunk := range slices.Chunk(compactStrings(wikiSpaceIDs), maxInQuery) {
		var rows []visitorPublicWikiSpace
		if err := q.SelectIn(ctx, &rows, wikiSpaceSelect+` AND sp.id IN (?)`, vc.resolver.workspaceID, vc.resolver.as.wiki, chunk); err != nil {
			return err
		}
		for _, r := range rows {
			vc.addPublicWikiSpace(r)
		}
	}
	for chunk := range slices.Chunk(compactStrings(wikiProjIDs), maxInQuery) {
		var rows []visitorPublicWikiSpace
		if err := q.SelectIn(ctx, &rows, wikiSpaceSelect+` AND sp.project_id IN (?)`, vc.resolver.workspaceID, vc.resolver.as.wiki, chunk); err != nil {
			return err
		}
		for _, r := range rows {
			vc.addPublicWikiSpace(r)
		}
	}
	for chunk := range slices.Chunk(compactStrings(sharedWikiSlugs), maxInQuery) {
		var rows []visitorPublicWikiSpace
		if err := q.SelectIn(ctx, &rows, wikiSpaceSelect+` AND sp.project_id IS NULL AND LOWER(w.slug) IN (?)`, vc.resolver.workspaceID, vc.resolver.as.wiki, chunk); err != nil {
			return err
		}
		for _, r := range rows {
			vc.addPublicWikiSpace(r)
		}
	}
	for _, slug := range slices.Sorted(maps.Keys(wikiSlugProjKeys)) {
		if err := vc.work.look(); err != nil {
			return err
		}
		for chunk := range slices.Chunk(compactStrings(wikiSlugProjKeys[slug]), maxInQuery) {
			var rows []visitorPublicWikiSpace
			if err := q.SelectIn(ctx, &rows, wikiSpaceSelect+` AND LOWER(w.slug) = ? AND p.key IN (?)`, vc.resolver.workspaceID, vc.resolver.as.wiki, slug, chunk); err != nil {
				return err
			}
			for _, r := range rows {
				vc.addPublicWikiSpace(r)
			}
		}
	}
	return nil
}

func isNoRows(err error) bool {
	return orNotFound(err) == errNotFound
}

func compactStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	slices.Sort(in)
	return slices.Compact(in)
}

func compactInt64s(in []int64) []int64 {
	if len(in) == 0 {
		return nil
	}
	slices.Sort(in)
	return slices.Compact(in)
}

func (vc *visitorContext) shortLinkIsIssue(code string) bool {
	stored, ok := vc.shortLinks[code]
	if !ok {
		return false
	}
	rt := vc.parseTarget(stored)
	return rt.kind == vtIssueID || rt.kind == vtIssueSlugRef || rt.kind == vtPublicIssue || rt.kind == vtIssueWorkspaceRef
}

func (vc *visitorContext) isRedactedIssueDecision(t visitorTarget, d visitorDecision) bool {
	if d.action != vaRedact {
		return false
	}
	switch t.kind {
	case vtIssueID, vtIssueSlugRef, vtPublicIssue, vtIssueWorkspaceRef:
		return true
	case vtShortLink:
		return vc.shortLinkIsIssue(t.id)
	default:
		return false
	}
}

func (vc *visitorContext) decideRaw(raw string) (visitorTarget, visitorDecision) {
	if len(raw) <= visitorMaxTarget && vc.rewrittenURLs[stripURLControls(html.UnescapeString(raw))] {
		return visitorTarget{kind: vtSafeOwn}, visitorDecision{action: vaKeep}
	}
	t := vc.parseTarget(raw)
	return t, vc.decide(t)
}

func (vc *visitorContext) decide(t visitorTarget) visitorDecision {
	switch t.kind {
	case vtExternal, vtSafeOwn:
		return visitorDecision{action: vaKeep}
	case vtIssueID:
		if pub, ok := vc.publicIssuesByID[t.id]; ok {
			return visitorDecision{action: vaRewrite, url: pub.publicURL()}
		}
		return visitorDecision{action: vaRedact, placeholder: visitorPlaceholderIssue}
	case vtIssueWorkspaceRef:
		if pub, ok := vc.publicIssuesByID[t.ref]; ok {
			return visitorDecision{action: vaRewrite, url: pub.publicURL()}
		}
		if key, num, ok := splitKey(t.ref); ok {
			if id, exists := vc.bareIssues[issueKey(key, num)]; exists {
				if pub, isPub := vc.publicIssuesByID[id]; isPub {
					return visitorDecision{action: vaRewrite, url: pub.publicURL()}
				}
			}
		}
		return visitorDecision{action: vaRedact, placeholder: visitorPlaceholderIssue}
	case vtIssueSlugRef:
		if pub, ok := vc.publicIssuesByID[t.ref]; ok && strings.EqualFold(pub.Slug, t.slug) {
			return visitorDecision{action: vaRewrite, url: pub.publicURL()}
		}
		if key, num, ok := splitKey(t.ref); ok {
			if pub, found := vc.publicIssuesBySlugKey[strings.ToLower(t.slug)+"\x00"+strings.ToUpper(issueKey(key, num))]; found {
				return visitorDecision{action: vaRewrite, url: pub.publicURL()}
			}
		}
		return visitorDecision{action: vaRedact, placeholder: visitorPlaceholderIssue}
	case vtPublicProject:
		if vc.publicProjects[t.projectID] {
			return visitorDecision{action: vaRewrite, url: "/public/" + t.projectID}
		}
		return visitorDecision{action: vaRedact, placeholder: visitorPlaceholderGeneric}
	case vtPublicIssue:
		if pub, ok := vc.publicIssuesByID[t.ref]; ok && pub.ProjectID == t.projectID {
			return visitorDecision{action: vaRewrite, url: pub.publicURL()}
		}
		if key, num, ok := splitKey(t.ref); ok {
			if pub, found := vc.publicIssuesBySlugKey[t.projectID+"\x00"+strings.ToUpper(issueKey(key, num))]; found {
				return visitorDecision{action: vaRewrite, url: pub.publicURL()}
			}
		}
		return visitorDecision{action: vaRedact, placeholder: visitorPlaceholderIssue}
	case vtPublicReleases:
		if vc.publicReleaseProjects[t.projectID] {
			return visitorDecision{action: vaRewrite, url: "/public/" + t.projectID + "/releases"}
		}
		return visitorDecision{action: vaRedact, placeholder: visitorPlaceholderGeneric}
	case vtPublicRelease:
		if projID, ok := vc.publicReleases[t.id]; ok && projID == t.projectID {
			return visitorDecision{action: vaRewrite, url: "/public/" + t.projectID + "/releases/" + t.id}
		}
		return visitorDecision{action: vaRedact, placeholder: visitorPlaceholderGeneric}
	case vtProjectReleases:
		if m := vc.publicReleaseBySlug[strings.ToLower(t.slug)+"\x00"+strings.ToUpper(t.projectKey)]; len(m) == 1 {
			for projID := range m {
				return visitorDecision{action: vaRewrite, url: "/public/" + projID + "/releases"}
			}
		}
		return visitorDecision{action: vaRedact, placeholder: visitorPlaceholderGeneric}
	case vtProjectRelease:
		if pub, ok := vc.publicReleaseIDBySlug[strings.ToLower(t.slug)+"\x00"+strings.ToUpper(t.projectKey)+"\x00"+t.id]; ok {
			return visitorDecision{action: vaRewrite, url: "/public/" + pub.projectID + "/releases/" + pub.releaseID}
		}
		return visitorDecision{action: vaRedact, placeholder: visitorPlaceholderGeneric}
	case vtPageID, vtPageSlugID, vtPageProjectID, vtPublicWikiPage:
		if vc.resolver.publicSpaceID != "" {
			if pub, ok := vc.publicPagesByID[t.id]; ok && matchesPublicPageTarget(pub, t) {
				u := "/public/spaces/" + pub.SpaceID + "/pages/" + pub.ID
				if isSafeVisitorFragment(t.fragment) {
					u += "#" + t.fragment
				}
				return visitorDecision{action: vaRewrite, url: u}
			}
		}
		if vc.resolver.pageURL != nil {
			if u, ok := vc.resolver.pageURL(t.id, t.fragment); ok {
				return visitorDecision{action: vaRewrite, url: u}
			}
		}
		return visitorDecision{action: vaRedact, placeholder: visitorPlaceholderPage}
	case vtWorkspaceWiki:
		if vc.resolver.publicSpaceID != "" {
			if sp, ok := vc.publicSharedWikiSlug[strings.ToLower(t.slug)]; ok {
				return visitorDecision{action: vaRewrite, url: "/public/spaces/" + sp.ID}
			}
		}
		if vc.resolver.wikiURL != nil {
			if u, ok := vc.resolver.wikiURL(t.slug, ""); ok {
				return visitorDecision{action: vaRewrite, url: u}
			}
		}
		return visitorDecision{action: vaRedact, placeholder: visitorPlaceholderPage}
	case vtProjectWiki:
		if vc.resolver.publicSpaceID != "" {
			if sp, ok := vc.publicWikisBySlugKey[strings.ToLower(t.slug)+"\x00"+strings.ToUpper(t.projectKey)]; ok {
				return visitorDecision{action: vaRewrite, url: "/public/spaces/" + sp.ID}
			}
		}
		if vc.resolver.wikiURL != nil {
			if u, ok := vc.resolver.wikiURL(t.slug, t.projectKey); ok {
				return visitorDecision{action: vaRewrite, url: u}
			}
		}
		return visitorDecision{action: vaRedact, placeholder: visitorPlaceholderPage}
	case vtPublicWiki:
		if vc.resolver.publicSpaceID != "" {
			var (
				sp visitorPublicWikiSpace
				ok bool
			)
			if t.spaceID != "" {
				sp, ok = vc.publicWikisByID[t.spaceID]
			} else if t.projectID != "" {
				sp, ok = vc.publicWikisByProject[t.projectID]
			}
			if ok {
				return visitorDecision{action: vaRewrite, url: "/public/spaces/" + sp.ID}
			}
		}
		if vc.resolver.wikiURL != nil {
			if u, ok := vc.resolver.wikiURL("", t.projectID); ok {
				return visitorDecision{action: vaRewrite, url: u}
			}
		}
		return visitorDecision{action: vaRedact, placeholder: visitorPlaceholderPage}
	case vtPublicSpaceFile:
		if vc.resolver.publicSpaceID != "" && t.spaceID == vc.resolver.publicSpaceID && vc.resolver.fileURL != nil {
			if u, ok := vc.resolver.fileURL(t.id); ok {
				if isWidthFragment(t.fragment) {
					u += "#" + t.fragment
				}
				return visitorDecision{action: vaRewrite, url: u}
			}
		}
		return visitorDecision{action: vaRedact, placeholder: visitorPlaceholderFile}
	case vtFileID:
		if vc.resolver.fileURL != nil {
			if u, ok := vc.resolver.fileURL(t.id); ok {
				if isWidthFragment(t.fragment) {
					u += "#" + t.fragment
				}
				return visitorDecision{action: vaRewrite, url: u}
			}
		}
		return visitorDecision{action: vaRedact, placeholder: visitorPlaceholderFile}
	case vtFilePrivate:
		return visitorDecision{action: vaRedact, placeholder: visitorPlaceholderFile}
	case vtShortLink:
		stored, ok := vc.shortLinks[t.id]
		if !ok {
			return visitorDecision{action: vaRedact, placeholder: visitorPlaceholderGeneric}
		}
		resolved := vc.parseTarget(stored)
		if t.fragment != "" && resolved.fragment == "" {
			resolved.fragment = t.fragment
		}
		d := vc.decide(resolved)
		if d.action == vaRedact {
			// Do not reveal what kind of private object a short link points to.
			d.placeholder = visitorPlaceholderGeneric
		}
		return d
	case vtUserID:
		return visitorDecision{action: vaRedact, placeholder: visitorPlaceholderGeneric}
	default:
		return visitorDecision{action: vaRedact, placeholder: visitorPlaceholderGeneric}
	}
}

var widthFragRe = regexp.MustCompile(`^width=[1-9][0-9]{0,3}$`)

func isWidthFragment(f string) bool { return widthFragRe.MatchString(f) }

func isSafeVisitorFragment(f string) bool {
	return f != "" && !strings.ContainsFunc(f, func(r rune) bool {
		return unicode.IsSpace(r) || r < 0x20 || r == 0x7f || strings.ContainsRune("()[]<>\"'`\\", r)
	})
}

func matchesPublicPageTarget(pub visitorPublicWikiPage, t visitorTarget) bool {
	switch t.kind {
	case vtPageID:
		return true
	case vtPageSlugID:
		return strings.EqualFold(pub.Slug, t.slug)
	case vtPageProjectID:
		return strings.EqualFold(pub.Slug, t.slug) && pub.ProjectKey != nil && strings.EqualFold(*pub.ProjectKey, t.projectKey)
	case vtPublicWikiPage:
		if t.spaceID != "" {
			return pub.SpaceID == t.spaceID
		}
		return t.projectID != "" && pub.ProjectID != nil && *pub.ProjectID == t.projectID
	default:
		return false
	}
}

func normalizeRefLabel(label string) string {
	return strings.ToLower(strings.Join(strings.Fields(label), " "))
}

func (vc *visitorContext) lookupDef(s string, from, to int, spans []string, pi *proseIndex) (placeholder string, isIssue, redacted, exists bool) {
	if len(vc.seenDefs) == 0 {
		return "", false, false, false
	}
	norm, fits := normalizeLabelIfFits(s, from, to, spans, pi, vc.maxSeenDefLen)
	if !fits || !vc.seenDefs[norm] {
		return "", false, false, false
	}
	ph, found := vc.redactedDefs[norm]
	if !found {
		return "", false, false, true
	}
	return ph, vc.redactedIssueDefs[norm], true, true
}

func (vc *visitorContext) lookupRedactedDef(s string, from, to int, spans []string, pi *proseIndex) (placeholder string, isIssue bool, ok bool) {
	if len(vc.redactedDefs) == 0 {
		return "", false, false
	}
	norm, fits := normalizeLabelIfFits(s, from, to, spans, pi, vc.maxRedactedDefLen)
	if !fits {
		return "", false, false
	}
	ph, found := vc.redactedDefs[norm]
	if !found {
		return "", false, false
	}
	return ph, vc.redactedIssueDefs[norm], true
}

// normalizeLabelIfFits builds lowercased single-space-collapsed text for s[from:to]
// (with code-span signs restored), aborting immediately once length exceeds limit.
func normalizeLabelIfFits(s string, from, to int, spans []string, pi *proseIndex, limit int) (string, bool) {
	var b strings.Builder
	needSpace := false
	writePart := func(part string) bool {
		for i := 0; i < len(part); {
			r, size := utf8.DecodeRuneInString(part[i:])
			if unicode.IsSpace(r) {
				if b.Len() > 0 {
					needSpace = true
				}
				i += size
				continue
			}
			if needSpace {
				if b.Len()+1 > limit {
					return false
				}
				b.WriteByte(' ')
				needSpace = false
			}
			lr := unicode.ToLower(r)
			n := utf8.RuneLen(lr)
			if n < 0 {
				n = 1
			}
			if b.Len()+n > limit {
				return false
			}
			b.WriteRune(lr)
			i += size
		}
		return true
	}

	i := from
	defer func() {
		if pi != nil {
			pi.work.step(i - from)
		}
	}()
	for i < to {
		if end := codeSignEnd(s, i); end > i && end <= to {
			idx := parseUintASCII(s[i+1 : end-1])
			part := s[i:end]
			if idx >= 0 && idx < len(spans) {
				part = spans[idx]
			}
			if !writePart(part) {
				return "", false
			}
			i = end
			continue
		}
		if s[i] == '\\' && i+1 < to && s[i+1] != '\n' {
			_, size := utf8.DecodeRuneInString(s[i+1 : to])
			if !writePart(s[i : i+1+size]) {
				return "", false
			}
			i += 1 + size
			continue
		}
		// Unescaped brackets outside code cannot match linkDefinitionRe, so stop
		// immediately instead of re-normalizing nested bracket runs.
		if s[i] == '[' || s[i] == ']' {
			return "", false
		}
		r, size := utf8.DecodeRuneInString(s[i:to])
		if unicode.IsSpace(r) {
			if b.Len() > 0 {
				needSpace = true
			}
			if pi != nil && i < len(pi.nextNonSpace) {
				next := int(pi.nextNonSpace[i])
				if next >= to {
					break
				}
				if next > i {
					i = next
					continue
				}
			}
			i += size
			continue
		}
		if needSpace {
			if b.Len()+1 > limit {
				return "", false
			}
			b.WriteByte(' ')
			needSpace = false
		}
		lr := unicode.ToLower(r)
		n := utf8.RuneLen(lr)
		if n < 0 {
			n = 1
		}
		if b.Len()+n > limit {
			return "", false
		}
		b.WriteRune(lr)
		i += size
	}
	return b.String(), b.Len() > 0
}

type spanEdit struct {
	from, to int
	repl     string
}

func (vc *visitorContext) startsWithPrivateIssueKey(raw string) bool {
	i := 0
	for i < len(raw) {
		switch raw[i] {
		case ' ', '\t', '*', '_', '~', '(', '`':
			i++
		default:
			goto check
		}
	}
check:
	if i >= len(raw) || raw[i] < 'A' || raw[i] > 'Z' {
		return false
	}
	m := issueKeyRe.FindStringIndex(raw[i:])
	if m == nil {
		return false
	}
	end := i + m[1]
	if !visitorIssueBoundary(raw, i, end) {
		return false
	}
	key := raw[i:end]
	id, exists := vc.bareIssues[key]
	if !exists {
		return false
	}
	_, isPub := vc.publicIssuesByID[id]
	return !isPub
}

func (vc *visitorContext) rewriteLinks(md string, links []refs.Link) string {
	if len(links) == 0 {
		return md
	}
	// Sort left-to-right; for ties, outer/longer spans first.
	sorted := slices.Clone(links)
	slices.SortFunc(sorted, func(a, b refs.Link) int {
		if a.From != b.From {
			return a.From - b.From
		}
		return b.To - a.To
	})

	var edits []spanEdit
	redactedEnd := -1
	var keptEnds []int
	lineStart := 0
	scanned := 0
	lineChecked := false
	lineIsList := false
	lineCS := 0
	lineQDepth := 0
	lineDecorBroken := false
	lineInfo := func(pos int) (cs, qDepth int, isList bool) {
		if pos > scanned {
			if nl := strings.LastIndexByte(md[scanned:pos], '\n'); nl >= 0 {
				lineStart = scanned + nl + 1
				lineChecked = false
				lineDecorBroken = false
			}
			scanned = pos
		}
		if !lineChecked {
			lineCS, lineQDepth, lineIsList = listItemPrefixAt(md, lineStart, pos)
			lineChecked = true
		}
		return lineCS, lineQDepth, lineIsList
	}

	popKept := func(from int) {
		for len(keptEnds) > 0 && keptEnds[len(keptEnds)-1] <= from {
			keptEnds = keptEnds[:len(keptEnds)-1]
		}
	}

	for _, l := range sorted {
		if !vc.work.step(1) {
			break
		}
		if l.From < redactedEnd {
			continue
		}
		popKept(l.From)
		inKeptLink := len(keptEnds) > 0

		addr := l.Address(md)
		t := vc.parseTarget(addr)
		if l.Kind == refs.Definition {
			norm := normalizeRefLabel(l.Words.Of(md))
			d := vc.decide(t)
			firstDef := norm != "" && !vc.seenDefs[norm]
			if norm != "" {
				vc.seenDefs[norm] = true
				if len(norm) > vc.maxSeenDefLen {
					vc.maxSeenDefLen = len(norm)
				}
			}
			switch d.action {
			case vaRedact:
				if firstDef {
					vc.redactedDefs[norm] = d.placeholder
					if len(norm) > vc.maxRedactedDefLen {
						vc.maxRedactedDefLen = len(norm)
					}
					if vc.isRedactedIssueDecision(t, d) {
						vc.redactedIssueDefs[norm] = true
					}
				}
				from, to := expandDefinitionLine(md, l.From, l.To)
				edits = append(edits, spanEdit{from, to, ""})
				redactedEnd = max(redactedEnd, to)
			case vaRewrite:
				vc.rewrittenURLs[d.url] = true
				from, to := l.Target.From, l.Target.To
				if to < len(md) && from > 0 && md[to] == '>' && md[from-1] == '<' {
					from, to = from-1, to+1
				}
				edits = append(edits, spanEdit{from, to, d.url})
			}
			continue
		}

		// User mentions [@Name](/u/ID) show the name without the profile link or ID.
		if l.Kind == refs.WordsLink && t.kind == vtUserID && !inKeptLink {
			if name, ok := mentionName(l.Words.Of(md)); ok {
				edits = append(edits, spanEdit{l.From, l.To, "@" + name})
				redactedEnd = max(redactedEnd, l.To)
				continue
			}
		}

		d := vc.decide(t)
		// Any list item beginning with a non-public issue link (or a non-public
		// issue key inside a non-rewritten link label) becomes only the placeholder.
		if !inKeptLink && (vc.isRedactedIssueDecision(t, d) || (d.action != vaRewrite && l.Kind == refs.WordsLink && vc.startsWithPrivateIssueKey(l.Words.Of(md)))) {
			if cs, qDepth, isList := lineInfo(l.From); isList && !lineDecorBroken {
				if isListItemLeadingDecor(md[cs:l.From]) {
					itemEnd := listItemEnd(md, l.To, len(md), qDepth)
					ph := d.placeholder
					if ph == "" {
						ph = visitorPlaceholderIssue
					}
					edits = append(edits, spanEdit{cs, itemEnd, visitorLink(ph)})
					redactedEnd = max(redactedEnd, itemEnd)
					continue
				}
				lineDecorBroken = true
			}
		}

		switch d.action {
		case vaKeep:
			if l.Kind == refs.WordsLink {
				keptEnds = append(keptEnds, l.To)
			}
		case vaRewrite:
			vc.rewrittenURLs[d.url] = true
			if l.Kind == refs.BracketsLink {
				edits = append(edits, spanEdit{l.From, l.To, "<" + d.url + ">"})
				redactedEnd = max(redactedEnd, l.To)
				continue
			}
			from, to := l.Target.From, l.Target.To
			if to < len(md) && from > 0 && md[to] == '>' && md[from-1] == '<' {
				from, to = from-1, to+1
			}
			edits = append(edits, spanEdit{from, to, d.url})
			if l.Kind == refs.WordsLink {
				keptEnds = append(keptEnds, l.To)
			}
		case vaRedact:
			repl := visitorLink(d.placeholder)
			if inKeptLink {
				repl = d.placeholder
			}
			edits = append(edits, spanEdit{l.From, l.To, repl})
			redactedEnd = max(redactedEnd, l.To)
		}
	}
	return applyVisitorEdits(md, edits)
}

var (
	visitorQuoteRe    = regexp.MustCompile(`^(?: {0,3}> ?)*`)
	visitorListRe     = regexp.MustCompile(`^(?:[ \t]*(?:[-+*]|[0-9]{1,9}[.)])[ \t]+)+`)
	visitorHeadingRe  = regexp.MustCompile(`^ {0,3}#{1,6}(?:\s|$)`)
	visitorFenceRe    = regexp.MustCompile("^[ \t]*(?:`{3,}|~{3,})")
	visitorThematicRe = regexp.MustCompile(`^ {0,3}(?:(?:\*[ \t]*){3,}|(?:-[ \t]*){3,}|(?:_[ \t]*){3,})$`)
	visitorCheckboxRe = regexp.MustCompile(`^\[[ xX]\](?:[ \t]+|$)`)
	visitorLinkEscRe  = regexp.MustCompile(`(?i)\\[!-/:-@\[-` + "`" + `{-~]|&(?:#[0-9]{1,7}|#x[0-9a-f]{1,6}|[a-z][a-z0-9]{1,31});`)
)

// unescapeLinkAddress leaves a target that is too long as it is: its length already decides.
func unescapeLinkAddress(s string) string {
	if len(s) > visitorMaxTarget || !strings.ContainsAny(s, `\&`) {
		return s
	}
	return visitorLinkEscRe.ReplaceAllStringFunc(s, func(tok string) string {
		if tok[0] == '\\' {
			return tok[1:]
		}
		return html.UnescapeString(tok)
	})
}

func quotePrefixDepth(prefix string) int {
	return strings.Count(prefix, ">")
}

func isListItemLeadingDecor(between string) bool {
	i := 0
	usedCheckbox := false
	for i < len(between) {
		switch between[i] {
		case ' ', '\t', '*', '_', '~', '(':
			i++
		case '[':
			if usedCheckbox {
				return false
			}
			m := visitorCheckboxRe.FindStringIndex(between[i:])
			if m == nil {
				return false
			}
			usedCheckbox = true
			i += m[1]
		default:
			return false
		}
	}
	return true
}

func listItemPrefixAt(s string, lineStart, limit int) (contentStart int, quoteDepth int, ok bool) {
	prefix := s[lineStart:limit]
	qm := visitorQuoteRe.FindStringIndex(prefix)
	qLen := 0
	if qm != nil {
		qLen = qm[1]
	}
	lm := visitorListRe.FindStringIndex(prefix[qLen:])
	if lm == nil {
		return 0, 0, false
	}
	return lineStart + qLen + lm[1], quotePrefixDepth(prefix[:qLen]), true
}

func listItemEnd(s string, from, limit, quoteDepth int) int {
	nl := strings.IndexByte(s[from:limit], '\n')
	if nl < 0 {
		return len(strings.TrimRight(s[:limit], "\r"))
	}
	end := from + nl
	for end > from && s[end-1] == '\r' {
		end--
	}
	pos := from + nl + 1
	for pos < limit {
		nextNL := strings.IndexByte(s[pos:limit], '\n')
		lineEnd := limit
		nextPos := limit
		if nextNL >= 0 {
			lineEnd = pos + nextNL
			nextPos = lineEnd + 1
		}
		line := strings.TrimRight(s[pos:lineEnd], "\r")
		if quoteDepth > 0 {
			rest := line
			matched := 0
			for matched < quoteDepth {
				trimmed := strings.TrimLeft(rest, " ")
				if len(rest)-len(trimmed) > 3 || !strings.HasPrefix(trimmed, ">") {
					break
				}
				rest = strings.TrimPrefix(trimmed, ">")
				if strings.HasPrefix(rest, " ") {
					rest = rest[1:]
				}
				matched++
			}
			if matched < quoteDepth {
				break
			}
			line = rest
		} else if strings.HasPrefix(strings.TrimLeft(line, " "), ">") {
			break
		}
		if strings.TrimSpace(line) == "" ||
			visitorListRe.MatchString(line) ||
			visitorHeadingRe.MatchString(line) ||
			visitorFenceRe.MatchString(line) ||
			visitorThematicRe.MatchString(line) ||
			strings.HasPrefix(strings.TrimLeft(line, " \t"), "|") {
			break
		}
		end = pos + len(strings.TrimRight(s[pos:lineEnd], "\r"))
		if nextNL < 0 {
			break
		}
		pos = nextPos
	}
	return end
}

func mentionName(words string) (string, bool) {
	if !strings.HasPrefix(words, "@") {
		return "", false
	}
	name := strings.TrimSpace(strings.TrimPrefix(words, "@"))
	if name == "" || strings.ContainsAny(name, "[]()\r\n") {
		return "", false
	}
	return name, true
}

func expandDefinitionLine(md string, from, to int) (int, int) {
	lineStart := strings.LastIndexByte(md[:from], '\n') + 1
	lineEnd := len(md)
	if nl := strings.IndexByte(md[to:], '\n'); nl >= 0 {
		lineEnd = to + nl
	}
	before := md[lineStart:from]
	after := md[to:lineEnd]
	if strings.Trim(before, " \t") == "" && strings.Trim(after, " \t\r") == "" {
		if lineEnd < len(md) && md[lineEnd] == '\n' {
			lineEnd++
		}
		return lineStart, lineEnd
	}
	return from, to
}

func applyVisitorEdits(s string, edits []spanEdit) string {
	if len(edits) == 0 {
		return s
	}
	slices.SortFunc(edits, func(a, b spanEdit) int {
		if a.from != b.from {
			return a.from - b.from
		}
		return b.to - a.to
	})
	var out strings.Builder
	at := 0
	for _, e := range edits {
		if e.from < at {
			continue
		}
		out.WriteString(s[at:e.from])
		out.WriteString(e.repl)
		at = e.to
	}
	out.WriteString(s[at:])
	return out.String()
}

var (
	htmlTagOpenRe = regexp.MustCompile(`(?i)^<(a|img|source|iframe|embed|object|video|audio)(?:\s(?:[^<>"']|"[^"]*"|'[^']*')*)?/?>`)
	htmlAttrRe    = regexp.MustCompile(`(?i)\s(href|src|srcset|poster|data|action|formaction)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'<>]+))`)
	htmlCloseARe  = regexp.MustCompile(`(?i)</a\s*>`)
	bareURLRe     = regexp.MustCompile(`(?i)^(?:https?://|//)[^\s<>()\[\]"',;|]+`)
	barePathRe    = regexp.MustCompile(`^/(?:(?:i|p|u|s|w)/[^\s<>()\[\]"',;|]+|(?:api|public|settings|admin|oauth|mcp|calendar|invitations|releases|downloads|uploads)(?:/[^\s<>()\[\]"',;|]*)?)`)
	issueKeyRe    = regexp.MustCompile(`^[A-Z][A-Z0-9]{1,9}-[1-9][0-9]*`)
)

// codeSignEnd returns the index right after a \x00<digits>\x00 code-span placeholder
// at s[i:], or i if none starts there.
func codeSignEnd(s string, i int) int {
	if i >= len(s) || s[i] != 0 {
		return i
	}
	j := i + 1
	for j < len(s) && s[j] >= '0' && s[j] <= '9' {
		j++
	}
	if j > i+1 && j < len(s) && s[j] == 0 {
		return j + 1
	}
	return i
}

func parseUintASCII(s string) int {
	n := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < '0' || c > '9' {
			return -1
		}
		n = n*10 + int(c-'0')
	}
	return n
}

// skipAutolink scans an angle-bracket autolink at s[i:] (where s[i] == '<')
// without scanning past whitespace, newlines, or another '<', keeping repeated
// '<' linear time.
func skipAutolink(s string, i int) int {
	for j := i + 1; j < len(s); j++ {
		switch s[j] {
		case '>':
			if j > i+1 {
				return j + 1
			}
			return -1
		case ' ', '\t', '\n', '<':
			return -1
		}
	}
	return -1
}

type proseIndex struct {
	work    *visitorWork
	textLen int
	// targetEnds[i] is where a link target that reaches i ends, and opens[i] how many "("
	// stand before i. Both are built when first needed.
	targetEnds   []int32
	opens        []int32
	brackets     []int32 // brackets[openPos] = closePos + 1 (0 = unmatched)
	parens       []int32 // parens[openPos] = closePos + 1 (0 = unmatched)
	nextNonSpace []int32 // nextNonSpace[i] = first index >= i that is not ASCII/Unicode space
	noCloseA     bool
	closeAFrom   int
	closeAEnd    int
	noAngleClose bool
	noTitleDQ    bool
	noTitleSQ    bool
	noTitleParen bool
}

func newProseIndex(text string, needSpaceJump bool) *proseIndex {
	pi := &proseIndex{textLen: len(text)}
	if strings.IndexByte(text, '[') >= 0 {
		pi.brackets = make([]int32, len(text))
		var stack []int
		for i := 0; i < len(text); {
			if end := codeSignEnd(text, i); end > i {
				i = end
				continue
			}
			if text[i] == '\\' && i+1 < len(text) {
				i += 2
				continue
			}
			switch text[i] {
			case '[':
				stack = append(stack, i)
			case ']':
				if n := len(stack); n > 0 {
					open := stack[n-1]
					stack = stack[:n-1]
					pi.brackets[open] = int32(i + 1)
				}
			}
			i++
		}
	}
	if strings.IndexByte(text, '(') >= 0 {
		pi.parens = make([]int32, len(text))
		var stack []int
		for i := 0; i < len(text); {
			if end := codeSignEnd(text, i); end > i {
				i = end
				continue
			}
			if text[i] == '\\' && i+1 < len(text) {
				i += 2
				continue
			}
			switch text[i] {
			case '(':
				stack = append(stack, i)
			case ')':
				if n := len(stack); n > 0 {
					open := stack[n-1]
					stack = stack[:n-1]
					pi.parens[open] = int32(i + 1)
				}
			}
			i++
		}
	}
	if needSpaceJump {
		pi.nextNonSpace = make([]int32, len(text)+1)
		next := int32(len(text))
		pi.nextNonSpace[len(text)] = next
		for i := len(text) - 1; i >= 0; i-- {
			b := text[i]
			if b != ' ' && b != '\t' && b != '\r' && b != '\n' {
				next = int32(i)
			}
			pi.nextNonSpace[i] = next
		}
	}
	return pi
}

func (pi *proseIndex) matchBracket(openPos, limit int) int {
	if pi == nil || openPos < 0 || openPos >= len(pi.brackets) {
		return -1
	}
	m := int(pi.brackets[openPos]) - 1
	if m < 0 || m >= limit {
		return -1
	}
	return m
}

func (pi *proseIndex) matchParen(openPos, limit int) int {
	if pi == nil || openPos < 0 || openPos >= len(pi.parens) {
		return -1
	}
	m := int(pi.parens[openPos]) - 1
	if m < 0 || m >= limit {
		return -1
	}
	return m
}

func (pi *proseIndex) findCloseA(text string, from, limit int) (int, bool) {
	if pi.noCloseA || from >= limit {
		return -1, false
	}
	if pi.closeAEnd > 0 && from < pi.closeAFrom {
		if pi.closeAEnd <= limit {
			return pi.closeAEnd, true
		}
		return -1, false
	}
	loc := htmlCloseARe.FindStringIndex(text[from:])
	if loc == nil {
		pi.noCloseA = true
		return -1, false
	}
	pi.closeAFrom = from + loc[0]
	pi.closeAEnd = from + loc[1]
	if pi.closeAEnd <= limit {
		return pi.closeAEnd, true
	}
	return -1, false
}

const (
	visitorPunctuation = "!\"#$%&'()*+,-./:;<=>?@[\\]^_`{|}~"
	visitorMaxParens   = 32
)

func visitorEscaped(s string, i int) bool {
	return s[i] == '\\' && i+1 < len(s) && strings.IndexByte(visitorPunctuation, s[i+1]) >= 0
}

func (pi *proseIndex) hasNoTitleClose(last byte) bool {
	if pi == nil {
		return false
	}
	switch last {
	case '"':
		return pi.noTitleDQ
	case '\'':
		return pi.noTitleSQ
	case ')':
		return pi.noTitleParen
	default:
		return false
	}
}

func (pi *proseIndex) setNoTitleClose(last byte) {
	if pi == nil {
		return
	}
	switch last {
	case '"':
		pi.noTitleDQ = true
	case '\'':
		pi.noTitleSQ = true
	case ')':
		pi.noTitleParen = true
	}
}

// targetEnd returns where the target that begins at from ends: at the first blank that no
// backslash takes the meaning from. It is worked out once for the whole text, so that targets
// that begin inside one another are not each walked again.
func (pi *proseIndex) targetEnd(text string, from int) int {
	if pi.targetEnds == nil {
		n := len(text)
		ends, opens := make([]int32, n+2), make([]int32, n+1)
		ends[n], ends[n+1] = int32(n), int32(n)
		for i := n - 1; i >= 0; i-- {
			switch {
			case text[i] <= ' ':
				ends[i] = int32(i)
			case text[i] == '\\' && i+1 < n:
				ends[i] = ends[i+2]
			default:
				ends[i] = ends[i+1]
			}
		}
		for i := range n {
			opens[i+1] = opens[i]
			if text[i] == '(' {
				opens[i+1]++
			}
		}
		pi.targetEnds, pi.opens = ends, opens
		pi.work.step(2 * n)
	}
	return int(pi.targetEnds[from])
}

// parseValidLinkRest parses an inline link target and optional title starting at
// '(' (s[openParen] == '('), matching internal/refs link rules: it succeeds only
// when everything after the target is whitespace, an optional valid title, and ')'.
func parseValidLinkRest(s string, openParen, limit int, pi *proseIndex) (target string, tFrom, tTo, titleFrom, titleTo, end int, hasTitle, valid bool) {
	if openParen >= limit || s[openParen] != '(' {
		return "", 0, 0, 0, 0, 0, false, false
	}
	i := openParen + 1
	if pi != nil {
		defer func() { pi.work.step(i - openParen) }()
	}
	skipSpace := func() {
		for i < limit && (s[i] == ' ' || s[i] == '\t' || s[i] == '\r' || s[i] == '\n') {
			i++
		}
	}
	skipSpace()
	if i >= limit {
		return "", 0, 0, 0, 0, 0, false, false
	}
	if s[i] == '<' {
		if pi != nil && pi.noAngleClose {
			return "", 0, 0, 0, 0, 0, false, false
		}
		i++
		tFrom = i
		for i < limit && s[i] != '>' {
			if s[i] == '<' || s[i] == '\n' {
				return "", 0, 0, 0, 0, 0, false, false
			}
			if visitorEscaped(s, i) {
				i += 2
				continue
			}
			i++
		}
		if i >= limit || s[i] != '>' {
			if pi != nil && limit == pi.textLen {
				pi.noAngleClose = true
			}
			return "", 0, 0, 0, 0, 0, false, false
		}
		tTo = i
		i++
	} else {
		tFrom = i
		depth := 0
		for i < limit && s[i] > ' ' {
			if visitorEscaped(s, i) {
				i += 2
				continue
			}
			if s[i] == '(' {
				depth++
			} else if s[i] == ')' {
				if depth == 0 {
					break
				}
				depth--
			}
			if depth > visitorMaxParens {
				return "", 0, 0, 0, 0, 0, false, false
			}
			i++
		}
		if depth > 0 {
			return "", 0, 0, 0, 0, 0, false, false
		}
		tTo = i
	}
	before := i
	skipSpace()
	if i > before && i < limit && (s[i] == '"' || s[i] == '\'' || s[i] == '(') {
		first, last := s[i], s[i]
		if first == '(' {
			last = ')'
		}
		if pi.hasNoTitleClose(last) {
			return "", 0, 0, 0, 0, 0, false, false
		}
		i++
		titleFrom = i
		for i < limit && s[i] != last {
			if visitorEscaped(s, i) {
				i += 2
				continue
			}
			if first == '(' && s[i] == '(' {
				return "", 0, 0, 0, 0, 0, false, false
			}
			i++
		}
		if i >= limit {
			if pi != nil && limit == pi.textLen {
				pi.setNoTitleClose(last)
			}
			return "", 0, 0, 0, 0, 0, false, false
		}
		titleTo = i
		hasTitle = true
		i++
		skipSpace()
	}
	if i >= limit || s[i] != ')' {
		return "", 0, 0, 0, 0, 0, false, false
	}
	return unescapeLinkAddress(s[tFrom:tTo]), tFrom, tTo, titleFrom, titleTo, i + 1, hasTitle, true
}

// extractLinkTarget parses the target of an inline link starting at '(' (s[openParen] == '('),
// using the precomputed paren match table so malformed or nested links rejected by refs.Links
// are still parsed and checked. It finds where the target ends without walking it. A target
// longer than visitorMaxTarget, or with more parentheses than a link may have, comes back as one
// to hide: targets that begin inside one another would else each be read to the same end.
func extractLinkTarget(s string, openParen, limit int, pi *proseIndex) (target string, tFrom, tTo, end int, ok bool) {
	if openParen >= limit || s[openParen] != '(' {
		return "", 0, 0, 0, false
	}
	closeParen := pi.matchParen(openParen, limit)
	if closeParen < 0 {
		return "", 0, 0, 0, false
	}
	i := openParen + 1
	for i < closeParen && (s[i] == ' ' || s[i] == '\t' || s[i] == '\r' || s[i] == '\n') {
		i++
	}
	pi.work.step(i - openParen)
	if i >= closeParen {
		return "", i, i, closeParen + 1, true
	}
	if s[i] == '<' {
		tFrom = i + 1
		j := tFrom
		for j < closeParen && s[j] != '>' {
			if s[j] == '\n' || s[j] == '<' {
				return "", 0, 0, 0, false
			}
			if s[j] == '\\' && j+1 < closeParen {
				j += 2
				continue
			}
			j++
		}
		pi.work.step(j - tFrom)
		if j >= closeParen || s[j] != '>' {
			return "", 0, 0, 0, false
		}
		tTo = j
		return unescapeLinkAddress(s[tFrom:tTo]), tFrom, tTo, closeParen + 1, true
	}
	tFrom = i
	tTo = min(pi.targetEnd(s, tFrom), closeParen)
	if tTo-tFrom > visitorMaxTarget || int(pi.opens[tTo]-pi.opens[tFrom]) > visitorMaxParens {
		return visitorHiddenTarget, tFrom, tTo, closeParen + 1, true
	}
	return unescapeLinkAddress(s[tFrom:tTo]), tFrom, tTo, closeParen + 1, true
}

func (vc *visitorContext) barePathLen(s string, i, limit int) int {
	sub := s[i:limit]
	if vc.basePath != "" && len(sub) >= len(vc.basePath) && strings.EqualFold(sub[:len(vc.basePath)], vc.basePath) {
		rest := sub[len(vc.basePath):]
		if len(rest) == 0 {
			return 0
		}
		if rest[0] == '/' {
			if m := barePathRe.FindStringIndex(rest); m != nil {
				return len(vc.basePath) + m[1]
			}
		}
	}
	if m := barePathRe.FindStringIndex(sub); m != nil {
		return m[1]
	}
	return 0
}

func (vc *visitorContext) collectProseTargets(text string, spans []string, record func(visitorTarget), addKey func(string)) {
	pi := newProseIndex(text, false)
	pi.work = vc.work

	for i := 0; i < len(text); {
		if !vc.work.step(1) {
			return
		}
		if i == 0 || text[i-1] == '\n' {
			if cs, _, isList := listItemPrefixAt(text, i, len(text)); isList {
				if key, ok := leadingCodeIssueKey(text, cs, len(text), spans, pi, 0); ok {
					addKey(key)
				}
			}
		}
		if end := codeSignEnd(text, i); end > i {
			i = end
			continue
		}
		if text[i] == '\\' && i+1 < len(text) {
			i += 2
			continue
		}
		if text[i] == '<' {
			if m := htmlTagOpenRe.FindStringSubmatchIndex(text[i:]); m != nil {
				tag := text[i : i+m[1]]
				for _, am := range htmlAttrRe.FindAllStringSubmatch(tag, -1) {
					name := strings.ToLower(am[1])
					val := am[2] + am[3] + am[4]
					for _, u := range attrURLs(name, val) {
						record(vc.parseTarget(u))
					}
				}
				i += m[1]
				continue
			}
			if end := skipAutolink(text, i); end > i {
				i = end
				continue
			}
			i++
			continue
		}
		// Collect inline link targets (including ones refused by refs.Links).
		// Only jump to the closing ')' for a valid link without a title; scan
		// link titles and invalid parenthesized text like normal prose.
		if text[i] == ']' && i+1 < len(text) && text[i+1] == '(' {
			if target, _, _, titleFrom, _, end, hasTitle, valid := parseValidLinkRest(text, i+1, len(text), pi); valid {
				record(vc.parseTarget(target))
				if hasTitle {
					i = titleFrom
				} else {
					i = end
				}
				continue
			}
			if target, _, _, _, ok := extractLinkTarget(text, i+1, len(text), pi); ok {
				record(vc.parseTarget(target))
			}
			i += 2
			continue
		}
		if bareBoundary(text, i) {
			if text[i] == 'h' || text[i] == 'H' || text[i] == '/' {
				if m := bareURLRe.FindStringIndex(text[i:]); m != nil {
					raw, _ := trimTrailingPunct(text[i : i+m[1]])
					record(vc.parseTarget(raw))
					i += len(raw)
					continue
				}
			}
			if text[i] == '/' {
				if n := vc.barePathLen(text, i, len(text)); n > 0 {
					raw, _ := trimTrailingPunct(text[i : i+n])
					record(vc.parseTarget(raw))
					i += len(raw)
					continue
				}
			}
		}
		if text[i] >= 'A' && text[i] <= 'Z' {
			if m := issueKeyRe.FindStringIndex(text[i:]); m != nil {
				end := i + m[1]
				if visitorIssueBoundary(text, i, end) {
					addKey(text[i:end])
					i = end
					continue
				}
			}
		}
		_, size := utf8.DecodeRuneInString(text[i:])
		i += size
	}
}

func leadingCodeIssueKey(text string, start, limit int, spans []string, pi *proseIndex, depth int) (string, bool) {
	if depth > visitorMaxLabelDepth {
		return "", false
	}
	i := start
	usedCheckbox := false
	for i < limit {
		switch text[i] {
		case ' ', '\t', '*', '_', '~', '(':
			i++
		case '[':
			if usedCheckbox {
				goto check
			}
			if m := visitorCheckboxRe.FindStringIndex(text[i:limit]); m != nil {
				usedCheckbox = true
				i += m[1]
				continue
			}
			goto check
		default:
			goto check
		}
	}
check:
	if i >= limit {
		return "", false
	}
	if end := codeSignEnd(text, i); end > i && end <= limit {
		idx := parseUintASCII(text[i+1 : end-1])
		if idx >= 0 && idx < len(spans) {
			inner := strings.TrimSpace(strings.Trim(spans[idx], "`"))
			if m := issueKeyRe.FindStringIndex(inner); m != nil && m[0] == 0 && m[1] == len(inner) {
				return inner, true
			}
		}
		return "", false
	}
	if text[i] == '[' || (text[i] == '!' && i+1 < limit && text[i+1] == '[') {
		openPos := i
		if text[i] == '!' {
			openPos = i + 1
		}
		if closeIdx := pi.matchBracket(openPos, limit); closeIdx >= 0 {
			return leadingCodeIssueKey(text, openPos+1, closeIdx, spans, pi, depth+1)
		}
	}
	return "", false
}

func (vc *visitorContext) leadingPrivateIssuePlaceholder(text string, start, limit int, spans []string, pi *proseIndex, depth int) (string, bool) {
	if depth > visitorMaxLabelDepth {
		return "", false
	}
	i := start
	usedCheckbox := false
	for i < limit {
		switch text[i] {
		case ' ', '\t', '*', '_', '~', '(':
			i++
		case '[':
			if usedCheckbox {
				goto check
			}
			if m := visitorCheckboxRe.FindStringIndex(text[i:limit]); m != nil {
				usedCheckbox = true
				i += m[1]
				continue
			}
			goto check
		default:
			goto check
		}
	}
check:
	if i >= limit {
		return "", false
	}
	if end := codeSignEnd(text, i); end > i && end <= limit {
		idx := parseUintASCII(text[i+1 : end-1])
		if idx >= 0 && idx < len(spans) {
			inner := strings.TrimSpace(strings.Trim(spans[idx], "`"))
			if m := issueKeyRe.FindStringIndex(inner); m != nil && m[0] == 0 && m[1] == len(inner) {
				if id, exists := vc.bareIssues[inner]; exists {
					if _, isPub := vc.publicIssuesByID[id]; !isPub {
						return visitorPlaceholderIssue, true
					}
				}
			}
		}
		return "", false
	}
	if text[i] == '[' || (text[i] == '!' && i+1 < limit && text[i+1] == '[') {
		openPos := i
		if text[i] == '!' {
			openPos = i + 1
		}
		closeIdx := pi.matchBracket(openPos, limit)
		if closeIdx >= 0 {
			after := closeIdx + 1
			if after < limit && text[after] == '(' {
				if target, _, _, _, _, _, _, valid := parseValidLinkRest(text, after, limit, pi); valid {
					t, d := vc.decideRaw(target)
					if vc.isRedactedIssueDecision(t, d) {
						return d.placeholder, true
					}
					if d.action == vaRewrite {
						return "", false
					}
					return vc.leadingPrivateIssuePlaceholder(text, openPos+1, closeIdx, spans, pi, depth+1)
				}
				if target, _, _, _, ok := extractLinkTarget(text, after, limit, pi); ok {
					t, d := vc.decideRaw(target)
					if vc.isRedactedIssueDecision(t, d) {
						return d.placeholder, true
					}
					if d.action == vaRewrite {
						return "", false
					}
				}
			}
			if after < limit && text[after] == '[' {
				refClose := pi.matchBracket(after, limit)
				if refClose >= 0 {
					rFrom, rTo := after+1, refClose
					if strings.TrimSpace(text[rFrom:rTo]) == "" {
						rFrom, rTo = openPos+1, closeIdx
					}
					if ph, isIssue, redacted, exists := vc.lookupDef(text, rFrom, rTo, spans, pi); exists {
						if redacted {
							if isIssue {
								return ph, true
							}
							return "", false
						}
						return vc.leadingPrivateIssuePlaceholder(text, openPos+1, closeIdx, spans, pi, depth+1)
					}
				}
			}
			if ph, isIssue, redacted := vc.lookupRedactedDef(text, openPos+1, closeIdx, spans, pi); redacted {
				if isIssue {
					return ph, true
				}
				return "", false
			}
			return vc.leadingPrivateIssuePlaceholder(text, openPos+1, closeIdx, spans, pi, depth+1)
		}
		return "", false
	}
	if text[i] == '<' {
		if m := htmlTagOpenRe.FindStringSubmatchIndex(text[i:limit]); m != nil {
			tagName := strings.ToLower(text[i+m[2] : i+m[3]])
			tag := text[i : i+m[1]]
			if tagName == "a" {
				for _, am := range htmlAttrRe.FindAllStringSubmatch(tag, -1) {
					if strings.EqualFold(am[1], "href") {
						val := am[2] + am[3] + am[4]
						t, d := vc.decideRaw(val)
						if vc.isRedactedIssueDecision(t, d) {
							return d.placeholder, true
						}
						if d.action == vaRewrite {
							return "", false
						}
					}
				}
				return vc.leadingPrivateIssuePlaceholder(text, i+m[1], limit, spans, pi, depth+1)
			}
		}
		if end := skipAutolink(text[0:limit], i); end > i {
			inner := text[i+1 : end-1]
			t, d := vc.decideRaw(inner)
			if vc.isRedactedIssueDecision(t, d) {
				return d.placeholder, true
			}
		}
		return "", false
	}
	if bareBoundary(text, i) {
		if text[i] == 'h' || text[i] == 'H' || text[i] == '/' {
			if m := bareURLRe.FindStringIndex(text[i:limit]); m != nil {
				raw, _ := trimTrailingPunct(text[i : i+m[1]])
				t, d := vc.decideRaw(raw)
				if vc.isRedactedIssueDecision(t, d) {
					return d.placeholder, true
				}
				return "", false
			}
		}
		if text[i] == '/' {
			if n := vc.barePathLen(text, i, limit); n > 0 {
				raw, _ := trimTrailingPunct(text[i : i+n])
				t, d := vc.decideRaw(raw)
				if vc.isRedactedIssueDecision(t, d) {
					return d.placeholder, true
				}
				return "", false
			}
		}
	}
	if text[i] >= 'A' && text[i] <= 'Z' {
		if m := issueKeyRe.FindStringIndex(text[i:limit]); m != nil {
			end := i + m[1]
			if visitorIssueBoundary(text, i, end) {
				if id, exists := vc.bareIssues[text[i:end]]; exists {
					if _, isPub := vc.publicIssuesByID[id]; !isPub {
						return visitorPlaceholderIssue, true
					}
				}
			}
		}
	}
	return "", false
}

func (vc *visitorContext) rewriteProseRange(text string, from, to, depth int, plain bool, spans []string, pi *proseIndex) string {
	var out strings.Builder
	out.Grow(to - from)

	for i := from; i < to; {
		if !vc.work.step(1) {
			break
		}
		if depth == 0 && (i == from || text[i-1] == '\n') {
			if cs, qDepth, isList := listItemPrefixAt(text, i, to); isList {
				if ph, redactItem := vc.leadingPrivateIssuePlaceholder(text, cs, to, spans, pi, 0); redactItem {
					itemEnd := listItemEnd(text, cs, to, qDepth)
					out.WriteString(text[i:cs])
					out.WriteString(placeholderFor(ph, plain))
					i = itemEnd
					continue
				}
			}
		}
		if end := codeSignEnd(text, i); end > i && end <= to {
			out.WriteString(text[i:end])
			i = end
			continue
		}
		if text[i] == '\\' && i+1 < to {
			_, size := utf8.DecodeRuneInString(text[i+1 : to])
			out.WriteString(text[i : i+1+size])
			i += 1 + size
			continue
		}
		if text[i] == '<' {
			if m := htmlTagOpenRe.FindStringSubmatchIndex(text[i:to]); m != nil {
				tagName := strings.ToLower(text[i+m[2] : i+m[3]])
				tag := text[i : i+m[1]]
				if repl, redact := vc.checkHTMLTag(tag); redact {
					if tagName == "a" {
						if closeEnd, ok := pi.findCloseA(text, i+m[1], to); ok {
							out.WriteString(placeholderFor(repl, plain))
							i = closeEnd
							continue
						}
					}
					out.WriteString(placeholderFor(repl, plain))
					i += m[1]
					continue
				}
				out.WriteString(tag)
				i += m[1]
				continue
			}
			// Leave autolinks (<https://...>, </public/...>) untouched.
			if end := skipAutolink(text[:to], i); end > i {
				out.WriteString(text[i:end])
				i = end
				continue
			}
			out.WriteByte('<')
			i++
			continue
		}
		if text[i] == '!' && i+1 < to && text[i+1] == '[' && depth < visitorMaxLabelDepth {
			if repl, next, ok := vc.handleBracket(text, i, to, true, depth, plain, spans, pi); ok {
				out.WriteString(repl)
				i = next
				continue
			}
		}
		if text[i] == '[' && depth < visitorMaxLabelDepth {
			if repl, next, ok := vc.handleBracket(text, i, to, false, depth, plain, spans, pi); ok {
				out.WriteString(repl)
				i = next
				continue
			}
		}
		if bareBoundary(text, i) {
			if text[i] == 'h' || text[i] == 'H' || text[i] == '/' {
				if m := bareURLRe.FindStringIndex(text[i:to]); m != nil {
					raw, trail := trimTrailingPunct(text[i : i+m[1]])
					_, d := vc.decideRaw(raw)
					switch d.action {
					case vaRedact:
						out.WriteString(placeholderFor(d.placeholder, plain) + trail)
					case vaRewrite:
						out.WriteString(d.url + trail)
					default:
						out.WriteString(raw + trail)
					}
					i += m[1]
					continue
				}
			}
			if text[i] == '/' {
				if n := vc.barePathLen(text, i, to); n > 0 {
					raw, trail := trimTrailingPunct(text[i : i+n])
					_, d := vc.decideRaw(raw)
					switch d.action {
					case vaRedact:
						out.WriteString(placeholderFor(d.placeholder, plain) + trail)
					case vaRewrite:
						out.WriteString(d.url + trail)
					default:
						out.WriteString(raw + trail)
					}
					i += n
					continue
				}
			}
		}
		if text[i] >= 'A' && text[i] <= 'Z' {
			if m := issueKeyRe.FindStringIndex(text[i:to]); m != nil {
				end := i + m[1]
				if visitorIssueBoundary(text, i, end) {
					key := text[i:end]
					if id, exists := vc.bareIssues[key]; exists {
						if pub, isPub := vc.publicIssuesByID[id]; isPub {
							if plain {
								out.WriteString(key)
							} else {
								out.WriteString("[" + key + "](" + pub.publicURL() + ")")
							}
						} else {
							out.WriteString(placeholderFor(visitorPlaceholderIssue, plain))
						}
						i = end
						continue
					}
					out.WriteString(key)
					i = end
					continue
				}
			}
		}
		r, size := utf8.DecodeRuneInString(text[i:to])
		out.WriteRune(r)
		i += size
	}
	return out.String()
}

func placeholderFor(text string, plain bool) string {
	if plain {
		return text
	}
	return visitorLink(text)
}

func (vc *visitorContext) handleBracket(text string, start, limit int, image bool, depth int, plain bool, spans []string, pi *proseIndex) (string, int, bool) {
	openPos := start
	if image {
		openPos = start + 1
	}
	labelStart := openPos + 1
	closeIdx := pi.matchBracket(openPos, limit)
	if closeIdx < 0 {
		return "", 0, false
	}
	after := closeIdx + 1

	// Inline link/image: [label](target) or ![alt](target).
	// Treat it as a kept/rewritten inline link only when everything after target
	// is an optional valid title followed by ')'. Filter any link title as plain
	// text; otherwise fail closed for redacted targets and fall through so the
	// label is checked as a shortcut ref and the parenthesized text as prose.
	if after < limit && text[after] == '(' {
		if target, tFrom, tTo, titleFrom, titleTo, end, hasTitle, valid := parseValidLinkRest(text, after, limit, pi); valid {
			_, d := vc.decideRaw(target)
			switch d.action {
			case vaRedact:
				return placeholderFor(d.placeholder, plain), end, true
			case vaRewrite:
				prefix := "["
				if image {
					prefix = "!["
				}
				inner := vc.rewriteProseRange(text, labelStart, closeIdx, depth+1, true, spans, pi)
				rFrom, rTo := tFrom, tTo
				if rTo < end && rFrom > after && text[rTo] == '>' && text[rFrom-1] == '<' {
					rFrom, rTo = rFrom-1, rTo+1
				}
				if hasTitle {
					title := vc.rewriteProseRange(text, titleFrom, titleTo, depth+1, true, spans, pi)
					return prefix + inner + text[closeIdx:rFrom] + d.url + text[rTo:titleFrom] + title + text[titleTo:end], end, true
				}
				return prefix + inner + text[closeIdx:rFrom] + d.url + text[rTo:end], end, true
			default:
				prefix := "["
				if image {
					prefix = "!["
				}
				inner := vc.rewriteProseRange(text, labelStart, closeIdx, depth+1, true, spans, pi)
				if hasTitle {
					title := vc.rewriteProseRange(text, titleFrom, titleTo, depth+1, true, spans, pi)
					return prefix + inner + text[closeIdx:titleFrom] + title + text[titleTo:end], end, true
				}
				return prefix + inner + text[closeIdx:end], end, true
			}
		}
		if target, _, _, end, ok := extractLinkTarget(text, after, limit, pi); ok {
			_, d := vc.decideRaw(target)
			if d.action == vaRedact {
				return placeholderFor(d.placeholder, plain), end, true
			}
		}
	}

	// Reference link/image: [label][ref] or [ref][].
	// Only consume [a][b] as a pair when b is a definition in the text; otherwise
	// let the first bracket be checked as a shortcut reference and continue at b.
	if after < limit && text[after] == '[' {
		refClose := pi.matchBracket(after, limit)
		if refClose >= 0 {
			rFrom, rTo := after+1, refClose
			if strings.TrimSpace(text[rFrom:rTo]) == "" {
				rFrom, rTo = labelStart, closeIdx
			}
			if ph, _, redacted, exists := vc.lookupDef(text, rFrom, rTo, spans, pi); exists {
				if redacted {
					return placeholderFor(ph, plain), refClose + 1, true
				}
				prefix := "["
				if image {
					prefix = "!["
				}
				inner := vc.rewriteProseRange(text, labelStart, closeIdx, depth+1, true, spans, pi)
				return prefix + inner + text[closeIdx:refClose+1], refClose + 1, true
			}
		}
	}

	// Shortcut reference link/image: [ref] or ![ref].
	// Do not skip when ':' follows (a paragraph line like "[TITLE]: more text"
	// is a shortcut reference usage), when '(' follows something that failed
	// inline-link validation (like "[TITLE](see below)"), when ']' precedes it
	// (e.g. after "[text][ext]"), or when '\\' precedes it (escaped brackets are
	// already stepped over by the loop, so "\\[ref]" is not escaped).
	if ph, _, redacted := vc.lookupRedactedDef(text, labelStart, closeIdx, spans, pi); redacted {
		return placeholderFor(ph, plain), after, true
	}
	return "", 0, false
}

func attrURLs(name, val string) []string {
	decoded := html.UnescapeString(strings.TrimSpace(val))
	if name != "srcset" {
		if decoded == "" {
			return nil
		}
		return []string{decoded}
	}
	var out []string
	for part := range strings.SplitSeq(decoded, ",") {
		fields := strings.Fields(part)
		if len(fields) > 0 {
			out = append(out, fields[0])
		}
	}
	return out
}

func (vc *visitorContext) checkHTMLTag(tag string) (string, bool) {
	for _, am := range htmlAttrRe.FindAllStringSubmatch(tag, -1) {
		name := strings.ToLower(am[1])
		val := am[2] + am[3] + am[4]
		for _, u := range attrURLs(name, val) {
			_, d := vc.decideRaw(u)
			if d.action == vaRedact {
				return d.placeholder, true
			}
		}
	}
	return "", false
}

func startsWithHTTPScheme(s string) bool {
	if len(s) >= 7 && strings.EqualFold(s[:7], "http://") {
		return true
	}
	return len(s) >= 8 && strings.EqualFold(s[:8], "https://")
}

func bareBoundary(s string, i int) bool {
	if i == 0 {
		return true
	}
	r, _ := utf8.DecodeLastRuneInString(s[:i])
	if unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("_./\\-", r) {
		return false
	}
	// Treat ':' as a boundary for prose prefixes like "Details:/p/<id>" and
	// "Details:https://<server>/...", while leaving scheme separators like "foo://".
	if r == ':' {
		rest := s[i:]
		if startsWithHTTPScheme(rest) {
			return true
		}
		return len(rest) > 0 && rest[0] == '/' && !strings.HasPrefix(rest, "//")
	}
	return true
}

func visitorIssueBoundary(s string, start, end int) bool {
	if start > 0 {
		before, _ := utf8.DecodeLastRuneInString(s[:start])
		if before == '_' || unicode.IsLetter(before) || unicode.IsDigit(before) || strings.ContainsRune("-/\\", before) {
			return false
		}
	}
	if end == len(s) {
		return true
	}
	after, size := utf8.DecodeRuneInString(s[end:])
	if after == '_' || unicode.IsLetter(after) || unicode.IsDigit(after) {
		return false
	}
	if after == '-' || after == '/' {
		next, n := utf8.DecodeRuneInString(s[end+size:])
		return n == 0 || (next != '_' && !unicode.IsLetter(next) && !unicode.IsDigit(next))
	}
	return true
}

func trimTrailingPunct(s string) (clean, trail string) {
	trimmed := strings.TrimRight(s, ".,;:!?")
	return trimmed, s[len(trimmed):]
}
