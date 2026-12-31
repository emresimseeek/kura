package service

import (
	"context"
	"crypto/rand"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/emresimseeek/kura/internal/store"
)

const (
	shortCodeLen         = 7
	shortCodeAlphabet    = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	shortCodeMaxByte     = 248 // 62 * 4: largest multiple of 62 <= 256 for unbiased sampling.
	maxShortLinkPath     = 2048
	maxShortLinksPerHour = 120
	maxShortLinkRetries  = 16
)

var shortCodeRe = regexp.MustCompile(`^[A-Za-z0-9]{7}$`)

// ShortLinkInput names a Kura path to shorten.
type ShortLinkInput struct {
	Path string `json:"path" doc:"Path of a Kura page on this server"`
}

// ShortLink is a reusable short code and its absolute URL on this server.
type ShortLink struct {
	Code string `json:"code"`
	URL  string `json:"url"`
}

// newShortCode returns 7 random ASCII letters and digits without modulo bias.
func newShortCode() (string, error) {
	out := make([]byte, shortCodeLen)
	buf := make([]byte, shortCodeLen*2)
	filled := 0
	for filled < shortCodeLen {
		if _, err := rand.Read(buf); err != nil {
			return "", err
		}
		for _, b := range buf {
			if b >= shortCodeMaxByte {
				continue
			}
			out[filled] = shortCodeAlphabet[b%byte(len(shortCodeAlphabet))]
			filled++
			if filled == shortCodeLen {
				break
			}
		}
	}
	return string(out), nil
}

func (s *Service) shortLinkURL(code string) string {
	return strings.TrimSuffix(s.Cfg.BaseURL, "/") + "/s/" + code
}

// CreateShortLink stores (or reuses) a 7-character short code for an allowed
// Kura page path that the caller can read.
func (s *Service) CreateShortLink(ctx context.Context, a Actor, raw string) (ShortLink, error) {
	if a.UserID == "" {
		return ShortLink{}, errSignIn
	}
	if err := a.mayKeep(); err != nil {
		return ShortLink{}, err
	}
	rawPath, rawQuery, err := parseRawShortLink(raw)
	if err != nil {
		return ShortLink{}, err
	}
	parts := strings.Split(strings.TrimPrefix(rawPath, "/"), "/")
	q := s.DB.Q()
	canonical, err := s.canonicalShortPath(ctx, q, a, parts, rawQuery)
	if err != nil {
		return ShortLink{}, err
	}
	if !isSafeShortLinkPath(canonical) {
		return ShortLink{}, invalid("Use a path of this Kura")
	}

	// Asking again for an existing link returns the same code without using the hourly limit.
	var existing string
	if err := q.Get(ctx, &existing, `SELECT code FROM short_links WHERE path = ?`, canonical); err == nil {
		return ShortLink{Code: existing, URL: s.shortLinkURL(existing)}, nil
	} else if !store.NotFound(err) {
		return ShortLink{}, err
	}

	limitKey := "short-link:" + firstNonEmpty(a.AgentID, a.UserID)
	undo, err := s.shortLinks.takeAt(s.clock(), limit{key: limitKey, max: maxShortLinksPerHour})
	if err != nil {
		return ShortLink{}, err
	}
	now := s.clock().UnixMilli()
	for range maxShortLinkRetries {
		code, err := newShortCode()
		if err != nil {
			undo()
			return ShortLink{}, err
		}
		// ON CONFLICT DO NOTHING avoids aborting a PostgreSQL transaction on either code or path races.
		if err := q.Exec(ctx, `INSERT INTO short_links (code, path, created_by, created_at) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING`,
			code, canonical, optional(a.UserID), now); err != nil {
			undo()
			return ShortLink{}, err
		}
		var stored string
		if err := q.Get(ctx, &stored, `SELECT code FROM short_links WHERE path = ?`, canonical); err == nil {
			if stored != code {
				// Another caller raced and won the unique path row.
				undo()
			}
			return ShortLink{Code: stored, URL: s.shortLinkURL(stored)}, nil
		} else if !store.NotFound(err) {
			undo()
			return ShortLink{}, err
		}
		// Our random code collided with another path; try a new code.
	}
	undo()
	return ShortLink{}, fail(http.StatusServiceUnavailable, "busy", "Could not allocate a short link. Try again")
}

