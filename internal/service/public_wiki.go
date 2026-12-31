package service

import (
	"context"
	"io"
	"maps"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/emresimseeek/kura/internal/files"
	"github.com/emresimseeek/kura/internal/refs"
	"github.com/emresimseeek/kura/internal/store"
)

// SpaceInput changes settings on a wiki space.
type SpaceInput struct {
	PublicWiki *bool `json:"public_wiki,omitempty" doc:"Makes published pages readable without sign-in. Only a signed-in person who manages the wiki changes it"`
}

// PublicSpace identifies a wiki space whose public switch is on.
type PublicSpace struct {
	ID          string  `db:"id" json:"id"`
	WorkspaceID string  `db:"workspace_id" json:"-"`
	ProjectID   *string `db:"project_id" json:"-"`
	Name        string  `db:"name" json:"name"`
	// preview marks a wiki that is read before its switch is on, see public_preview.go.
	preview bool
}

// previewID is the wiki that counts as public although its switch is off.
func (sp PublicSpace) previewID() string {
	if sp.preview {
		return sp.ID
	}
	return ""
}

// PublicPageNode is one entry in a public wiki's page tree. Only published,
// non-archived, non-deleted pages appear, with parent_id lifted to the nearest
// public ancestor above.
type PublicPageNode struct {
	ID        string  `db:"id" json:"id"`
	SpaceID   string  `db:"space_id" json:"space_id"`
	ParentID  *string `db:"parent_id" json:"parent_id"`
	Title     string  `db:"title" json:"title"`
	Icon      string  `db:"icon" json:"icon"`
	Kind      string  `db:"kind" json:"kind" enum:"markdown,html"`
	Rank      string  `db:"rank" json:"rank"`
	UpdatedAt int64   `db:"updated_at" json:"updated_at"`
}

// PublicFile describes a file currently shown in a public wiki page.
type PublicFile struct {
	ID       string `db:"id" json:"id"`
	Name     string `db:"name" json:"name"`
	MimeType string `db:"mime_type" json:"mime_type"`
	Size     int64  `db:"size" json:"size"`
	URL      string `db:"-" json:"url"`
}

// PublicPageTree is returned by GET /public/spaces/{id}/pages.
type PublicPageTree struct {
	Space PublicSpace      `json:"space"`
	Items []PublicPageNode `json:"items"`
}

// PublicPage is one wiki page as seen by a visitor without sign-in. It is a
// separate small type rather than Page with fields removed, so any future field
// added to Page stays private until explicitly added here.
type PublicPage struct {
	Space       PublicSpace  `json:"space"`
	ID          string       `json:"id"`
	SpaceID     string       `json:"space_id"`
	ParentID    *string      `json:"parent_id"`
	Title       string       `json:"title"`
	Icon        string       `json:"icon"`
	Kind        string       `json:"kind" enum:"markdown,html"`
	Body        string       `json:"body"`
	AuthorName  string       `json:"author_name"`
	UpdatedAt   int64        `json:"updated_at"`
	Files       []PublicFile `json:"files"`
	MarkdownURL string       `json:"markdown_url"`
	HTMLURL     string       `json:"html_url"`
}

func fillSpacePublicWiki(ctx context.Context, q *store.Q, at map[string]*Space, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	var rows []struct {
		SpaceID string `db:"space_id"`
		Enabled bool   `db:"enabled"`
	}
	if err := q.SelectIn(ctx, &rows, `SELECT space_id, enabled FROM space_public_wiki WHERE space_id IN (?)`, ids); err != nil {
		return err
	}
	for _, r := range rows {
		if sp := at[r.SpaceID]; sp != nil {
			sp.PublicWiki = r.Enabled
		}
	}
	return nil
}

func setSpacePublicWiki(ctx context.Context, q *store.Q, spaceID string, enabled bool, nowMs int64) error {
	return q.Exec(ctx, `INSERT INTO space_public_wiki (space_id, enabled, updated_at) VALUES (?, ?, ?)
		ON CONFLICT (space_id) DO UPDATE SET enabled = excluded.enabled, updated_at = excluded.updated_at`,
		spaceID, enabled, nowMs)
}

