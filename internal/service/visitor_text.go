package service

import (
	"context"
	"html"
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
// visitor. Public wiki (next task) supplies pageURL, fileURL, and wikiURL; public
// release notes leave them nil so no wiki page or file is exposed.
type visitorResolver struct {
	workspaceID string
	pageURL     func(id, fragment string) (string, bool)
	fileURL     func(id string) (string, bool)
	wikiURL     func(slug, projectKey string) (string, bool)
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
	baseHost string // normalized host[:non-default-port], lowercase
	basePath string // "" or "/subpath" without trailing slash
	resolver visitorResolver

	shortLinks            map[string]string // code -> safe stored path
	publicIssuesByID      map[string]visitorPublicIssue
	publicIssuesBySlugKey map[string]visitorPublicIssue // lower(slug)+"\x00"+upper(key) -> issue
	bareIssues            map[string]string             // key -> issue ID in workspace
	publicProjects        map[string]bool
	publicReleaseProjects map[string]bool
	publicReleases        map[string]string            // release ID -> project ID
	publicReleaseBySlug   map[string]map[string]string // lower(slug)+"\x00"+upper(key) -> project ID
	publicReleaseIDBySlug map[string]visitorPublicRel
	redactedDefs          map[string]string // normalized ref label -> placeholder text
}

type visitorPublicRel struct {
	projectID string
	releaseID string
}

// filterTextForVisitor rewrites Markdown so links, images, mentions, short links,
// HTML tags, reference definitions, and bare keys pointing at anything non-public
// reveal only that sign-in is required. Both rendered pages and plain Markdown
// responses call this single function.
func (s *Service) filterTextForVisitor(ctx context.Context, q *store.Q, md string, vr visitorResolver) (string, error) {
	if md == "" {
		return "", nil
	}
	vc := newVisitorContext(s.Cfg.BaseURL, vr)
	// Strip HTML comments outside code first so nothing hidden inside or split by
	// a comment leaks or evades scanning.
	md = refs.WithoutComments(md)

	// Pass 1a: collect every candidate reference across Markdown links, short links,
	// bare URLs/paths, HTML tags, and bare issue keys.
	links := refs.Links(md)
	var shortCodes []string
	seenCodes := map[string]bool{}
	addCode := func(code string) {
		if shortCodeRe.MatchString(code) && !seenCodes[code] {
			seenCodes[code] = true
			shortCodes = append(shortCodes, code)
		}
	}

	var targets []visitorTarget
	for _, l := range links {
		t := vc.parseTarget(l.Address(md))
		targets = append(targets, t)
		if t.kind == vtShortLink {
			addCode(t.id)
		}
	}

	// Also scan outside code for bare URLs/paths, HTML tag URLs, and bare issue keys.
	var bareKeys []string
	seenBare := map[string]bool{}
	refs.OutsideCode(md, func(text string) string {
		vc.collectProseTargets(text, &targets, addCode, func(key string) {
			if !seenBare[key] {
				seenBare[key] = true
				bareKeys = append(bareKeys, key)
			}
		})
		return text
	})

	// Resolve collected short links from DB and inspect their stored targets too.
	if err := vc.loadShortLinks(ctx, q, shortCodes); err != nil {
		return "", err
	}
	for _, stored := range vc.shortLinks {
		targets = append(targets, vc.parseTarget(stored))
	}

	if err := vc.loadTargets(ctx, q, targets, bareKeys); err != nil {
		return "", err
	}

	// Pass 1b: rewrite/redact refs.Links spans and collect redacted reference definitions.
	md = vc.rewriteLinks(md, links)

	// Pass 2: outside code blocks and inline code spans, rewrite redacted reference
	// link usages, HTML tags referencing Kura, bare Kura URLs/paths, and bare issue keys.
	out := refs.OutsideCode(md, func(text string) string {
		return vc.rewriteProse(text, 0, false)
	})
	return out, nil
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
		redactedDefs:          map[string]string{},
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
		// Unparseable target that still looks like an internal path must be redacted.
		if strings.HasPrefix(norm, "/") {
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
				if len(parts) >= 5 && strings.EqualFold(parts[3], "projects") {
					return parsePublicSubpath(parts[4:], frag, issueParam)
				}
			}
		}
		return visitorTarget{kind: vtInternalPrivate}
	case "public":
		if len(parts) >= 2 && parts[1] != "" {
			return parsePublicSubpath(parts[1:], frag, issueParam)
		}
		return visitorTarget{kind: vtInternalPrivate}
	case "w":
		if len(parts) >= 3 {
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

func (vc *visitorContext) loadTargets(ctx context.Context, q *store.Q, targets []visitorTarget, bareKeys []string) error {
	var issueIDs, projIDs, relIDs []string
	type slugKeyPair struct{ slug, key string }
	var slugIssueRefs []slugKeyPair
	var slugProjKeys []slugKeyPair

	for _, t := range targets {
		switch t.kind {
		case vtIssueID:
			issueIDs = append(issueIDs, t.id)
		case vtIssueSlugRef:
			issueIDs = append(issueIDs, t.ref)
			if _, _, ok := splitKey(t.ref); ok {
				slugIssueRefs = append(slugIssueRefs, slugKeyPair{strings.ToLower(t.slug), strings.ToUpper(strings.TrimSpace(t.ref))})
			}
		case vtPublicProject:
			projIDs = append(projIDs, t.projectID)
		case vtPublicIssue:
			projIDs = append(projIDs, t.projectID)
			issueIDs = append(issueIDs, t.ref)
			if _, _, ok := splitKey(t.ref); ok {
				slugIssueRefs = append(slugIssueRefs, slugKeyPair{t.projectID, strings.ToUpper(strings.TrimSpace(t.ref))})
			}
		case vtPublicReleases:
			projIDs = append(projIDs, t.projectID)
		case vtPublicRelease:
			projIDs = append(projIDs, t.projectID)
			relIDs = append(relIDs, t.id)
		case vtProjectReleases:
			slugProjKeys = append(slugProjKeys, slugKeyPair{strings.ToLower(t.slug), strings.ToUpper(t.projectKey)})
		case vtProjectRelease:
			slugProjKeys = append(slugProjKeys, slugKeyPair{strings.ToLower(t.slug), strings.ToUpper(t.projectKey)})
			relIDs = append(relIDs, t.id)
		}
	}

	if vc.resolver.workspaceID != "" && len(bareKeys) > 0 {
		found, err := issuesByKeys(ctx, q, vc.resolver.workspaceID, bareKeys)
		if err != nil {
			return err
		}
		for k, is := range found {
			vc.bareIssues[k] = is.ID
			issueIDs = append(issueIDs, is.ID)
		}
	}

	// Load public issues by ID (deduplicated).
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
			vc.publicIssuesByID[r.ID] = r
			vc.publicIssuesBySlugKey[strings.ToLower(r.Slug)+"\x00"+strings.ToUpper(r.currentKey())] = r
			vc.publicIssuesBySlugKey[r.ProjectID+"\x00"+strings.ToUpper(r.currentKey())] = r
		}
	}

	// Load public issues referenced by /w/<slug>/issue/<key> or /public/<projectID>/issues/<key>.
	if len(slugIssueRefs) > 0 {
		keys := make([]string, 0, len(slugIssueRefs))
		for _, p := range slugIssueRefs {
			if projKey, _, ok := splitKey(p.key); ok {
				keys = append(keys, projKey)
			}
		}
		for chunk := range slices.Chunk(compactStrings(keys), maxInQuery) {
			var rows []visitorPublicIssue
			if err := q.SelectIn(ctx, &rows, `SELECT i.id, i.project_id, p.key, i.number, w.slug
				FROM issues i
				JOIN projects p ON p.id = i.project_id
				JOIN workspaces w ON w.id = p.workspace_id
				WHERE p.key IN (?) AND p.visibility = 'public' AND p.archived_at IS NULL AND i.archived_at IS NULL AND i.deleted_at IS NULL`, chunk); err != nil {
				return err
			}
			for _, r := range rows {
				vc.publicIssuesByID[r.ID] = r
				vc.publicIssuesBySlugKey[strings.ToLower(r.Slug)+"\x00"+strings.ToUpper(r.currentKey())] = r
				vc.publicIssuesBySlugKey[r.ProjectID+"\x00"+strings.ToUpper(r.currentKey())] = r
			}
			// Former keys of currently-public issues in those workspaces/projects.
			var former []struct {
				ID        string `db:"id"`
				ProjectID string `db:"project_id"`
				Key       string `db:"key"`
				Number    int64  `db:"number"`
				Slug      string `db:"slug"`
				OldKey    string `db:"old_key"`
				OldNumber int64  `db:"old_number"`
			}
			if err := q.SelectIn(ctx, &former, `SELECT i.id, i.project_id, p.key, i.number, w.slug, pk.key AS old_key, i.number AS old_number
				FROM project_keys pk
				JOIN projects p ON p.id = pk.project_id
				JOIN workspaces w ON w.id = p.workspace_id
				JOIN issues i ON i.project_id = p.id
				WHERE pk.key IN (?) AND p.visibility = 'public' AND p.archived_at IS NULL AND i.archived_at IS NULL AND i.deleted_at IS NULL`, chunk); err != nil {
				return err
			}
			for _, r := range former {
				pub := visitorPublicIssue{ID: r.ID, ProjectID: r.ProjectID, Key: r.Key, Number: r.Number, Slug: r.Slug}
				oldK := strings.ToUpper(issueKey(r.OldKey, r.OldNumber))
				vc.publicIssuesBySlugKey[strings.ToLower(r.Slug)+"\x00"+oldK] = pub
				vc.publicIssuesBySlugKey[r.ProjectID+"\x00"+oldK] = pub
			}
			var formerIssues []struct {
				ID        string `db:"id"`
				ProjectID string `db:"project_id"`
				Key       string `db:"key"`
				Number    int64  `db:"number"`
				Slug      string `db:"slug"`
				OldKey    string `db:"old_key"`
				OldNumber int64  `db:"old_number"`
			}
			if err := q.SelectIn(ctx, &formerIssues, `SELECT i.id, i.project_id, p.key, i.number, w.slug, op.key AS old_key, ik.number AS old_number
				FROM issue_keys ik
				JOIN issues i ON i.id = ik.issue_id
				JOIN projects p ON p.id = i.project_id
				JOIN projects op ON op.id = ik.project_id
				JOIN workspaces w ON w.id = p.workspace_id
				WHERE op.key IN (?) AND p.visibility = 'public' AND p.archived_at IS NULL AND i.archived_at IS NULL AND i.deleted_at IS NULL`, chunk); err != nil {
				return err
			}
			for _, r := range formerIssues {
				pub := visitorPublicIssue{ID: r.ID, ProjectID: r.ProjectID, Key: r.Key, Number: r.Number, Slug: r.Slug}
				oldK := strings.ToUpper(issueKey(r.OldKey, r.OldNumber))
				vc.publicIssuesBySlugKey[strings.ToLower(r.Slug)+"\x00"+oldK] = pub
				vc.publicIssuesBySlugKey[r.ProjectID+"\x00"+oldK] = pub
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
			if r.RelNotes {
				vc.publicReleaseProjects[r.ID] = true
			}
		}
	}

	if len(slugProjKeys) > 0 {
		var keys []string
		for _, p := range slugProjKeys {
			keys = append(keys, p.key)
		}
		for chunk := range slices.Chunk(compactStrings(keys), maxInQuery) {
			var rows []struct {
				ID   string `db:"id"`
				Key  string `db:"key"`
				Slug string `db:"slug"`
			}
			if err := q.SelectIn(ctx, &rows, `SELECT p.id, p.key, w.slug
				FROM projects p
				JOIN workspaces w ON w.id = p.workspace_id
				JOIN project_public_release_notes pprn ON pprn.project_id = p.id
				WHERE p.key IN (?) AND pprn.enabled = TRUE AND p.archived_at IS NULL`, chunk); err != nil {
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
			JOIN project_public_release_notes pprn ON pprn.project_id = p.id
			WHERE r.id IN (?) AND r.state = 'released' AND pprn.enabled = TRUE AND p.archived_at IS NULL`, chunk); err != nil {
			return err
		}
		for _, r := range rows {
			vc.publicReleases[r.ID] = r.ProjectID
			vc.publicReleaseProjects[r.ProjectID] = true
			sk := strings.ToLower(r.Slug) + "\x00" + strings.ToUpper(r.Key) + "\x00" + r.ID
			vc.publicReleaseIDBySlug[sk] = visitorPublicRel{projectID: r.ProjectID, releaseID: r.ID}
		}
	}
	return nil
}

func compactStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	slices.Sort(in)
	return slices.Compact(in)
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
		if vc.resolver.pageURL != nil {
			if u, ok := vc.resolver.pageURL(t.id, t.fragment); ok {
				return visitorDecision{action: vaRewrite, url: u}
			}
		}
		return visitorDecision{action: vaRedact, placeholder: visitorPlaceholderPage}
	case vtWorkspaceWiki:
		if vc.resolver.wikiURL != nil {
			if u, ok := vc.resolver.wikiURL(t.slug, ""); ok {
				return visitorDecision{action: vaRewrite, url: u}
			}
		}
		return visitorDecision{action: vaRedact, placeholder: visitorPlaceholderPage}
	case vtProjectWiki:
		if vc.resolver.wikiURL != nil {
			if u, ok := vc.resolver.wikiURL(t.slug, t.projectKey); ok {
				return visitorDecision{action: vaRewrite, url: u}
			}
		}
		return visitorDecision{action: vaRedact, placeholder: visitorPlaceholderPage}
	case vtPublicWiki:
		if vc.resolver.wikiURL != nil {
			if u, ok := vc.resolver.wikiURL("", t.projectID); ok {
				return visitorDecision{action: vaRewrite, url: u}
			}
		}
		return visitorDecision{action: vaRedact, placeholder: visitorPlaceholderPage}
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

func normalizeRefLabel(label string) string {
	return strings.ToLower(strings.Join(strings.Fields(label), " "))
}

type spanEdit struct {
	from, to int
	repl     string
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
	seenDef := map[string]bool{}
	redactedEnd := -1
	var keptEnds []int

	popKept := func(from int) {
		for len(keptEnds) > 0 && keptEnds[len(keptEnds)-1] <= from {
			keptEnds = keptEnds[:len(keptEnds)-1]
		}
	}

	for _, l := range sorted {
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
			firstDef := norm != "" && !seenDef[norm]
			if norm != "" {
				seenDef[norm] = true
			}
			switch d.action {
			case vaRedact:
				if firstDef {
					vc.redactedDefs[norm] = d.placeholder
				}
				from, to := expandDefinitionLine(md, l.From, l.To)
				edits = append(edits, spanEdit{from, to, ""})
				redactedEnd = max(redactedEnd, to)
			case vaRewrite:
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
		switch d.action {
		case vaKeep:
			if l.Kind == refs.WordsLink {
				keptEnds = append(keptEnds, l.To)
			}
		case vaRewrite:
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
	codeSignRe    = regexp.MustCompile("^\x00[0-9]+\x00")
	bareURLRe     = regexp.MustCompile(`(?i)^(?:https?://|//)[^\s<>()\[\]"',;|]+`)
	barePathRe    = regexp.MustCompile(`^/(?:(?:i|p|u|s|w)/[^\s<>()\[\]"',;|]+|(?:api|public|settings|admin|oauth|mcp|calendar|invitations|releases|downloads|uploads)(?:/[^\s<>()\[\]"',;|]*)?)`)
	issueKeyRe    = regexp.MustCompile(`^[A-Z][A-Z0-9]{1,9}-[1-9][0-9]*`)
)

func (vc *visitorContext) collectProseTargets(text string, targets *[]visitorTarget, addCode func(string), addKey func(string)) {
	for i := 0; i < len(text); {
		if m := codeSignRe.FindStringIndex(text[i:]); m != nil {
			i += m[1]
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
						t := vc.parseTarget(u)
						*targets = append(*targets, t)
						if t.kind == vtShortLink {
							addCode(t.id)
						}
					}
				}
				i += m[1]
				continue
			}
			// Skip autolinks (<...>).
			if end := strings.IndexByte(text[i:], '>'); end > 0 && !strings.ContainsAny(text[i:i+end], " \t\n<") {
				i += end + 1
				continue
			}
			i++
			continue
		}
		// Skip inline link target ](...) so targets already rewritten in Pass 1 are untouched.
		if strings.HasPrefix(text[i:], "](") {
			if end := skipParenTarget(text, i+2); end > i {
				i = end
				continue
			}
		}
		if bareBoundary(text, i) {
			if m := bareURLRe.FindStringIndex(text[i:]); m != nil {
				raw, _ := trimTrailingPunct(text[i : i+m[1]])
				t := vc.parseTarget(raw)
				*targets = append(*targets, t)
				if t.kind == vtShortLink {
					addCode(t.id)
				}
				i += len(raw)
				continue
			}
			if m := barePathRe.FindStringIndex(text[i:]); m != nil {
				raw, _ := trimTrailingPunct(text[i : i+m[1]])
				t := vc.parseTarget(raw)
				*targets = append(*targets, t)
				if t.kind == vtShortLink {
					addCode(t.id)
				}
				i += len(raw)
				continue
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

func (vc *visitorContext) rewriteProse(text string, depth int, plain bool) string {
	var out strings.Builder
	out.Grow(len(text))
	for i := 0; i < len(text); {
		if m := codeSignRe.FindStringIndex(text[i:]); m != nil {
			out.WriteString(text[i : i+m[1]])
			i += m[1]
			continue
		}
		if text[i] == '\\' && i+1 < len(text) {
			out.WriteString(text[i : i+2])
			i += 2
			continue
		}
		if text[i] == '<' {
			if m := htmlTagOpenRe.FindStringSubmatchIndex(text[i:]); m != nil {
				tagName := strings.ToLower(text[i+m[2] : i+m[3]])
				tag := text[i : i+m[1]]
				if repl, redact := vc.checkHTMLTag(tag); redact {
					if tagName == "a" {
						if closeLoc := htmlCloseARe.FindStringIndex(text[i+m[1]:]); closeLoc != nil {
							out.WriteString(placeholderFor(repl, plain))
							i += m[1] + closeLoc[1]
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
			if end := strings.IndexByte(text[i:], '>'); end > 0 && !strings.ContainsAny(text[i:i+end], " \t\n<") {
				out.WriteString(text[i : i+end+1])
				i += end + 1
				continue
			}
			out.WriteByte('<')
			i++
			continue
		}
		if text[i] == '!' && i+1 < len(text) && text[i+1] == '[' && depth < visitorMaxLabelDepth {
			if repl, next, ok := vc.handleBracket(text, i, true, depth, plain); ok {
				out.WriteString(repl)
				i = next
				continue
			}
		}
		if text[i] == '[' && depth < visitorMaxLabelDepth {
			if repl, next, ok := vc.handleBracket(text, i, false, depth, plain); ok {
				out.WriteString(repl)
				i = next
				continue
			}
		}
		if bareBoundary(text, i) {
			if m := bareURLRe.FindStringIndex(text[i:]); m != nil {
				raw, trail := trimTrailingPunct(text[i : i+m[1]])
				t := vc.parseTarget(raw)
				d := vc.decide(t)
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
			if m := barePathRe.FindStringIndex(text[i:]); m != nil {
				raw, trail := trimTrailingPunct(text[i : i+m[1]])
				t := vc.parseTarget(raw)
				d := vc.decide(t)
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
		if text[i] >= 'A' && text[i] <= 'Z' {
			if m := issueKeyRe.FindStringIndex(text[i:]); m != nil {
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
		r, size := utf8.DecodeRuneInString(text[i:])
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

func (vc *visitorContext) handleBracket(text string, start int, image bool, depth int, plain bool) (string, int, bool) {
	openLen := 1
	if image {
		openLen = 2
	}
	labelStart := start + openLen
	closeIdx := matchingBracket(text, labelStart)
	if closeIdx < 0 {
		return "", 0, false
	}
	label := text[labelStart:closeIdx]
	after := closeIdx + 1

	// Inline link/image: [label](target) or ![alt](target) — Pass 1 already handled
	// Kura targets, so keep target verbatim and sanitize label as plain text.
	if after < len(text) && text[after] == '(' {
		if end := skipParenTarget(text, after+1); end > after {
			prefix := "["
			if image {
				prefix = "!["
			}
			inner := vc.rewriteProse(label, depth+1, true)
			return prefix + inner + text[closeIdx:end], end, true
		}
	}

	// Reference link/image: [label][ref] or [ref][]
	if after < len(text) && text[after] == '[' {
		refClose := matchingBracket(text, after+1)
		if refClose >= 0 {
			ref := text[after+1 : refClose]
			if strings.TrimSpace(ref) == "" {
				ref = label
			}
			if ph, redacted := vc.redactedDefs[normalizeRefLabel(ref)]; redacted {
				return placeholderFor(ph, plain), refClose + 1, true
			}
			prefix := "["
			if image {
				prefix = "!["
			}
			inner := vc.rewriteProse(label, depth+1, true)
			return prefix + inner + text[closeIdx:refClose+1], refClose + 1, true
		}
	}

	// Shortcut reference link/image: [ref] or ![ref]
	if (start == 0 || (text[start-1] != ']' && text[start-1] != '\\')) &&
		(after >= len(text) || (text[after] != '(' && text[after] != '[' && text[after] != ':')) {
		if ph, redacted := vc.redactedDefs[normalizeRefLabel(label)]; redacted {
			return placeholderFor(ph, plain), after, true
		}
	}
	return "", 0, false
}

func matchingBracket(s string, start int) int {
	depth := 1
	for i := start; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			continue
		}
		if m := codeSignRe.FindStringIndex(s[i:]); m != nil {
			i += m[1] - 1
			continue
		}
		switch s[i] {
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func skipParenTarget(s string, start int) int {
	depth := 0
	for i := start; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			continue
		}
		switch s[i] {
		case '(':
			depth++
		case ')':
			if depth == 0 {
				return i + 1
			}
			depth--
		case '\n':
			return -1
		}
	}
	return -1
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
			d := vc.decide(vc.parseTarget(u))
			if d.action == vaRedact {
				return d.placeholder, true
			}
		}
	}
	return "", false
}

func bareBoundary(s string, i int) bool {
	if i == 0 {
		return true
	}
	r, _ := utf8.DecodeLastRuneInString(s[:i])
	if unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("_./\\-", r) {
		return false
	}
	// Avoid matching the path part of an external URL like https://example.com/p/123.
	if r == ':' {
		return false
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