// ResolveShortLink returns the safe relative redirect target for code, or ok=false
// when code is malformed, unknown, its stored row is not a safe Kura path, or the
// path says names of a screen that the caller may not read. Without an account a
// has only the address of the caller, which the limit of the public screens counts.
// Nobody is told a workspace, project or number that they cannot read.
func (s *Service) ResolveShortLink(ctx context.Context, a Actor, code string) (target string, ok bool, err error) {
	if !shortCodeRe.MatchString(code) {
		return "", false, nil
	}
	if a.UserID == "" {
		if err := s.takePublicReadLimit(a.IP); err != nil {
			return "", false, err
		}
	}
	q := s.DB.Q()
	var stored string
	if err := q.Get(ctx, &stored, `SELECT path FROM short_links WHERE code = ?`, code); store.NotFound(err) {
		return "", false, nil
	} else if err != nil {
		return "", false, err
	}
	if !isSafeShortLinkPath(stored) {
		s.Log.Warn("ignoring unsafe short link path", "code", code)
		return "", false, nil
	}
	if a.UserID == "" {
		target, err := s.shortLinkForVisitor(ctx, q, code, stored)
		return target, err == nil, err
	}
	followed, readable, err := s.followShortPath(ctx, q, a, stored)
	if err != nil {
		return "", false, err
	}
	if !readable {
		return shortLinkForOutsider(ctx, q, stored)
	}
	stored = followed
	switch {
	case strings.HasPrefix(stored, "/i/"):
		id := strings.TrimPrefix(stored, "/i/")
		var row struct {
			Slug   string `db:"slug"`
			Key    string `db:"key"`
			Number int64  `db:"number"`
		}
		err := q.Get(ctx, &row, `SELECT w.slug, p.key, i.number
			FROM issues i
			JOIN projects p ON p.id = i.project_id
			JOIN workspaces w ON w.id = p.workspace_id
			WHERE i.id = ? AND i.deleted_at IS NULL`, id)
		if err == nil {
			target = "/w/" + row.Slug + "/issue/" + row.Key + "-" + strconv.FormatInt(row.Number, 10)
		} else if store.NotFound(err) {
			target = stored
		} else {
			return "", false, err
		}
	case strings.HasPrefix(stored, "/p/"):
		id := strings.TrimPrefix(stored, "/p/")
		var row struct {
			Slug       string `db:"slug"`
			ProjectKey string `db:"project_key"`
		}
		err := q.Get(ctx, &row, `SELECT w.slug, COALESCE(p.key, '') AS project_key
			FROM pages pg
			JOIN spaces sp ON sp.id = pg.space_id
			JOIN workspaces w ON w.id = sp.workspace_id
			LEFT JOIN projects p ON p.id = sp.project_id
			WHERE pg.id = ? AND pg.deleted_at IS NULL`, id)
		if err == nil {
			if row.ProjectKey != "" {
				target = "/w/" + row.Slug + "/p/" + row.ProjectKey + "/wiki/" + id
			} else {
				target = "/w/" + row.Slug + "/wiki/" + id
			}
		} else if store.NotFound(err) {
			target = stored
		} else {
			return "", false, err
		}
	default:
		target = stored
	}
	if !isSafeShortLinkPath(target) {
		s.Log.Warn("ignoring unsafe resolved short link target", "code", code)
		return "", false, nil
	}
	return target, true, nil
}