func publicSpaceMarkdownURL(spaceID, pageID string) string {
	return "/api/v1/public/spaces/" + spaceID + "/pages/" + pageID + "/markdown"
}

func publicSpaceHTMLURL(spaceID, pageID string) string {
	return "/api/v1/public/html-pages/" + spaceID + "/" + pageID
}

func publicSpaceFileURL(spaceID, fileID string) string {
	return "/api/v1/public/spaces/" + spaceID + "/files/" + fileID
}

// UpdateSpace changes wiki-level settings. Only a signed-in person who manages
// the wiki (project lead or workspace owner/admin for a project wiki; workspace
// owner/admin for the shared wiki) may change public_wiki.
func (s *Service) UpdateSpace(ctx context.Context, a Actor, id string, in SpaceInput) (Space, error) {
	var out Space
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		if err := q.Lock(ctx, "spaces", id); err != nil {
			return err
		}
		sp, err := s.space(ctx, q, a, id, canManage)
		if err != nil {
			return err
		}
		if in.PublicWiki != nil {
			if err := maySwitchPublic(a); err != nil {
				return err
			}
			if *in.PublicWiki != sp.PublicWiki {
				now := s.clock().UnixMilli()
				if err := setSpacePublicWiki(ctx, q, id, *in.PublicWiki, now); err != nil {
					return err
				}
				if err := s.audit(ctx, q, a, "space.public_wiki", "space", id, map[string]any{"from": sp.PublicWiki, "to": *in.PublicWiki}); err != nil {
					return err
				}
				sp.PublicWiki = *in.PublicWiki
				// Those who read the wiki see on it whether everybody can.
				if err := s.announce(ctx, q, a, Event{WorkspaceID: sp.WorkspaceID, ProjectID: sp.ProjectID, Kind: "space.updated"}); err != nil {
					return err
				}
			}
		}
		out = sp
		return nil
	})
	return out, err
}

func publicWikiSpace(ctx context.Context, q *store.Q, spaceID string) (PublicSpace, error) {
	var sp PublicSpace
	err := q.Get(ctx, &sp, `SELECT sp.id, sp.workspace_id, sp.project_id, sp.name
		FROM spaces sp
		JOIN space_public_wiki spw ON spw.space_id = sp.id
		LEFT JOIN projects p ON p.id = sp.project_id
		WHERE sp.id = ? AND spw.enabled = TRUE AND (p.id IS NULL OR p.archived_at IS NULL)`, spaceID)
	return sp, orNotFound(err)
}

type spacePageMeta struct {
	ID         string  `db:"id"`
	ParentID   *string `db:"parent_id"`
	State      string  `db:"state"`
	ArchivedAt *int64  `db:"archived_at"`
	DeletedAt  *int64  `db:"deleted_at"`
}

func (m spacePageMeta) isPublic() bool {
	return m.State == "published" && m.ArchivedAt == nil && m.DeletedAt == nil
}

// loadPublicParentFn returns a lookup that maps any page ID to its nearest
// published, non-archived, non-deleted ancestor in the same space (or nil).
func loadPublicParentFn(ctx context.Context, q *store.Q, spaceID string) (func(*string) *string, error) {
	var rows []spacePageMeta
	if err := q.Select(ctx, &rows, `SELECT id, parent_id, state, archived_at, deleted_at FROM pages WHERE space_id = ?`, spaceID); err != nil {
		return nil, err
	}
	byID := make(map[string]spacePageMeta, len(rows))
	for _, r := range rows {
		byID[r.ID] = r
	}
	return func(parentID *string) *string {
		seen := map[string]bool{}
		cur := parentID
		for cur != nil && *cur != "" {
			if seen[*cur] {
				return nil
			}
			seen[*cur] = true
			meta, ok := byID[*cur]
			if !ok {
				return nil
			}
			if meta.isPublic() {
				id := meta.ID
				return &id
			}
			cur = meta.ParentID
		}
		return nil
	}, nil
}

