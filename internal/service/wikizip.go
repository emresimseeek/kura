package service

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/emresimseeek/kura/internal/refs"
	"github.com/emresimseeek/kura/internal/store"
)

// The pages of a wiki as Markdown files.

// ExportSpace returns the pages of one wiki as a ZIP of Markdown files.
func (s *Service) ExportSpace(ctx context.Context, a Actor, id string) (Download, error) {
	q := s.DB.Q()
	sp, err := s.space(ctx, q, a, id, canRead)
	if err != nil {
		return Download{}, err
	}
	var access level
	if sp.ProjectID != nil {
		acc, err := s.project(ctx, q, a, *sp.ProjectID, canRead)
		if err != nil {
			return Download{}, err
		}
		access = acc.Level
	} else {
		role, err := s.workspaceRole(ctx, q, a, sp.WorkspaceID, canRead)
		if err != nil {
			return Download{}, err
		}
		access = workspaceLevel(role)
	}
	if a.outsideConfined() {
		return Download{}, errOutsideScope
	}
	name := firstNonEmpty(slugify(sp.Name), "wiki")
	return s.wikiZip(ctx, q, id, name+"-wiki.zip", access >= canWrite)
}

type zipPage struct {
	ID         string  `db:"id"`
	ParentID   *string `db:"parent_id"`
	Title      string  `db:"title"`
	Icon       string  `db:"icon"`
	Kind       string  `db:"kind"`
	Body       string  `db:"body"`
	State      string  `db:"state"`
	Archived   bool    `db:"archived"`
	ReplacedBy *string `db:"replaced_by"`
	UpdatedAt  int64   `db:"updated_at"`
	// The confirmation, unless the page changed since.
	ConfirmedAt *int64  `db:"confirmed_at"`
	ConfirmedBy *string `db:"confirmed_by"`
}

type zipPageMeta struct {
	Title       string            `json:"title,omitempty"`
	Icon        string            `json:"icon,omitempty"`
	State       string            `json:"state,omitempty"`
	Parent      string            `json:"parent,omitempty"`
	ReplacedBy  string            `json:"replaced_by,omitempty"`
	Files       []string          `json:"files,omitempty"`
	FileNames   map[string]string `json:"file_names,omitempty"`
	Confirmed   string            `json:"confirmed,omitempty"`
	ConfirmedBy string            `json:"confirmed_by,omitempty"`
}

// zipMark is the comment of the ZIP. An import knows by it that the files follow the rules
// of wikiZip.
const zipMark = "kura-wiki 1"

const (
	zipFiles    = "_files"
	zipArchived = "_archived"
	zipMeta     = "_meta.json"
)

var reservedNames = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[0-9]|lpt[0-9])(\..*)?$`)

// safeName turns a title into a file name that works on every system.
func safeName(title string) string { return safely(title, false) }

// safeFile is safeName for a file, which keeps its extension when the name is too long.
func safeFile(name string) string { return safely(name, true) }

// safely writes names in NFC, as an import compares them. Two that differ only in this would
// be one file there and on some systems.
func safely(name string, extension bool) string {
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || strings.ContainsRune(`/\<>:"|?*`, r) {
			return '-'
		}
		return r
	}, norm.NFC.String(strings.ToValidUTF8(name, "")))
	name = strings.Trim(name, " .")
	ext := ""
	if extension && len(path.Ext(name)) <= 20 {
		ext = path.Ext(name)
		name = strings.TrimSuffix(name, ext)
	}
	for len(name)+len(ext) > 120 {
		_, n := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-n]
	}
	name = strings.TrimRight(name, " .") + ext
	if reservedNames.MatchString(name) {
		name = "_" + name
	}
	return firstNonEmpty(name, "Untitled")
}

// freeName adds a number until both the page's file and its folder are unused,
// ignoring case.
func freeName(taken map[string]bool, base string) string {
	name := base
	for n := 2; taken[strings.ToLower(name)] || taken[strings.ToLower(name)+".md"] || taken[strings.ToLower(name)+".html"]; n++ {
		name = base + " " + strconv.Itoa(n)
	}
	lower := strings.ToLower(name)
	taken[lower], taken[lower+".md"], taken[lower+".html"] = true, true, true
	return name
}

// localLink is the target of a link to something in Kura.
var localLink = regexp.MustCompile(`^/(p|i|u|api/v1/files)/([A-Za-z0-9_-]+)`)

func relativeLink(from, to string) string {
	a, b := strings.Split(path.Dir(from), "/"), strings.Split(to, "/")
	if a[0] == "." {
		a = nil
	}
	n := 0
	for n < len(a) && n < len(b)-1 && a[n] == b[n] {
		n++
	}
	var parts []string
	for range a[n:] {
		parts = append(parts, "..")
	}
	for _, p := range b[n:] {
		// The sign & could begin a character reference.
		parts = append(parts, strings.ReplaceAll(url.PathEscape(p), "&", "%26"))
	}
	return strings.Join(parts, "/")
}