// followShortPath is the stored path of a short link as a may follow it, or
// ok=false when a may not read its screen. The checks are those that making the
// link ran. A parameter that names nothing a can read is left out.
func (s *Service) followShortPath(ctx context.Context, q *store.Q, a Actor, stored string) (target string, ok bool, err error) {
	path, rawQuery, _ := strings.Cut(stored, "?")
	query, err := url.ParseQuery(rawQuery)
	if err != nil {
		return "", false, nil
	}
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	reads := func(query url.Values) (bool, error) {
		_, err := s.canonicalShortPath(ctx, q, a, parts, query)
		if status, _, _ := StatusOf(err); err != nil && status >= http.StatusInternalServerError {
			return false, err
		}
		return err == nil, nil
	}
	if ok, err := reads(query); ok || err != nil {
		return stored, ok, err
	}
	if ok, err := reads(nil); !ok || err != nil {
		return "", false, err
	}
	kept := url.Values{}
	// In sorted order a project is there before the template that is looked up in it.
	for _, name := range slices.Sorted(maps.Keys(query)) {
		kept[name] = query[name]
		ok, err := reads(kept)
		if err != nil {
			return "", false, err
		}
		if !ok {
			delete(kept, name)
		}
	}
	return joinQuery(path, kept), true, nil
}

func parseRawShortLink(raw string) (rawPath string, rawQuery url.Values, err error) {
	if raw == "" {
		return "", nil, invalid("Path is required")
	}
	if len(raw) > maxShortLinkPath {
		return "", nil, invalid("The path is too long")
	}
	if !utf8.ValidString(raw) || strings.ContainsRune(raw, '\\') {
		return "", nil, invalid("Use a path of this Kura")
	}
	for i := range len(raw) {
		if raw[i] < 0x20 || raw[i] == 0x7f {
			return "", nil, invalid("Use a path of this Kura")
		}
	}
	// Fragments are never stored so browsers carry over the fragment from /s/<code>#<heading>.
	raw, _, _ = strings.Cut(raw, "#")
	if !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") {
		return "", nil, invalid("Use a path of this Kura")
	}
	pathPart, queryPart, hasQuery := strings.Cut(raw, "?")
	if strings.Contains(pathPart, "//") || strings.Contains(pathPart, "%") {
		return "", nil, invalid("Use a path of this Kura")
	}
	if len(pathPart) > 1 {
		pathPart = strings.TrimSuffix(pathPart, "/")
	}
	if pathPart == "/" {
		return "", nil, invalid("Use a path of this Kura")
	}
	for _, seg := range strings.Split(strings.TrimPrefix(pathPart, "/"), "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", nil, invalid("Use a path of this Kura")
		}
	}
	if hasQuery && queryPart != "" {
		parsed, err := url.ParseQuery(queryPart)
		if err != nil {
			return "", nil, invalid("Use a path of this Kura")
		}
		for k, vals := range parsed {
			if !isCleanText(k) {
				return "", nil, invalid("Use a path of this Kura")
			}
			for _, v := range vals {
				if !isCleanText(v) {
					return "", nil, invalid("Use a path of this Kura")
				}
			}
		}
		rawQuery = parsed
	}
	return pathPart, rawQuery, nil
}

func isCleanText(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for i := range len(s) {
		if s[i] < 0x20 || s[i] == 0x7f {
			return false
		}
	}
	return true
}

func firstQueryValue(values url.Values, name string) string {
	for _, v := range values[name] {
		if v != "" {
			return v
		}
	}
	return ""
}

func (s *Service) workspaceBySlug(ctx context.Context, q *store.Q, a Actor, slug string) (Workspace, string, error) {
	var id string
	if err := q.Get(ctx, &id, `SELECT id FROM workspaces WHERE slug = ?`, slug); err != nil {
		return Workspace{}, "", orNotFound(err)
	}
	role, err := s.workspaceRole(ctx, q, a, id, canRead)
	if err != nil {
		return Workspace{}, "", err
	}
	return Workspace{ID: id, Slug: slug}, role, nil
}