// PublicSpacePages returns the public page tree of a wiki whose public switch
// is on. Draft, archived, and deleted pages are omitted, and public pages below
// them hang at the nearest public ancestor above.
func (s *Service) PublicSpacePages(ctx context.Context, ip, spaceID string) (PublicPageTree, error) {
	out := PublicPageTree{Items: []PublicPageNode{}}
	if err := s.takePublicReadLimit(ip); err != nil {
		return out, err
	}
	q := s.DB.Q()
	sp, err := publicWikiSpace(ctx, q, spaceID)
	if err != nil {
		return out, err
	}
	return publicPageTree(ctx, q, sp)
}

// publicPageTree is the tree of sp as a visitor gets it.
func publicPageTree(ctx context.Context, q *store.Q, sp PublicSpace) (PublicPageTree, error) {
	out := PublicPageTree{Items: []PublicPageNode{}}
	parentOf, err := loadPublicParentFn(ctx, q, sp.ID)
	if err != nil {
		return out, err
	}
	var items []PublicPageNode
	if err := q.Select(ctx, &items, `SELECT pg.id, pg.space_id, pg.parent_id, pg.title, pg.icon, `+pageKindSQL+`, pg.rank, pg.updated_at
		FROM pages pg
		WHERE pg.space_id = ? AND pg.state = 'published' AND pg.archived_at IS NULL AND pg.deleted_at IS NULL
		ORDER BY pg.rank, pg.id`, sp.ID); err != nil {
		return out, err
	}
	for i := range items {
		items[i].ParentID = parentOf(items[i].ParentID)
	}
	out.Space = sp
	out.Items = orEmpty(items)
	return out, nil
}

// loadPublicPage reads a page of a wiki whose switch is on. PublicSpacePage,
// PublicSpacePageMarkdown, and PublicSpaceHTMLPage all go through it.
func (s *Service) loadPublicPage(ctx context.Context, q *store.Q, spaceID, pageID string) (PublicPage, string, error) {
	sp, err := publicWikiSpace(ctx, q, spaceID)
	if err != nil {
		return PublicPage{}, "", err
	}
	return s.publicPageOf(ctx, q, sp, pageID)
}

// publicPageOf is the single place in the service that reads a wiki page as a
// visitor gets it, also for the preview.
func (s *Service) publicPageOf(ctx context.Context, q *store.Q, sp PublicSpace, pageID string) (PublicPage, string, error) {
	var row struct {
		ID         string  `db:"id"`
		SpaceID    string  `db:"space_id"`
		ParentID   *string `db:"parent_id"`
		Title      string  `db:"title"`
		Icon       string  `db:"icon"`
		Kind       string  `db:"kind"`
		Body       string  `db:"body"`
		AuthorName string  `db:"author_name"`
		UpdatedAt  int64   `db:"updated_at"`
	}
	err := q.Get(ctx, &row, `SELECT pg.id, pg.space_id, pg.parent_id, pg.title, pg.icon, `+pageKindSQL+`, pg.body, pg.updated_at,
			COALESCE(uu.name,
				CASE WHEN pg.updated_by IS NULL THEN (SELECT MAX(r.imported_name) FROM page_revisions r WHERE r.page_id = pg.id AND r.revision = pg.revision) END,
				cu.name,
				'') AS author_name
		FROM pages pg
		LEFT JOIN users uu ON uu.id = pg.updated_by
		LEFT JOIN users cu ON cu.id = pg.created_by
		WHERE pg.id = ? AND pg.space_id = ? AND pg.state = 'published' AND pg.archived_at IS NULL AND pg.deleted_at IS NULL`,
		pageID, sp.ID)
	if err != nil {
		return PublicPage{}, "", orNotFound(err)
	}
	var parentID *string
	if row.ParentID != nil {
		parentOf, err := loadPublicParentFn(ctx, q, sp.ID)
		if err != nil {
			return PublicPage{}, "", err
		}
		parentID = parentOf(row.ParentID)
	}
	pub := PublicPage{
		Space:      sp,
		ID:         row.ID,
		SpaceID:    row.SpaceID,
		ParentID:   parentID,
		Title:      row.Title,
		Icon:       row.Icon,
		Kind:       row.Kind,
		AuthorName: row.AuthorName,
		UpdatedAt:  row.UpdatedAt,
		Files:      []PublicFile{},
	}
	if row.Kind == pageKindHTML {
		pub.HTMLURL = publicSpaceHTMLURL(sp.ID, row.ID)
		return pub, row.Body, nil
	}
	pub.MarkdownURL = publicSpaceMarkdownURL(sp.ID, row.ID)

	res, err := s.publicPageShownFiles(ctx, q, sp, row.ID, row.Body, true)
	if err != nil {
		return PublicPage{}, "", err
	}
	pubFiles, err := loadPublicPageFiles(ctx, q, sp.ID, row.ID, res.shown)
	if err != nil {
		return PublicPage{}, "", err
	}
	pub.Files = pubFiles
	if len(res.otherIDs) == 0 && len(res.shown) == res.ownCount {
		pub.Body = res.filteredBody
		return pub, "", nil
	}
	allowedFiles := maps.Clone(res.shown)
	if len(res.otherIDs) > 0 {
		otherAllowed, err := s.allowedPublicSpaceFiles(ctx, q, sp, res.otherIDs)
		if err != nil {
			return PublicPage{}, "", err
		}
		maps.Copy(allowedFiles, otherAllowed)
	}
	pub.Body, err = s.filterTextForVisitor(ctx, q, row.Body, visitorResolver{
		workspaceID:    sp.WorkspaceID,
		publicSpaceID:  sp.ID,
		previewSpaceID: sp.previewID(),
		fileURL: func(id string) (string, bool) {
			if !allowedFiles[id] {
				return "", false
			}
			return publicSpaceFileURL(sp.ID, id), true
		},
	})
	if err != nil {
		return PublicPage{}, "", err
	}
	return pub, "", nil
}