// settingsBlock is the block on top of an exported page. It says what the name and the
// place of the file cannot. Values are written as JSON, which is YAML too.
type settingsBlock struct{ strings.Builder }

func (b *settingsBlock) add(name string, value any) {
	var out strings.Builder
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(value); err != nil {
		panic(err)
	}
	b.WriteString(name + ": " + out.String())
}

// before puts the block on top of a text. A text that begins like a block gets one too, so
// that nobody takes its beginning for one.
func (b *settingsBlock) before(text string) string {
	if b.Len() == 0 && !strings.HasPrefix(text, "---") && !strings.HasPrefix(text, "\ufeff") {
		return text
	}
	return "---\n" + b.String() + "---\n\n" + text
}

// wikiZip writes each page as Title.md, with the pages below it in a folder
// of the same name, and the files of the pages under _files. Archived pages
// form a tree of their own under _archived.
func (s *Service) wikiZip(ctx context.Context, q *store.Q, spaceID, name string, drafts bool) (Download, error) {
	var pages []zipPage
	if err := q.Select(ctx, &pages, `SELECT pg.id, pg.parent_id, pg.title, pg.icon, `+pageKindSQL+`, pg.body, pg.state, pg.archived_at IS NOT NULL AS archived, pg.replaced_by, pg.updated_at,
			CASE WHEN pg.confirmed_revision = pg.revision THEN pg.confirmed_at END AS confirmed_at, u.name AS confirmed_by
		FROM pages pg LEFT JOIN users u ON u.id = pg.confirmed_by
		WHERE pg.space_id = ? AND pg.deleted_at IS NULL`+publishedOnly(drafts)+` ORDER BY pg.rank, pg.id`, spaceID); err != nil {
		return Download{}, err
	}
	var attached []File
	if err := q.Select(ctx, &attached, `SELECT f.* FROM files f JOIN pages pg ON pg.id = f.page_id
		WHERE pg.space_id = ? AND pg.deleted_at IS NULL`+publishedOnly(drafts)+` ORDER BY f.id`, spaceID); err != nil {
		return Download{}, err
	}

	// archived holds which of the exported pages are archived.
	archived := map[string]bool{}
	for _, p := range pages {
		archived[p.ID] = p.Archived
	}
	children := map[string][]zipPage{}
	var archivedTops []zipPage
	// apart are the pages whose parent is in the other tree.
	apart := map[string]string{}
	for _, p := range pages {
		parent := deref(p.ParentID)
		if in, known := archived[parent]; !known || in != p.Archived {
			if known {
				apart[p.ID] = parent
			}
			parent = ""
		}
		if parent == "" && p.Archived {
			archivedTops = append(archivedTops, p)
			continue
		}
		children[parent] = append(children[parent], p)
	}
	paths, bases := map[string]string{}, map[string]string{}
	var order []zipPage
	var place func(list []zipPage, dir string, taken map[string]bool)
	place = func(list []zipPage, dir string, taken map[string]bool) {
		for _, p := range list {
			base := freeName(taken, safeName(p.Title))
			ext := ".md"
			if p.Kind == pageKindHTML {
				ext = ".html"
			}
			paths[p.ID], bases[p.ID] = path.Join(dir, base+ext), base
			order = append(order, p)
			place(children[p.ID], path.Join(dir, base), map[string]bool{})
		}
	}
	place(children[""], "", map[string]bool{zipFiles: true, zipArchived: true, zipMeta: true})
	place(archivedTops, zipArchived, map[string]bool{})
	filePaths, filesOf := map[string]string{}, map[string][]File{}
	for i, f := range attached {
		filesOf[*f.PageID] = append(filesOf[*f.PageID], f)
		filePaths[f.ID] = path.Join(zipFiles, strconv.Itoa(i+1), safeFile(f.Name))
	}

	htmlMeta := map[string]zipPageMeta{}
	// textOf is the content of the file of a page.
	textOf := func(p zipPage) string {
		if p.Kind == pageKindHTML {
			var meta zipPageMeta
			hasMeta := false
			if titleOf(bases[p.ID]) != p.Title {
				meta.Title, hasMeta = p.Title, true
			}
			if p.Icon != "" {
				meta.Icon, hasMeta = p.Icon, true
			}
			if p.State != "published" {
				meta.State, hasMeta = p.State, true
			}
			if parent := apart[p.ID]; parent != "" {
				meta.Parent, hasMeta = paths[parent], true
			}
			if by := paths[deref(p.ReplacedBy)]; by != "" {
				meta.ReplacedBy, hasMeta = by, true
			}
			for _, f := range filesOf[p.ID] {
				at := filePaths[f.ID]
				meta.Files, hasMeta = append(meta.Files, at), true
				if path.Base(at) != f.Name {
					if meta.FileNames == nil {
						meta.FileNames = map[string]string{}
					}
					meta.FileNames[at] = f.Name
				}
			}
			if p.ConfirmedAt != nil {
				meta.Confirmed, hasMeta = time.UnixMilli(*p.ConfirmedAt).UTC().Format(time.DateOnly), true
				meta.ConfirmedBy = deref(p.ConfirmedBy)
			}
			if hasMeta {
				htmlMeta[paths[p.ID]] = meta
			}
			return p.Body
		}
		from := paths[p.ID]
		used := map[string]bool{}
		text := refs.Retarget(p.Body, func(l refs.Link, _ string) (string, bool) {
			target := l.Target.Of(p.Body)
			// "Copy link" gives the full address of a page. A link without words needs it.
			if local, ok := strings.CutPrefix(target, s.Cfg.BaseURL+"/"); ok && l.Kind != refs.BracketsLink {
				target = "/" + local
			}
			m := localLink.FindStringSubmatch(target)
			if m == nil {
				return "", false
			}
			to := ""
			switch m[1] {
			case "p":
				to = paths[m[2]]
			case "api/v1/files":
				to = filePaths[m[2]]
				used[m[2]] = true
			}
			if to == "" {
				return s.Cfg.BaseURL + target, true
			}
			// The part behind # holds the width of an image or a place in a page.
			_, fragment, found := strings.Cut(target, "#")
			if found {
				fragment = "#" + fragment
			}
			return relativeLink(from, to) + fragment, true
		})
		var top settingsBlock
		if titleOf(bases[p.ID]) != p.Title {
			top.add("title", p.Title)
		}
		if p.Icon != "" {
			top.add("icon", p.Icon)
		}
		if p.State != "published" {
			top.add("state", p.State)
		}
		if parent := apart[p.ID]; parent != "" {
			top.add("parent", paths[parent])
		}
		if by := paths[deref(p.ReplacedBy)]; by != "" {
			top.add("replaced_by", by)
		}
		var unused []string
		for _, f := range filesOf[p.ID] {
			if !used[f.ID] {
				unused = append(unused, filePaths[f.ID])
			}
		}
		if len(unused) > 0 {
			top.add("files", unused)
		}
		names := map[string]string{}
		for _, f := range filesOf[p.ID] {
			if at := filePaths[f.ID]; path.Base(at) != f.Name {
				names[at] = f.Name
			}
		}
		if len(names) > 0 {
			top.add("file_names", names)
		}
		// Only for whoever reads the file. Nobody confirmed the page of an import.
		if p.ConfirmedAt != nil {
			top.add("confirmed", time.UnixMilli(*p.ConfirmedAt).UTC().Format(time.DateOnly))
			if by := deref(p.ConfirmedBy); by != "" {
				top.add("confirmed_by", by)
			}
		}
		return top.before(text)
	}

	write := func(w io.Writer) error {
		z := zip.NewWriter(w)
		if err := z.SetComment(zipMark); err != nil {
			return err
		}
		for _, p := range order {
			out, err := z.CreateHeader(zipHeader(paths[p.ID], p.UpdatedAt))
			if err != nil {
				return err
			}
			if _, err := io.WriteString(out, textOf(p)); err != nil {
				return err
			}
		}
		if len(htmlMeta) > 0 {
			raw, err := json.Marshal(htmlMeta)
			if err != nil {
				return err
			}
			out, err := z.CreateHeader(zipHeader(zipMeta, time.Now().UnixMilli()))
			if err != nil {
				return err
			}
			if _, err := out.Write(raw); err != nil {
				return err
			}
		}
		for _, f := range attached {
			in, err := s.Files.Open(ctx, f.SHA256)
			if errors.Is(err, fs.ErrNotExist) {
				s.Log.Error("export: the content of a file is missing", "file", f.ID, "sha256", f.SHA256)
				continue
			}
			if err != nil {
				return err
			}
			out, err := z.CreateHeader(zipHeader(filePaths[f.ID], f.CreatedAt))
			if err == nil {
				_, err = io.Copy(out, in)
			}
			_ = in.Close()
			if err != nil {
				return err
			}
		}
		return z.Close()
	}
	return Download{name, "application/zip", write}, nil
}

func zipHeader(name string, changed int64) *zip.FileHeader {
	return &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: time.UnixMilli(changed)}
}