func (s *Service) projectByKeyOrID(ctx context.Context, q *store.Q, a Actor, wsID, ref string, allowID bool) (Project, error) {
	if a.UserID == "" {
		return Project{}, errSignIn
	}
	if !a.allows(ScopeRead) {
		return Project{}, errForbidden
	}
	upper := strings.ToUpper(ref)
	var ids []string
	var err error
	if allowID {
		err = q.Select(ctx, &ids, `SELECT p.id FROM projects p `+projectJoins+`
			WHERE p.workspace_id = ? AND `+levelSQL+` > 0
			AND (p.id = ? OR p.key = ? OR p.id IN (SELECT k.project_id FROM project_keys k WHERE k.workspace_id = p.workspace_id AND k.key = ?))
			ORDER BY CASE WHEN p.id = ? THEN 0 WHEN p.key = ? THEN 1 ELSE 2 END`,
			a.UserID, wsID, ref, upper, upper, ref, upper)
	} else {
		err = q.Select(ctx, &ids, `SELECT p.id FROM projects p `+projectJoins+`
			WHERE p.workspace_id = ? AND `+levelSQL+` > 0
			AND (p.key = ? OR p.id IN (SELECT k.project_id FROM project_keys k WHERE k.workspace_id = p.workspace_id AND k.key = ?))
			ORDER BY CASE WHEN p.key = ? THEN 0 ELSE 1 END`,
			a.UserID, wsID, upper, upper, upper)
	}
	if err != nil {
		return Project{}, err
	}
	for _, id := range ids {
		if a.reaches(id) {
			acc, err := s.anyProject(ctx, q, a, id, canRead)
			if err != nil {
				return Project{}, err
			}
			return acc.Project, nil
		}
	}
	return Project{}, errNotFound
}

func (s *Service) canonicalShortPath(ctx context.Context, q *store.Q, a Actor, parts []string, query url.Values) (string, error) {
	switch parts[0] {
	case "i":
		if len(parts) != 2 {
			return "", invalid("Use a path of this Kura")
		}
		is, _, err := s.issue(ctx, q, a, parts[1], canRead)
		if err != nil {
			return "", err
		}
		return "/i/" + is.ID, nil

	case "p":
		if len(parts) != 2 {
			return "", invalid("Use a path of this Kura")
		}
		pg, _, err := s.page(ctx, q, a, parts[1], canRead)
		if err != nil {
			return "", err
		}
		return "/p/" + pg.ID, nil

	case "w":
		if len(parts) < 3 {
			return "", invalid("Use a path of this Kura")
		}
		ws, role, err := s.workspaceBySlug(ctx, q, a, parts[1])
		if err != nil {
			return "", err
		}
		switch parts[2] {
		case "issue":
			if len(parts) != 4 {
				return "", invalid("Use a path of this Kura")
			}
			scoped := a
			scoped.WorkspaceID = ws.ID
			is, acc, err := s.issue(ctx, q, scoped, parts[3], canRead)
			if err != nil {
				return "", err
			}
			if acc.Project.WorkspaceID != ws.ID {
				return "", errNotFound
			}
			return "/i/" + is.ID, nil

		case "wiki":
			if len(parts) == 3 {
				if _, err := s.shared(ctx, q, a, ws.ID, canRead); err != nil {
					return "", err
				}
				return "/w/" + ws.Slug + "/wiki", nil
			}
			if len(parts) != 4 {
				return "", invalid("Use a path of this Kura")
			}
			pg, sp, err := s.page(ctx, q, a, parts[3], canRead)
			if err != nil {
				return "", err
			}
			if sp.WorkspaceID != ws.ID || sp.ProjectID != nil {
				return "", errNotFound
			}
			return "/p/" + pg.ID, nil

		case "conversations":
			if len(parts) != 3 {
				return "", invalid("Use a path of this Kura")
			}
			return s.canonicalConversationsPath(ctx, q, a, ws, role, query)

		case "new":
			if len(parts) != 3 {
				return "", invalid("Use a path of this Kura")
			}
			return s.canonicalNewIssuePath(ctx, q, a, ws, query)

		case "p":
			if len(parts) < 5 {
				return "", invalid("Use a path of this Kura")
			}
			p, err := s.projectByKeyOrID(ctx, q, a, ws.ID, parts[3], false)
			if err != nil {
				return "", err
			}
			switch parts[4] {
			case "wiki":
				if len(parts) == 5 {
					return "/w/" + ws.Slug + "/p/" + p.Key + "/wiki", nil
				}
				if len(parts) != 6 {
					return "", invalid("Use a path of this Kura")
				}
				pg, sp, err := s.page(ctx, q, a, parts[5], canRead)
				if err != nil {
					return "", err
				}
				if sp.WorkspaceID != ws.ID || deref(sp.ProjectID) != p.ID {
					return "", errNotFound
				}
				return "/p/" + pg.ID, nil

			case "releases":
				if len(parts) == 5 {
					return withOptionalIssueQuery(ctx, s, q, a, ws.ID, "/w/"+ws.Slug+"/p/"+p.Key+"/releases", query)
				}
				if len(parts) != 6 {
					return "", invalid("Use a path of this Kura")
				}
				rel, _, err := s.release(ctx, q, a, parts[5], canRead)
				if err != nil {
					return "", err
				}
				if rel.ProjectID != p.ID {
					return "", errNotFound
				}
				return "/w/" + ws.Slug + "/p/" + p.Key + "/releases/" + rel.ID, nil

			case "board", "list", "backlog", "calendar", "timeline":
				if len(parts) != 5 {
					return "", invalid("Use a path of this Kura")
				}
				return withProjectViewQuery(ctx, s, q, a, ws.ID, "/w/"+ws.Slug+"/p/"+p.Key+"/"+parts[4], query, true)

			case "sprints", "reports":
				if len(parts) != 5 {
					return "", invalid("Use a path of this Kura")
				}
				return withOptionalIssueQuery(ctx, s, q, a, ws.ID, "/w/"+ws.Slug+"/p/"+p.Key+"/"+parts[4], query)
			}
		}
	}
	return "", invalid("Use a path of this Kura")
}