// PublicSpacePage returns one public wiki page for a visitor without sign-in.
func (s *Service) PublicSpacePage(ctx context.Context, ip, spaceID, pageID string) (PublicPage, error) {
	if err := s.takePublicReadLimit(ip); err != nil {
		return PublicPage{}, err
	}
	pub, _, err := s.loadPublicPage(ctx, s.DB.Q(), spaceID, pageID)
	return pub, err
}

// PublicSpacePageMarkdown returns one public Markdown wiki page as plain
// Markdown using the exact same visitor filter as PublicSpacePage. HTML pages
// answer 404.
func (s *Service) PublicSpacePageMarkdown(ctx context.Context, ip, spaceID, pageID string) (Download, error) {
	if err := s.takePublicReadLimit(ip); err != nil {
		return Download{}, err
	}
	pub, _, err := s.loadPublicPage(ctx, s.DB.Q(), spaceID, pageID)
	if err != nil {
		return Download{}, err
	}
	if pub.Kind != pageKindMarkdown {
		return Download{}, errNotFound
	}
	md := formatPublicPageMarkdown(pub)
	return Download{
		Name: safeMarkdownName(pub.Title, "page"),
		Type: "text/markdown; charset=utf-8",
		Write: func(w io.Writer) error {
			_, err := io.WriteString(w, md)
			return err
		},
	}, nil
}

// PublicSpaceHTMLPage returns the raw document of a published HTML page in a
// public wiki so the API can serve it with the same sandbox isolation headers
// as GET /html-pages/{id}. Markdown pages answer 404.
func (s *Service) PublicSpaceHTMLPage(ctx context.Context, ip, spaceID, pageID string) (string, error) {
	if err := s.takePublicReadLimit(ip); err != nil {
		return "", err
	}
	pub, rawHTML, err := s.loadPublicPage(ctx, s.DB.Q(), spaceID, pageID)
	if err != nil {
		return "", err
	}
	if pub.Kind != pageKindHTML {
		return "", errNotFound
	}
	return rawHTML, nil
}

