package service

import (
	"archive/zip"
	"context"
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
	name := firstNonEmpty(slugify(sp.Name), "wiki")
	return s.wikiZip(ctx, q, id, name+"-wiki.zip", access >= canWrite)
}

type zipPage struct {
	ID        string  `db:"id"`
	ParentID  *string `db:"parent_id"`
	Title     string  `db:"title"`
	Body      string  `db:"body"`
	Archived  bool    `db:"archived"`
	UpdatedAt int64   `db:"updated_at"`
}

var reservedNames = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[0-9]|lpt[0-9])(\..*)?$`)

// safeName turns a title into a file name that works on every system.
func safeName(title string) string {
	name := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || strings.ContainsRune(`/\<>:"|?*`, r) {
			return '-'
		}
		return r
	}, strings.ToValidUTF8(title, ""))
	for len(name) > 120 {
		_, n := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-n]
	}
	name = strings.Trim(name, " .")
	if reservedNames.MatchString(name) {
		name = "_" + name
	}
	return firstNonEmpty(name, "Untitled")
}

// freeName adds a number until both the page's file and its folder are unused,
// ignoring case.
func freeName(taken map[string]bool, base string) string {
	name := base
	for n := 2; taken[strings.ToLower(name)] || taken[strings.ToLower(name)+".md"]; n++ {
		name = base + " " + strconv.Itoa(n)
	}
	taken[strings.ToLower(name)], taken[strings.ToLower(name)+".md"] = true, true
	return name
}

var localLink = regexp.MustCompile(`\]\((/(p|i|u|api/v1/files)/([A-Za-z0-9_-]+)[^)\s]*)`)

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
		parts = append(parts, url.PathEscape(p))
	}
	return strings.Join(parts, "/")
}

// wikiZip writes each page as Title.md, with the pages below it in a folder
// of the same name, and the files of the pages under _files. Archived pages
// form a tree of their own under _archived.
func (s *Service) wikiZip(ctx context.Context, q *store.Q, spaceID, name string, drafts bool) (Download, error) {
	var pages []zipPage
	if err := q.Select(ctx, &pages, `SELECT pg.id, pg.parent_id, pg.title, pg.body, pg.archived_at IS NOT NULL AS archived, pg.updated_at FROM pages pg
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
	for _, p := range pages {
		parent := deref(p.ParentID)
		if in, known := archived[parent]; !known || in != p.Archived {
			parent = ""
		}
		if parent == "" && p.Archived {
			archivedTops = append(archivedTops, p)
			continue
		}
		children[parent] = append(children[parent], p)
	}
	paths := map[string]string{}
	var order []zipPage
	var place func(list []zipPage, dir string, taken map[string]bool)
	place = func(list []zipPage, dir string, taken map[string]bool) {
		for _, p := range list {
			base := freeName(taken, safeName(p.Title))
			paths[p.ID] = path.Join(dir, base+".md")
			order = append(order, p)
			place(children[p.ID], path.Join(dir, base), map[string]bool{})
		}
	}
	place(children[""], "", map[string]bool{"_files": true, "_archived": true})
	place(archivedTops, "_archived", map[string]bool{})
	filePaths := map[string]string{}
	for i, f := range attached {
		filePaths[f.ID] = path.Join("_files", strconv.Itoa(i+1), safeName(f.Name))
	}

	write := func(w io.Writer) error {
		z := zip.NewWriter(w)
		for _, p := range order {
			from := paths[p.ID]
			text := localLink.ReplaceAllStringFunc(p.Body, func(link string) string {
				m := localLink.FindStringSubmatch(link)
				to := ""
				switch m[2] {
				case "p":
					to = paths[m[3]]
				case "api/v1/files":
					to = filePaths[m[3]]
				}
				if to == "" {
					return "](" + s.Cfg.BaseURL + m[1]
				}
				// The part behind # holds the width of an image or a place in a page.
				_, fragment, found := strings.Cut(m[1], "#")
				if found {
					fragment = "#" + fragment
				}
				return "](" + relativeLink(from, to) + fragment
			})
			out, err := z.CreateHeader(zipHeader(from, p.UpdatedAt))
			if err != nil {
				return err
			}
			if _, err := io.WriteString(out, text); err != nil {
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