func withOptionalIssueQuery(ctx context.Context, s *Service, q *store.Q, a Actor, wsID, base string, query url.Values) (string, error) {
	return withProjectViewQuery(ctx, s, q, a, wsID, base, query, false)
}

func withProjectViewQuery(ctx context.Context, s *Service, q *store.Q, a Actor, wsID, base string, query url.Values, allowFilters bool) (string, error) {
	kept := url.Values{}
	if allowFilters {
		if f := firstQueryValue(query, "filters"); f != "" {
			kept.Set("filters", f)
		}
	}
	if issueRef := firstQueryValue(query, "issue"); issueRef != "" {
		scoped := a
		scoped.WorkspaceID = wsID
		is, acc, err := s.issue(ctx, q, scoped, issueRef, canRead)
		if err != nil {
			return "", err
		}
		if acc.Project.WorkspaceID != wsID {
			return "", errNotFound
		}
		kept.Set("issue", is.Key)
	}
	return joinQuery(base, kept), nil
}

func (s *Service) canonicalConversationsPath(ctx context.Context, q *store.Q, a Actor, ws Workspace, role string, query url.Values) (string, error) {
	kept := url.Values{}
	if tab := firstQueryValue(query, "tab"); tab != "" {
		if !oneOf(tab, ConversationTabYou, ConversationTabOthers, ConversationTabFinished, ConversationTabAll) {
			return "", invalid("Use a path of this Kura")
		}
		if tab == ConversationTabAll && !readsAllConversations(a, role) {
			return "", errNotFound
		}
		if tab != ConversationTabYou {
			kept.Set("tab", tab)
		}
	}
	if id := firstQueryValue(query, "id"); id != "" {
		if strings.HasPrefix(id, "m:") {
			page, err := s.ConversationMessages(ctx, a, id, "", 1)
			if err != nil {
				return "", err
			}
			var projWS string
			if err := q.Get(ctx, &projWS, `SELECT workspace_id FROM projects WHERE id = ?`, page.ProjectID); err != nil {
				return "", orNotFound(err)
			}
			if projWS != ws.ID {
				return "", errNotFound
			}
		} else {
			qx, err := s.Question(ctx, a, id)
			if err != nil {
				return "", err
			}
			var projID string
			if qx.IssueID != nil {
				if projID, err = projectOf(ctx, q, "issues", *qx.IssueID); err != nil {
					return "", err
				}
			} else if qx.ProjectID != nil {
				projID = *qx.ProjectID
			} else {
				return "", errNotFound
			}
			var projWS string
			if err := q.Get(ctx, &projWS, `SELECT workspace_id FROM projects WHERE id = ?`, projID); err != nil {
				return "", orNotFound(err)
			}
			if projWS != ws.ID {
				return "", errNotFound
			}
		}
		kept.Set("id", id)
	}
	if projRef := firstQueryValue(query, "project"); projRef != "" {
		p, err := s.projectByKeyOrID(ctx, q, a, ws.ID, projRef, true)
		if err != nil {
			return "", err
		}
		kept.Set("project", p.ID)
	}
	for _, key := range []string{"with", "from", "to"} {
		if userID := firstQueryValue(query, key); userID != "" {
			var n int
			if err := q.Get(ctx, &n, `SELECT COUNT(*) FROM workspace_members WHERE workspace_id = ? AND user_id = ?`, ws.ID, userID); err != nil {
				return "", err
			}
			if n == 0 {
				return "", errNotFound
			}
			kept.Set(key, userID)
		}
	}
	return joinQuery("/w/"+ws.Slug+"/conversations", kept), nil
}