// PublicSpaceFile opens a file only when it belongs to a public Markdown page
// of spaceID and is currently shown in that page's text.
func (s *Service) PublicSpaceFile(ctx context.Context, ip, spaceID, fileID string) (File, files.Content, error) {
	if err := s.takePublicReadLimit(ip); err != nil {
		return File{}, nil, err
	}
	q := s.DB.Q()
	sp, err := publicWikiSpace(ctx, q, spaceID)
	if err != nil {
		return File{}, nil, err
	}
	var f File
	if err := q.Get(ctx, &f, `SELECT * FROM files
		WHERE id = ? AND page_id IS NOT NULL AND issue_id IS NULL AND template_id IS NULL AND standard_id IS NULL`, fileID); err != nil {
		return File{}, nil, orNotFound(err)
	}
	var pageBody string
	if err := q.Get(ctx, &pageBody, `SELECT pg.body
		FROM pages pg
		WHERE pg.id = ? AND pg.space_id = ? AND pg.state = 'published' AND pg.archived_at IS NULL AND pg.deleted_at IS NULL
		  AND NOT EXISTS (SELECT 1 FROM html_pages hp WHERE hp.page_id = pg.id)`, *f.PageID, sp.ID); err != nil {
		return File{}, nil, orNotFound(err)
	}
	res, err := s.publicPageShownFiles(ctx, q, sp, *f.PageID, pageBody, false)
	if err != nil {
		return File{}, nil, err
	}
	if !res.shown[f.ID] {
		return File{}, nil, errNotFound
	}
	f.URL = publicSpaceFileURL(sp.ID, f.ID)
	content, err := s.openStoredFile(ctx, f)
	return f, content, err
}

func loadPublicPageFiles(ctx context.Context, q *store.Q, spaceID, pageID string, shown map[string]bool) ([]PublicFile, error) {
	if len(shown) == 0 {
		return []PublicFile{}, nil
	}
	ids := slices.Sorted(maps.Keys(shown))
	var out []PublicFile
	for chunk := range slices.Chunk(ids, maxInQuery) {
		var rows []PublicFile
		if err := q.SelectIn(ctx, &rows, `SELECT id, name, mime_type, size
			FROM files
			WHERE page_id = ? AND issue_id IS NULL AND template_id IS NULL AND standard_id IS NULL AND id IN (?)
			ORDER BY id`, pageID, chunk); err != nil {
			return nil, err
		}
		for i := range rows {
			rows[i].URL = publicSpaceFileURL(spaceID, rows[i].ID)
		}
		out = append(out, rows...)
	}
	return orEmpty(out), nil
}

type publicPageFilesResult struct {
	shown        map[string]bool
	ownCount     int
	otherIDs     []string
	filteredBody string
}

// publicPageShownFiles runs filterTextForVisitor on body allowing only files
// owned by pageID, then collects which of those owned files remain actively
// shown in the filtered Markdown. loadPublicPage, PublicSpaceFile, and
// allowedPublicSpaceFiles all decide file visibility through this function so
// files inside passages removed by the filter are never listed or served.
func (s *Service) publicPageShownFiles(ctx context.Context, q *store.Q, sp PublicSpace, pageID, body string, wantFiltered bool) (publicPageFilesResult, error) {
	out := publicPageFilesResult{shown: map[string]bool{}}
	if body == "" {
		return out, nil
	}
	candidates := shownFileIDsInMarkdown(s.Cfg.BaseURL, body, sp.ID)
	ownIDs := map[string]bool{}
	if len(candidates) > 0 {
		ids := slices.Sorted(maps.Keys(candidates))
		for chunk := range slices.Chunk(ids, maxInQuery) {
			var rows []struct {
				ID     string `db:"id"`
				PageID string `db:"page_id"`
			}
			if err := q.SelectIn(ctx, &rows, `SELECT f.id, f.page_id
				FROM files f
				JOIN pages pg ON pg.id = f.page_id
				WHERE f.id IN (?) AND f.issue_id IS NULL AND f.template_id IS NULL AND f.standard_id IS NULL
				  AND pg.space_id = ? AND pg.state = 'published' AND pg.archived_at IS NULL AND pg.deleted_at IS NULL
				  AND NOT EXISTS (SELECT 1 FROM html_pages hp WHERE hp.page_id = pg.id)`, chunk, sp.ID); err != nil {
				return out, err
			}
			for _, r := range rows {
				if r.PageID == pageID {
					ownIDs[r.ID] = true
				} else {
					out.otherIDs = append(out.otherIDs, r.ID)
				}
			}
		}
	}
	out.ownCount = len(ownIDs)
	if len(ownIDs) == 0 && !wantFiltered {
		return out, nil
	}
	filtered, err := s.filterTextForVisitor(ctx, q, body, visitorResolver{
		workspaceID:    sp.WorkspaceID,
		publicSpaceID:  sp.ID,
		previewSpaceID: sp.previewID(),
		fileURL: func(id string) (string, bool) {
			if !ownIDs[id] {
				return "", false
			}
			return publicSpaceFileURL(sp.ID, id), true
		},
	})
	if err != nil {
		return out, err
	}
	out.filteredBody = filtered
	if len(ownIDs) > 0 {
		for id := range shownFileIDsInMarkdown(s.Cfg.BaseURL, filtered, sp.ID) {
			if ownIDs[id] {
				out.shown[id] = true
			}
		}
	}
	return out, nil
}

