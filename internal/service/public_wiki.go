package service

import (
	"context"
	"fmt"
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

// PublicSpace identifies a wiki of which visitors read all or single pages.
type PublicSpace struct {
	ID          string  `db:"id" json:"id"`
	WorkspaceID string  `db:"workspace_id" json:"-"`
	ProjectID   *string `db:"project_id" json:"-"`
	Name        string  `db:"name" json:"name" doc:"Empty while only single pages of the wiki are public"`
	// Whole says that the wiki is public, and not only pages of it.
	Whole bool `db:"whole" json:"-"`
	// as is what a preview takes for granted, see public_preview.go.
	as asIf
}

// PublicPageNode is one entry in a public wiki's page tree. Only pages that
// visitors can read appear, with parent_id lifted to the nearest such page above.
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

// publicSpace reads a wiki for a visitor. It says nothing about whether there is
// anything to read: the pages are asked for that one by one, see visitorsRead.
func publicSpace(ctx context.Context, q *store.Q, spaceID string, as asIf) (PublicSpace, error) {
	var sp PublicSpace
	err := q.Get(ctx, &sp, `SELECT sp.id, sp.workspace_id, sp.project_id, sp.name, COALESCE(spw.enabled, FALSE) AS whole
		FROM spaces sp
		LEFT JOIN space_public_wiki spw ON spw.space_id = sp.id
		LEFT JOIN projects p ON p.id = sp.project_id
		WHERE sp.id = ? AND (p.id IS NULL OR p.archived_at IS NULL)`, spaceID)
	if err != nil {
		return PublicSpace{}, orNotFound(err)
	}
	sp.Whole = sp.Whole || as.wiki == sp.ID
	sp.as = as
	// Who made single pages public did not give away what the wiki is called.
	if !sp.Whole {
		sp.Name = ""
	}
	return sp, nil
}

// spaceParents gives the parent of each page of a wiki.
func spaceParents(ctx context.Context, q *store.Q, spaceID string) (map[string]*string, error) {
	var rows []struct {
		ID       string  `db:"id"`
		ParentID *string `db:"parent_id"`
	}
	if err := q.Select(ctx, &rows, `SELECT id, parent_id FROM pages WHERE space_id = ?`, spaceID); err != nil {
		return nil, err
	}
	out := make(map[string]*string, len(rows))
	for _, r := range rows {
		out[r.ID] = r.ParentID
	}
	return out, nil
}

// pagesAbove lists the pages above the one with this parent, the nearest first.
func pagesAbove(parents map[string]*string, parentID *string) []string {
	var out []string
	seen := map[string]bool{}
	for cur := parentID; cur != nil && *cur != "" && !seen[*cur]; cur = parents[*cur] {
		seen[*cur] = true
		out = append(out, *cur)
	}
	return out
}

// nearestRead is the nearest page above that visitors can read, or nil. No other
// page above one is ever named to them.
func nearestRead(parents map[string]*string, parentID *string, readable map[string]visitorPublicWikiPage) *string {
	for _, id := range pagesAbove(parents, parentID) {
		if _, ok := readable[id]; ok {
			return &id
		}
	}
	return nil
}

// PublicSpacePages returns the pages of a wiki that visitors can read: all
// published ones of a public wiki, else those switched on by themselves. Pages
// below one that is left out hang at the nearest listed page above.
func (s *Service) PublicSpacePages(ctx context.Context, ip, spaceID string) (PublicPageTree, error) {
	out := PublicPageTree{Items: []PublicPageNode{}}
	if err := s.takePublicReadLimit(ip); err != nil {
		return out, err
	}
	q := s.DB.Q()
	sp, err := publicSpace(ctx, q, spaceID, asIf{})
	if err != nil {
		return out, err
	}
	tree, err := publicPageTree(ctx, q, sp)
	if err != nil {
		return out, err
	}
	// Nothing to read: it answers as a wiki that does not exist.
	if !sp.Whole && len(tree.Items) == 0 {
		return out, errNotFound
	}
	return tree, nil
}

// publicPageTree is the tree of sp as a visitor gets it.
func publicPageTree(ctx context.Context, q *store.Q, sp PublicSpace) (PublicPageTree, error) {
	out := PublicPageTree{Items: []PublicPageNode{}}
	// A wiki with no switch at all answers without reading its pages.
	if !sp.Whole && sp.as.page == "" {
		on, err := pageSwitches(ctx, q, []string{sp.ID})
		if err != nil {
			return out, err
		}
		if len(on) == 0 {
			out.Space = sp
			return out, nil
		}
	}
	// Every page of the wiki, for the way up. visitorsRead picks those to list.
	var all []PublicPageNode
	if err := q.Select(ctx, &all, `SELECT pg.id, pg.space_id, pg.parent_id, pg.title, pg.icon, `+pageKindSQL+`, pg.rank, pg.updated_at
		FROM pages pg WHERE pg.space_id = ? ORDER BY pg.rank, pg.id`, sp.ID); err != nil {
		return out, err
	}
	ids := make([]string, len(all))
	parents := make(map[string]*string, len(all))
	for i := range all {
		ids[i] = all[i].ID
		parents[all[i].ID] = all[i].ParentID
	}
	readable, err := visitorsRead(ctx, q, ids, sp.as)
	if err != nil {
		return out, err
	}
	items := make([]PublicPageNode, 0, len(readable))
	for _, n := range all {
		if _, ok := readable[n.ID]; !ok {
			continue
		}
		n.ParentID = nearestRead(parents, n.ParentID, readable)
		// The ranks of single pages would tell how many others stand between them.
		if !sp.Whole {
			n.Rank = fmt.Sprintf("%06d", len(items))
		}
		items = append(items, n)
	}
	out.Space = sp
	out.Items = items
	return out, nil
}

// loadPublicPage reads a page for a visitor. PublicSpacePage,
// PublicSpacePageMarkdown, and PublicSpaceHTMLPage all go through it.
func (s *Service) loadPublicPage(ctx context.Context, q *store.Q, spaceID, pageID string) (PublicPage, string, error) {
	sp, err := publicSpace(ctx, q, spaceID, asIf{})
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
		WHERE pg.id = ? AND pg.space_id = ?`,
		pageID, sp.ID)
	if err != nil {
		return PublicPage{}, "", orNotFound(err)
	}
	readable, err := visitorsRead(ctx, q, []string{row.ID}, sp.as)
	if err != nil {
		return PublicPage{}, "", err
	}
	if _, ok := readable[row.ID]; !ok {
		return PublicPage{}, "", errNotFound
	}
	var parentID *string
	if row.ParentID != nil {
		parents, err := spaceParents(ctx, q, sp.ID)
		if err != nil {
			return PublicPage{}, "", err
		}
		above, err := visitorsRead(ctx, q, pagesAbove(parents, row.ParentID), sp.as)
		if err != nil {
			return PublicPage{}, "", err
		}
		parentID = nearestRead(parents, row.ParentID, above)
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
		workspaceID:   sp.WorkspaceID,
		publicSpaceID: sp.ID,
		as:            sp.as,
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

// PublicSpaceHTMLPage returns the raw document of a public HTML page so the API
// can serve it with the same sandbox isolation headers as GET /html-pages/{id}.
// Markdown pages answer 404.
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
	sp, err := publicSpace(ctx, q, spaceID, asIf{})
	if err != nil {
		return File{}, nil, err
	}
	var f File
	if err := q.Get(ctx, &f, `SELECT * FROM files
		WHERE id = ? AND page_id IS NOT NULL AND issue_id IS NULL AND template_id IS NULL AND standard_id IS NULL`, fileID); err != nil {
		return File{}, nil, orNotFound(err)
	}
	readable, err := visitorsRead(ctx, q, []string{*f.PageID}, sp.as)
	if err != nil {
		return File{}, nil, err
	}
	if _, ok := readable[*f.PageID]; !ok {
		return File{}, nil, errNotFound
	}
	var pageBody string
	if err := q.Get(ctx, &pageBody, `SELECT pg.body
		FROM pages pg
		WHERE pg.id = ? AND pg.space_id = ?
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
	candidates, err := s.shownFiles(ctx, body, sp.ID)
	if err != nil {
		return out, err
	}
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
				  AND pg.space_id = ? AND NOT EXISTS (SELECT 1 FROM html_pages hp WHERE hp.page_id = pg.id)`, chunk, sp.ID); err != nil {
				return out, err
			}
			owners := make([]string, len(rows))
			for i, r := range rows {
				owners[i] = r.PageID
			}
			readable, err := visitorsRead(ctx, q, owners, sp.as)
			if err != nil {
				return out, err
			}
			for _, r := range rows {
				if _, ok := readable[r.PageID]; !ok {
					continue
				}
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
		workspaceID:   sp.WorkspaceID,
		publicSpaceID: sp.ID,
		as:            sp.as,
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
		shown, err := s.shownFiles(ctx, filtered, sp.ID)
		if err != nil {
			return out, err
		}
		for id := range shown {
			if ownIDs[id] {
				out.shown[id] = true
			}
		}
	}
	return out, nil
}

// allowedPublicSpaceFiles returns the subset of ids that belong to a public
// Markdown page of sp and remain actively shown in that owning page's filtered
// Markdown text. Each owning page is read once, one after another, and only as
// many as visitorOtherPages and visitorOtherBytes allow.
func (s *Service) allowedPublicSpaceFiles(ctx context.Context, q *store.Q, sp PublicSpace, ids []string) (map[string]bool, error) {
	allowed := map[string]bool{}
	if len(ids) == 0 {
		return allowed, nil
	}
	byPage := map[string][]string{}
	for chunk := range slices.Chunk(compactStrings(slices.Clone(ids)), maxInQuery) {
		var rows []struct {
			ID     string `db:"id"`
			PageID string `db:"page_id"`
		}
		if err := q.SelectIn(ctx, &rows, `SELECT f.id, f.page_id
			FROM files f
			JOIN pages pg ON pg.id = f.page_id
			WHERE f.id IN (?) AND f.issue_id IS NULL AND f.template_id IS NULL AND f.standard_id IS NULL
			  AND pg.space_id = ? AND NOT EXISTS (SELECT 1 FROM html_pages hp WHERE hp.page_id = pg.id)`, chunk, sp.ID); err != nil {
			return nil, err
		}
		for _, r := range rows {
			byPage[r.PageID] = append(byPage[r.PageID], r.ID)
		}
	}
	readable, err := visitorsRead(ctx, q, slices.Collect(maps.Keys(byPage)), sp.as)
	if err != nil {
		return nil, err
	}
	pages, size := 0, 0
	for _, pageID := range slices.Sorted(maps.Keys(byPage)) {
		if _, ok := readable[pageID]; !ok {
			continue
		}
		if pages++; pages > visitorOtherPages {
			break
		}
		var body string
		if err := q.Get(ctx, &body, `SELECT body FROM pages WHERE id = ? AND space_id = ?`, pageID, sp.ID); err != nil {
			if isNoRows(err) {
				continue
			}
			return nil, err
		}
		if size += len(body); size > visitorOtherBytes {
			break
		}
		res, err := s.publicPageShownFiles(ctx, q, sp, pageID, body, false)
		if err != nil {
			return nil, err
		}
		for _, id := range byPage[pageID] {
			if res.shown[id] {
				allowed[id] = true
			}
		}
	}
	return allowed, nil
}

// shownFiles is shownFileIDsInMarkdown when it is its turn.
func (s *Service) shownFiles(ctx context.Context, md, spaceID string) (map[string]bool, error) {
	var out map[string]bool
	err := s.prepareForVisitors(ctx, func(w *visitorWork) error {
		out = shownFileIDsInMarkdown(w, s.Cfg.BaseURL, md, spaceID)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// shownFileIDsInMarkdown returns the IDs of files referenced by active links or
// images (including used reference definitions) in md outside HTML comments
// and code spans/blocks.
func shownFileIDsInMarkdown(w *visitorWork, baseURL, md, spaceID string) map[string]bool {
	out := map[string]bool{}
	if md == "" {
		return out
	}
	clean := refs.WithoutComments(md)
	links := refs.Links(clean)
	if len(links) == 0 || !w.step(len(clean)) {
		return out
	}
	vc := newVisitorContext(baseURL, visitorResolver{publicSpaceID: spaceID})
	vc.work = w
	defFiles := map[string]string{}
	maxDefLen := 0
	for _, l := range links {
		if !w.step(1) {
			return out
		}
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
			pi.work = w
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
		if !vc.work.step(1) {
			return
		}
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