func (s *Service) canonicalNewIssuePath(ctx context.Context, q *store.Q, a Actor, ws Workspace, query url.Values) (string, error) {
	kept := url.Values{}
	var p Project
	if projRef := firstQueryValue(query, "project"); projRef != "" {
		var err error
		if p, err = s.projectByKeyOrID(ctx, q, a, ws.ID, projRef, true); err != nil {
			return "", err
		}
		kept.Set("project", p.Key)
	}
	if tplRef := firstQueryValue(query, "template"); tplRef != "" {
		if p.ID == "" {
			return "", invalid("Use a path of this Kura")
		}
		var tplID string
		err := q.Get(ctx, &tplID, `SELECT id FROM issue_templates WHERE project_id = ? AND (id = ? OR name_key = ?)
			ORDER BY CASE WHEN id = ? THEN 0 ELSE 1 END LIMIT 1`, p.ID, tplRef, store.Normalize(tplRef), tplRef)
		if err != nil {
			return "", orNotFound(err)
		}
		kept.Set("template", tplID)
	}
	return joinQuery("/w/"+ws.Slug+"/new", kept), nil
}

func joinQuery(base string, values url.Values) string {
	if len(values) == 0 {
		return base
	}
	return base + "?" + values.Encode()
}

// isSafeShortLinkPath verifies that a stored or resolved target is strictly a
// relative path belonging to an allowed Kura screen, with no host, scheme,
// backslash, fragment, traversal, control character, or encoded separator.
func isSafeShortLinkPath(p string) bool {
	if p == "" || len(p) > maxShortLinkPath || !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") {
		return false
	}
	if strings.ContainsAny(p, "\\#") || !isCleanText(p) {
		return false
	}
	rawPath, rawQuery, _ := strings.Cut(p, "?")
	if strings.Contains(rawPath, "//") || strings.Contains(rawPath, "%") || (len(rawPath) > 1 && strings.HasSuffix(rawPath, "/")) {
		return false
	}
	if rawQuery != "" {
		if _, err := url.ParseQuery(rawQuery); err != nil {
			return false
		}
	}
	parts := strings.Split(strings.TrimPrefix(rawPath, "/"), "/")
	if len(parts) < 2 {
		return false
	}
	for _, seg := range parts {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	switch parts[0] {
	case "i", "p":
		return len(parts) == 2 && rawQuery == ""
	case "w":
		if len(parts) < 3 {
			return false
		}
		switch parts[2] {
		case "issue":
			return len(parts) == 4 && rawQuery == ""
		case "wiki":
			return (len(parts) == 3 || len(parts) == 4) && rawQuery == ""
		case "conversations", "new":
			return len(parts) == 3
		case "p":
			if len(parts) < 5 {
				return false
			}
			switch parts[4] {
			case "wiki", "releases":
				return (len(parts) == 5 || len(parts) == 6) && rawQuery == "" || (parts[4] == "releases" && len(parts) == 5)
			case "board", "list", "backlog", "calendar", "timeline", "sprints", "reports":
				return len(parts) == 5
			}
		}
	}
	return false
}