// allowedPublicSpaceFiles returns the subset of ids that belong to a public
// Markdown page of sp and remain actively shown in that owning page's filtered
// Markdown text.
func (s *Service) allowedPublicSpaceFiles(ctx context.Context, q *store.Q, sp PublicSpace, ids []string) (map[string]bool, error) {
	allowed := map[string]bool{}
	if len(ids) == 0 {
		return allowed, nil
	}
	sortedIDs := slices.Clone(ids)
	slices.Sort(sortedIDs)
	sortedIDs = slices.Compact(sortedIDs)
	pageShown := map[string]map[string]bool{}
	for chunk := range slices.Chunk(sortedIDs, maxInQuery) {
		var rows []struct {
			ID     string `db:"id"`
			PageID string `db:"page_id"`
			Body   string `db:"body"`
		}
		if err := q.SelectIn(ctx, &rows, `SELECT f.id, pg.id AS page_id, pg.body
			FROM files f
			JOIN pages pg ON pg.id = f.page_id
			WHERE f.id IN (?) AND f.issue_id IS NULL AND f.template_id IS NULL AND f.standard_id IS NULL
			  AND pg.space_id = ? AND pg.state = 'published' AND pg.archived_at IS NULL AND pg.deleted_at IS NULL
			  AND NOT EXISTS (SELECT 1 FROM html_pages hp WHERE hp.page_id = pg.id)`, chunk, sp.ID); err != nil {
			return nil, err
		}
		for _, r := range rows {
			shown, ok := pageShown[r.PageID]
			if !ok {
				res, err := s.publicPageShownFiles(ctx, q, sp, r.PageID, r.Body, false)
				if err != nil {
					return nil, err
				}
				shown = res.shown
				pageShown[r.PageID] = shown
			}
			if shown[r.ID] {
				allowed[r.ID] = true
			}
		}
	}
	return allowed, nil
}

// shownFileIDsInMarkdown returns the IDs of files referenced by active links or
// images (including used reference definitions) in md outside HTML comments
// and code spans/blocks.
func shownFileIDsInMarkdown(baseURL, md, spaceID string) map[string]bool {
	out := map[string]bool{}
	if md == "" {
		return out
	}
	clean := refs.WithoutComments(md)
	links := refs.Links(clean)
	if len(links) == 0 {
		return out
	}
	vc := newVisitorContext(baseURL, visitorResolver{publicSpaceID: spaceID})
	defFiles := map[string]string{}
	maxDefLen := 0
	for _, l := range links {
		t := vc.parseTarget(l.Address(clean))
		isFile := t.kind == vtFileID || (t.kind == vtPublicSpaceFile && t.spaceID == spaceID)
		if l.Kind == refs.Definition {
			norm := normalizeRefLabel(l.Words.Of(clean))
			if norm != "" && !vc.seenDefs[norm] {
				vc.seenDefs[norm] = true
				if len(norm) > vc.maxSeenDefLen {
					vc.maxSeenDefLen = len(norm)
				}
				if isFile {
					defFiles[norm] = t.id
					if len(norm) > maxDefLen {
						maxDefLen = len(norm)
					}
				}
			}
			continue
		}
		if isFile {
			out[t.id] = true
		}
	}
	if len(defFiles) > 0 {
		// Remove definition lines before scanning for usages so an unused
		// "[label]: /api/v1/files/..." does not match its own label as a shortcut.
		var defEdits []spanEdit
		for _, l := range links {
			if l.Kind == refs.Definition {
				from, to := expandDefinitionLine(clean, l.From, l.To)
				defEdits = append(defEdits, spanEdit{from, to, ""})
			}
		}
		proseOnly := applyVisitorEdits(clean, defEdits)
		refs.OutsideCodeWithSpans(proseOnly, func(text string, spans []string) string {
			pi := newProseIndex(text, true)
			markUsedDefFile(text, 0, len(text), 0, spans, pi, vc, defFiles, maxDefLen, out)
			return text
		})
	}
	return out
}

func markUsedDefFile(text string, from, to, depth int, spans []string, pi *proseIndex, vc *visitorContext, defFiles map[string]string, maxDefLen int, out map[string]bool) {
	if depth >= visitorMaxLabelDepth {
		return
	}
	for i := from; i < to; {
		if end := codeSignEnd(text, i); end > i && end <= to {
			i = end
			continue
		}
		if text[i] == '\\' && i+1 < to {
			_, size := utf8.DecodeRuneInString(text[i+1 : to])
			i += 1 + size
			continue
		}
		image := text[i] == '!' && i+1 < to && text[i+1] == '['
		if !image && text[i] != '[' {
			i++
			continue
		}
		openPos := i
		if image {
			openPos = i + 1
		}
		labelStart := openPos + 1
		closeIdx := pi.matchBracket(openPos, to)
		if closeIdx < 0 {
			i++
			continue
		}
		after := closeIdx + 1
		if after < to && text[after] == '(' {
			if _, _, _, titleFrom, titleTo, end, hasTitle, valid := parseValidLinkRest(text, after, to, pi); valid {
				markUsedDefFile(text, labelStart, closeIdx, depth+1, spans, pi, vc, defFiles, maxDefLen, out)
				if hasTitle {
					markUsedDefFile(text, titleFrom, titleTo, depth+1, spans, pi, vc, defFiles, maxDefLen, out)
				}
				i = end
				continue
			}
		}
		if after < to && text[after] == '[' {
			if refClose := pi.matchBracket(after, to); refClose >= 0 {
				rFrom, rTo := after+1, refClose
				if strings.TrimSpace(text[rFrom:rTo]) == "" {
					rFrom, rTo = labelStart, closeIdx
				}
				if norm, fits := normalizeLabelIfFits(text, rFrom, rTo, spans, pi, vc.maxSeenDefLen); fits && vc.seenDefs[norm] {
					if fid, ok := defFiles[norm]; ok {
						out[fid] = true
					}
					markUsedDefFile(text, labelStart, closeIdx, depth+1, spans, pi, vc, defFiles, maxDefLen, out)
					i = refClose + 1
					continue
				}
			}
		}
		if norm, fits := normalizeLabelIfFits(text, labelStart, closeIdx, spans, pi, maxDefLen); fits {
			if fid, ok := defFiles[norm]; ok {
				out[fid] = true
				i = after
				continue
			}
		}
		i++
	}
}

func formatPublicPageMarkdown(p PublicPage) string {
	var b strings.Builder
	b.WriteString("# ")
	b.WriteString(p.Title)
	b.WriteByte('\n')
	if strings.TrimSpace(p.Body) != "" {
		b.WriteByte('\n')
		b.WriteString(p.Body)
		if !strings.HasSuffix(p.Body, "\n") {
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func safeMarkdownName(name, fallback string) string {
	clean := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '.' || r == '-' || r == '_' {
			return r
		}
		if r == ' ' {
			return '-'
		}
		return -1
	}, strings.TrimSpace(name))
	clean = strings.Trim(clean, ".-")
	if clean == "" {
		clean = fallback
	}
	if len(clean) > 80 {
		end := 80
		for end > 0 && !utf8.RuneStart(clean[end]) {
			end--
		}
		clean = clean[:end]
	}
	return clean + ".md"
}
