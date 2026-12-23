package service

import (
	"archive/zip"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/collate"
	"golang.org/x/text/language"
	"golang.org/x/text/unicode/norm"

	"github.com/emresimseeek/kura/internal/refs"
	"github.com/emresimseeek/kura/internal/store"
)

// A ZIP of Markdown files as pages of a wiki. The preview and the import are the same code,
// which ends before the first change when it is only a preview.

// MaxWikiZip is the size of the ZIP. It is read where the upload is kept, never whole into memory.
const MaxWikiZip = 256 << 20

const (
	maxZipEntries  = 10_000
	maxZipPages    = 5_000
	maxZipUnpacked = 1 << 30
	// maxZipText holds for the texts of all pages together, which are in memory at once.
	maxZipText = 64 << 20
	// A path has room for as many of the longest names of an export as there are levels.
	maxZipLevels = 20
	maxZipPath   = 2500
	// maxZipDirectory is read before anything is known about the number of entries.
	maxZipDirectory = 16 << 20
	// maxZipListed is how many of what was left out an answer names. It counts all.
	maxZipListed = 1000
)

type WikiImportInput struct {
	// ParentID is the page below which the new ones come, or empty for the top level.
	ParentID string
	// NewPage is the title of a page that is made to hold them, or empty.
	NewPage string
	// DryRun only says what would happen.
	DryRun bool
	File   io.ReaderAt
	Size   int64
}

type WikiImport struct {
	Pages []ImportedPage `json:"pages" doc:"In the order of the tree, a page before those below it"`
	Files int            `json:"files" doc:"The files that the pages use"`
	// PageID is where the new pages begin.
	PageID       *string        `json:"page_id" doc:"The first new page. Null in a dry run"`
	Missing      []MissingLink  `json:"missing" doc:"Links that lead nowhere and stay as they are, at most 1,000"`
	MissingCount int            `json:"missing_count"`
	LeftOut      []LeftOutEntry `json:"left_out" doc:"Files that are not taken, at most 1,000"`
	LeftOutCount int            `json:"left_out_count"`
	WikiLinks    int            `json:"wiki_links" doc:"Links of the form [[Page]], which stay as text"`
	Settings     int            `json:"settings" doc:"Pages with a block of settings on top of which something is not taken"`
	Confirmed    int            `json:"confirmed" doc:"Pages of an export that somebody confirmed there. Nobody did here"`
}

type ImportedPage struct {
	Path     string  `json:"path" doc:"In the ZIP. A folder without a page of its own ends with /, and the page that holds all is empty"`
	Parent   *string `json:"parent" doc:"The path of the page above"`
	Title    string  `json:"title"`
	Icon     string  `json:"icon"`
	State    string  `json:"state" enum:"draft,published"`
	Archived bool    `json:"archived"`
	PageID   *string `json:"page_id" doc:"Null in a dry run"`
}

type MissingLink struct {
	Path   string `json:"path"`
	Target string `json:"target"`
}

type LeftOutEntry struct {
	Path   string `json:"path"`
	Reason string `json:"reason" enum:"unused,hidden,too_large,not_text,name,encoding,deep,twice,link,encrypted,broken"`
}

// wikiPage is a page to be, from a file or for a folder.
type wikiPage struct {
	path string
	id   string
	// at is the place of its file in the ZIP.
	at int

	title, icon, body string
	draft, archived   bool
	// titled says that the title was in the text, and not only the name of the file.
	titled bool
	// Of an export: paths of the page above, of the one that replaces it, and of files that
	// the text does not use, in NFC like all paths here.
	above, replacedBy string
	attached          []string

	name     string // for the order
	parent   *wikiPage
	children []*wikiPage
	// text is the body with the links as they are here, and files are what it uses.
	text  string
	files []File
	// mentions is found before the transaction, because reading long texts takes a while.
	mentions refs.Refs
}

// wikiFile is a file that a page can use.
type wikiFile struct {
	path  string
	entry *zip.File
	// hidden is the first part of the path with a dot in front, if there is one.
	hidden string
	seen   bool // it was looked at, and it is fine unless bad says why not
	bad    string
	used   bool
	saved  File
}

type wikiReader struct {
	s   *Service
	in  WikiImportInput
	res WikiImport
	// own says that it is an export of Kura.
	own bool
	// unpacked and text are how many bytes were read.
	unpacked, text int64

	sources []*wikiPage
	files   []*wikiFile
	entries map[*wikiPage]*zip.File
	// all pages, those above before those below, and which of them are at the top.
	pages, tops []*wikiPage
	// places has the pages, files and folders that links can lead to.
	places index[any]
	// names are those of files in an export that the path cannot say.
	names map[string]string
}

// MayImportPages checks before the file is read whether the caller can write in the wiki.
func (s *Service) MayImportPages(ctx context.Context, a Actor, spaceID string) error {
	_, err := s.space(ctx, s.DB.Q(), a, spaceID, canWrite)
	return err
}

// ImportPages makes pages from a ZIP of Markdown files, all or none. It notifies nobody.
func (s *Service) ImportPages(ctx context.Context, a Actor, spaceID string, in WikiImportInput) (WikiImport, error) {
	a.Via = "import"
	aboutMany(ctx)
	if err := s.mayImportBelow(ctx, s.DB.Q(), a, spaceID, in.ParentID); err != nil {
		return WikiImport{}, err
	}
	if in.NewPage != "" {
		var err error
		if in.NewPage, err = line("Title", strings.Join(strings.Fields(in.NewPage), " "), 1, 300); err != nil {
			return WikiImport{}, err
		}
	}
	r := &wikiReader{s: s, in: in}
	if err := r.read(ctx); err != nil {
		return WikiImport{}, err
	}
	if !in.DryRun {
		for _, p := range r.pages {
			p.mentions = refs.Parse(p.text)
		}
		if err := s.DB.Tx(ctx, func(q *store.Q) error { return r.write(ctx, q, a, spaceID) }); err != nil {
			return WikiImport{}, err
		}
		r.res.PageID = &r.tops[0].id
	}
	r.report()
	return r.res, nil
}

func (s *Service) mayImportBelow(ctx context.Context, q *store.Q, a Actor, spaceID, parentID string) error {
	if _, err := s.space(ctx, q, a, spaceID, canWrite); err != nil || parentID == "" {
		return err
	}
	return checkParentPage(ctx, q, spaceID, parentID)
}

// read finds out everything about the new pages and stores the content of their files.
func (r *wikiReader) read(ctx context.Context) error {
	if err := r.open(); err != nil {
		return err
	}
	if err := r.texts(ctx); err != nil {
		return err
	}
	// What turns out not to fit is left out, which changes the tree and the links.
	for {
		r.plant()
		again, err := r.resolve(ctx)
		if err != nil {
			return err
		}
		if !again {
			break
		}
	}
	if len(r.sources) == 0 {
		return invalid("The ZIP has no Markdown files that can be imported")
	}
	if len(r.pages) > maxZipPages {
		return errTooManyPages
	}
	hidden := map[string]bool{}
	for _, f := range r.files {
		switch {
		case f.bad != "":
			// Named already.
		case f.used:
			r.res.Files++
		case f.hidden == "":
			r.leaveOut(f.path, "unused")
		case !hidden[f.hidden]:
			hidden[f.hidden] = true
			r.leaveOut(f.hidden, "hidden")
		}
	}
	return nil
}

var (
	errNoZip          = invalid("The file is not a ZIP file")
	errTooManyEntries = invalid("The ZIP can have 10,000 entries")
	errTooManyPages   = invalid("An import can have 5,000 pages")
	errTooMuchText    = invalid("The texts of all pages can have 64 MB together")
	errUnpacked       = invalid("The files in the ZIP can have 1 GB together when unpacked")
)

// limitedAt refuses to read more than some bytes until the limit is taken away.
type limitedAt struct {
	io.ReaderAt
	left int64
	open bool
}

func (l *limitedAt) ReadAt(p []byte, at int64) (int, error) {
	if !l.open {
		if l.left -= int64(len(p)); l.left < 0 {
			return 0, errTooManyEntries
		}
	}
	return l.ReaderAt.ReadAt(p, at)
}

var driveRe = regexp.MustCompile(`^[A-Za-z]:`)

// open reads the directory of the ZIP and sorts its entries into pages and files.
func (r *wikiReader) open() error {
	in := &limitedAt{ReaderAt: r.in.File, left: maxZipDirectory}
	z, err := zip.NewReader(in, r.in.Size)
	if errors.Is(err, errTooManyEntries) {
		return errTooManyEntries
	}
	// Names that lead out of the ZIP are sorted out below.
	if err != nil && !errors.Is(err, zip.ErrInsecurePath) {
		return errNoZip
	}
	in.open = true
	if len(z.File) > maxZipEntries {
		return errTooManyEntries
	}
	r.own = z.Comment == zipMark
	r.entries, r.names = map[*wikiPage]*zip.File{}, map[string]string{}

	type entry struct {
		path string
		at   int
	}
	var kept []entry
	seen := map[string]bool{}
	for at, f := range z.File {
		name := strings.ReplaceAll(f.Name, `\`, "/")
		if strings.HasSuffix(name, "/") {
			continue
		}
		shown := norm.NFC.String(strings.ToValidUTF8(name, "\ufffd"))
		parts := strings.Split(shown, "/")
		base := parts[len(parts)-1]
		// What systems add by themselves is no loss.
		if parts[0] == "__MACOSX" || base == ".DS_Store" || base == "Thumbs.db" || strings.HasPrefix(base, "._") {
			continue
		}
		p := path.Clean(shown)
		reason := ""
		switch mode := f.Mode(); {
		case !utf8.ValidString(f.Name):
			reason = "encoding"
		case strings.HasPrefix(name, "/") || driveRe.MatchString(name) || slices.Contains(parts, "..") || strings.ContainsFunc(name, func(r rune) bool { return r < ' ' || r == 0x7f }):
			reason = "name"
		case len(p) > maxZipPath || strings.Count(p, "/") >= maxZipLevels:
			reason = "deep"
		case mode&fs.ModeType != 0:
			reason = "link"
		case f.Flags&1 != 0:
			reason = "encrypted"
		case seen[p]:
			reason = "twice"
		}
		if reason != "" {
			r.leaveOut(shown, reason)
			continue
		}
		seen[p] = true
		kept = append(kept, entry{p, at})
	}

	// One folder around everything says nothing.
	outer := ""
	if len(kept) > 0 && !r.own {
		outer, _, _ = strings.Cut(kept[0].path, "/")
		outer += "/"
		for _, e := range kept {
			if !strings.HasPrefix(e.path, outer) {
				outer = ""
				break
			}
		}
	}
	for _, e := range kept {
		f, p := z.File[e.at], strings.TrimPrefix(e.path, outer)
		hidden := ""
		end := 0
		for part := range strings.SplitSeq(p, "/") {
			if end += len(part); part[0] == '.' {
				hidden = p[:end]
				break
			}
			end++
		}
		ext := strings.ToLower(path.Ext(p))
		if hidden != "" || (ext != ".md" && ext != ".markdown") || r.own && strings.HasPrefix(p, zipFiles+"/") {
			r.files = append(r.files, &wikiFile{path: p, entry: f, hidden: hidden})
			continue
		}
		page := &wikiPage{path: p, id: store.NewID(), at: e.at}
		r.sources = append(r.sources, page)
		r.entries[page] = f
	}
	if len(r.sources) > maxZipPages {
		return errTooManyPages
	}
	return nil
}

func (r *wikiReader) leaveOut(path, reason string) {
	r.res.LeftOutCount++
	if len(r.res.LeftOut) < maxZipListed {
		r.res.LeftOut = append(r.res.LeftOut, LeftOutEntry{path, reason})
	}
}

// load copies the content of an entry. bad says why it cannot be taken. The sizes in the ZIP
// can be wrong, so what is read counts.
func (r *wikiReader) load(ctx context.Context, f *zip.File, limit int64, to func(io.Reader) error) (bad string, err error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	in, err := f.Open()
	if err != nil {
		return "broken", nil
	}
	defer in.Close()
	c := &countedReader{in: in, left: maxZipUnpacked - r.unpacked}
	err = to(io.LimitReader(c, limit+1))
	r.unpacked += c.read
	switch {
	case c.failed == errUnpacked:
		return "", errUnpacked
	case c.failed != nil:
		return "broken", nil
	case c.read > limit:
		return "too_large", nil
	}
	return "", err
}

// countedReader keeps the error of the ZIP apart from those of whoever writes.
type countedReader struct {
	in         io.Reader
	read, left int64
	failed     error
}

func (c *countedReader) Read(p []byte) (int, error) {
	n, err := c.in.Read(p)
	if c.read += int64(n); c.read > c.left {
		err = errUnpacked
	}
	if err != nil && err != io.EOF {
		c.failed = err
	}
	return n, err
}

var wikiLinkRe = regexp.MustCompile(`\[\[[^\[\]\n]+\]\]`)

// texts reads all pages.
func (r *wikiReader) texts(ctx context.Context) error {
	// The links of an export are longer than those in Kura.
	const limit = 4 * maxBody
	kept := r.sources[:0]
	for _, p := range r.sources {
		var raw []byte
		bad, err := r.load(ctx, r.entries[p], limit, func(in io.Reader) (err error) {
			raw, err = io.ReadAll(in)
			return err
		})
		if err != nil {
			return err
		}
		if bad == "" && (!utf8.Valid(raw) || slices.Contains(raw, 0)) {
			bad = "not_text"
		}
		if bad != "" {
			r.leaveOut(p.path, bad)
			continue
		}
		if r.text += int64(len(raw)); r.text > maxZipText {
			return errTooMuchText
		}
		r.understand(p, string(raw))
		kept = append(kept, p)
	}
	r.sources = kept
	return nil
}

// understand takes the title and the settings from a text.
func (r *wikiReader) understand(p *wikiPage, text string) {
	text = strings.ReplaceAll(strings.TrimPrefix(text, "\ufeff"), "\r\n", "\n")
	block, text := cutSettings(text)
	lost := false
	for _, line := range block {
		name, value, _ := strings.Cut(line, ":")
		value = strings.TrimSpace(value)
		taken := true
		switch name {
		case "title":
			p.title = pageTitle(yamlText(value))
			p.titled = p.title != ""
			taken = p.titled
		case "icon":
			icon, err := iconName(yamlText(value))
			p.icon, taken = icon, err == nil
		case "state":
			p.draft = yamlText(value) == "draft"
			taken = p.draft || yamlText(value) == "published"
		case "parent":
			p.above, taken = norm.NFC.String(yamlText(value)), r.own
		case "replaced_by":
			p.replacedBy, taken = norm.NFC.String(yamlText(value)), r.own
		case "files":
			taken = r.own && json.Unmarshal([]byte(value), &p.attached) == nil
			for i, v := range p.attached {
				p.attached[i] = norm.NFC.String(v)
			}
		case "file_names":
			var names map[string]string
			taken = r.own && json.Unmarshal([]byte(value), &names) == nil
			for at, v := range names {
				r.names[norm.NFC.String(at)] = v
			}
		case "confirmed":
			if taken = r.own; taken {
				r.res.Confirmed++
			}
		case "confirmed_by":
			taken = r.own
		default:
			taken = false
		}
		lost = lost || !taken
	}
	if lost {
		r.res.Settings++
	}
	if !r.own {
		text = strings.Trim(blankStart.ReplaceAllString(text, ""), "\n")
		if o := refs.NewOutline(text); len(o.Headings) > 0 {
			// The title of a page stands above its text, so a heading that says it again goes.
			h := o.Headings[0]
			if title := pageTitle(h.Text); h.Level == 1 && h.First == 0 && title != "" && (!p.titled || p.title == title) {
				p.title, p.titled = title, true
				text = strings.TrimLeft(strings.Join(o.Lines[h.End:], "\n"), "\n")
			}
		}
		refs.OutsideCode(text, func(part string) string {
			r.res.WikiLinks += len(wikiLinkRe.FindAllStringIndex(part, -1))
			return part
		})
	}
	p.body = text
}

var (
	blankStart = regexp.MustCompile(`^(?:[ \t]*\n)+`)
	settingRe  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_ .-]*:(?:[ \t]|$)`)
	blockRe    = regexp.MustCompile(`^[|>][-+0-9]*(?:[ \t]+#.*)?$`)
)

// cutSettings parts a text from the block of settings on top of it, between two lines of
// dashes. lines are those that begin a setting. A line across a page is no such block.
func cutSettings(text string) (lines []string, rest string) {
	first := true
	at := 0
	for line := range strings.Lines(text) {
		at += len(line)
		line = strings.TrimRight(line, " \t\n")
		switch {
		case first:
			if line != "---" {
				return nil, text
			}
			first = false
		case line == "---" || line == "...":
			return lines, strings.TrimPrefix(text[at:], "\n")
		case line == "" || line[0] == '#' || line[0] == ' ' || line[0] == '\t' || line[0] == '-':
			// Empty, a comment, or more of the setting above.
			if len(lines) == 0 && line != "" && line[0] != '#' {
				return nil, text
			}
		case settingRe.MatchString(line):
			lines = append(lines, line)
		case len(lines) == 0:
			return nil, text
		}
	}
	return nil, text
}

// yamlText reads a value on one line, with and without quotes.
func yamlText(v string) string {
	switch {
	case strings.HasPrefix(v, `"`):
		var s string
		if json.NewDecoder(strings.NewReader(v)).Decode(&s) == nil {
			return s
		}
		return strings.Trim(v, `"`)
	case strings.HasPrefix(v, "'"):
		s := strings.ReplaceAll(v[1:], "''", "\x00")
		s, _, _ = strings.Cut(s, "'")
		return strings.ReplaceAll(s, "\x00", "'")
	case blockRe.MatchString(v), strings.HasPrefix(v, "#"):
		return ""
	}
	if i := strings.Index(v, " #"); i >= 0 {
		v = v[:i]
	}
	return strings.TrimSpace(v)
}

// pageTitle fits what a file says into a title. It is empty when nothing is left.
func pageTitle(v string) string {
	v, err := line("Title", strings.Join(strings.Fields(v), " "), 1, len(v))
	if err != nil {
		return ""
	}
	if chars := []rune(v); len(chars) > 300 {
		v = strings.TrimSpace(string(chars[:300]))
	}
	return v
}

// titleOf is the title that the name of a file gives to a page.
func titleOf(base string) string { return cmp.Or(pageTitle(norm.NFC.String(base)), "Untitled") }

func withoutExt(p string) string { return strings.TrimSuffix(p, path.Ext(p)) }

// index holds the pages or files at paths.
type index[T any] struct{ exact, folded map[string]T }

func newIndex[T any]() index[T] { return index[T]{map[string]T{}, map[string]T{}} }

// add keeps what is there already.
func (x index[T]) add(p string, v T) {
	if _, ok := x.exact[p]; !ok {
		x.exact[p] = v
	}
	if p = strings.ToLower(p); !has(x.folded, p) {
		x.folded[p] = v
	}
}

func (x index[T]) find(p string) (T, bool) {
	if v, ok := x.exact[p]; ok {
		return v, true
	}
	v, ok := x.folded[strings.ToLower(p)]
	return v, ok
}

func has[T any](m map[string]T, k string) bool { _, ok := m[k]; return ok }

// plant makes the tree. The page of a folder is the one with its name beside it, else the
// README or index in it, else an empty one.
func (r *wikiReader) plant() {
	named, start := newIndex[*wikiPage](), newIndex[*wikiPage]()
	for _, ext := range []string{".md", ".markdown"} {
		for _, p := range r.sources {
			p.parent, p.children = nil, nil
			if strings.EqualFold(path.Ext(p.path), ext) {
				named.add(withoutExt(p.path), p)
			}
		}
	}
	for _, name := range []string{"readme", "index"} {
		for _, p := range r.sources {
			if dir, base := path.Split(withoutExt(p.path)); dir != "" && !r.own && strings.EqualFold(base, name) {
				if d := strings.TrimSuffix(dir, "/"); !has(start.exact, d) {
					start.exact[d] = p
				}
			}
		}
	}

	r.pages, r.tops = nil, nil
	var root *wikiPage
	if r.in.NewPage != "" {
		root = &wikiPage{id: store.NewID(), at: -1, title: r.in.NewPage}
	}
	owners := map[string]*wikiPage{}
	var owner func(dir string, at int) *wikiPage
	owner = func(dir string, at int) *wikiPage {
		if dir == "." || r.own && dir == zipArchived {
			return root
		}
		if o, ok := owners[dir]; ok {
			return o
		}
		o, ok := named.find(dir)
		if !ok {
			o, ok = start.exact[dir]
		}
		if !ok {
			o = &wikiPage{path: dir + "/", id: store.NewID(), at: at}
			o.parent = owner(path.Dir(dir), at)
			r.pages = append(r.pages, o)
		}
		owners[dir] = o
		return o
	}
	for _, p := range r.sources {
		dir := path.Dir(p.path)
		o := owner(dir, p.at)
		p.name = path.Base(withoutExt(p.path))
		if o == p {
			// The README of a folder stands where the folder does.
			p.name = path.Base(dir)
			o = owner(path.Dir(dir), p.at)
		}
		if !p.titled {
			p.title = titleOf(p.name)
		}
		p.parent = o
		r.pages = append(r.pages, p)
	}
	byPath := newIndex[*wikiPage]()
	for _, p := range r.pages {
		if base, ok := strings.CutSuffix(p.path, "/"); ok {
			p.name = path.Base(base)
			p.title = titleOf(p.name)
		}
		p.archived = r.own && strings.HasPrefix(p.path, zipArchived+"/")
		byPath.add(p.path, p)
	}
	// An archived page can stand below one that is not, and the other way round.
	for _, p := range r.pages {
		if above, ok := byPath.exact[p.above]; ok && p.above != "" && !above.within(p) {
			p.parent = above
		}
	}
	for _, p := range r.pages {
		if p.parent == nil {
			r.tops = append(r.tops, p)
		} else {
			p.parent.children = append(p.parent.children, p)
		}
	}
	if root != nil {
		r.tops = []*wikiPage{root}
	}

	names := collate.New(language.Und, collate.Numeric)
	order := func(a, b *wikiPage) int {
		if r.own {
			return cmp.Compare(a.at, b.at)
		}
		return cmp.Or(names.CompareString(a.name, b.name), cmp.Compare(a.path, b.path))
	}
	r.pages = nil
	var walk func(list []*wikiPage)
	walk = func(list []*wikiPage) {
		slices.SortStableFunc(list, order)
		for _, p := range list {
			r.pages = append(r.pages, p)
			walk(p.children)
		}
	}
	walk(r.tops)

	// Where links can lead.
	places := newIndex[any]()
	for _, p := range r.sources {
		places.add(p.path, p)
	}
	for _, f := range r.files {
		if f.bad == "" {
			places.add(f.path, f)
		}
	}
	for _, dir := range slices.Sorted(maps.Keys(owners)) {
		places.add(dir, owners[dir])
	}
	if readme, ok := byPath.folded["readme.md"]; ok {
		places.add(".", readme)
	}
	r.places = places
}

// within reports whether p is other or stands below it.
func (p *wikiPage) within(other *wikiPage) bool {
	for ; p != nil; p = p.parent {
		if p == other {
			return true
		}
	}
	return false
}

var schemeRe = regexp.MustCompile(`^(?:[A-Za-z][A-Za-z0-9+.-]*:|//)`)

// place finds what a relative address in a page means.
func (r *wikiReader) place(from, address string) (to any) {
	address, _, _ = strings.Cut(address, "?")
	dir := path.Dir(from)
	names := []string{address}
	if decoded, err := url.PathUnescape(address); err == nil {
		names = []string{decoded, address}
	}
	for _, name := range names {
		name = norm.NFC.String(strings.ReplaceAll(name, `\`, "/"))
		if rest, ok := strings.CutPrefix(name, "/"); ok {
			name = path.Clean(rest)
		} else {
			name = path.Join(dir, name)
		}
		for _, ext := range []string{"", ".md", ".markdown"} {
			if v, ok := r.places.find(name + ext); ok {
				return v
			}
		}
	}
	return nil
}

// resolve points the links of all pages to the new pages and files. again says that
// something had to be left out, so that the tree and the links are not right any more.
func (r *wikiReader) resolve(ctx context.Context) (again bool, err error) {
	r.res.Missing, r.res.MissingCount = nil, 0
	for _, f := range r.files {
		f.used = false
	}
	missing := func(p *wikiPage, target string) {
		r.res.MissingCount++
		if len(r.res.Missing) < maxZipListed {
			r.res.Missing = append(r.res.Missing, MissingLink{p.path, target})
		}
	}
	tooLarge := map[*wikiPage]bool{}
	for _, p := range r.pages {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		p.files = nil
		own := map[*wikiFile]string{}
		// take gives the page a file of its own and returns its address, or nothing.
		take := func(f *wikiFile) (string, error) {
			if err := r.keep(ctx, f); err != nil {
				return "", err
			}
			if f.bad != "" {
				again = true
				return "", nil
			}
			if own[f] == "" {
				f.used = true
				row := f.saved
				row.ID = store.NewID()
				own[f] = filesPath + row.ID
				p.files = append(p.files, row)
			}
			return own[f], nil
		}
		p.text = refs.Retarget(p.body, func(l refs.Link, address string) (string, bool) {
			if err != nil || l.Kind == refs.BracketsLink {
				return "", false
			}
			// An export has the full address of what is not in it.
			if target := l.Target.Of(p.body); r.s.Cfg.BaseURL != "" && strings.HasPrefix(target, r.s.Cfg.BaseURL+"/") {
				local := strings.TrimPrefix(target, r.s.Cfg.BaseURL)
				m := localLink.FindStringSubmatch(local)
				return local, m != nil && oneOf(m[1], "p", "i", "u")
			}
			where, fragment, _ := strings.Cut(address, "#")
			if where == "" || schemeRe.MatchString(where) {
				return "", false
			}
			target := ""
			switch to := r.place(p.path, where).(type) {
			case *wikiPage:
				if l.Kind != refs.PictureLink {
					target = "/p/" + to.id
				}
			case *wikiFile:
				target, err = take(to)
			}
			if target == "" {
				missing(p, address)
				return "", false
			}
			if fragment != "" {
				target += "#" + escapeFragment(fragment)
			}
			return target, true
		})
		if err != nil {
			return false, err
		}
		for _, name := range p.attached {
			f, ok := r.places.exact[name].(*wikiFile)
			if !ok {
				missing(p, name)
			} else if _, err := take(f); err != nil {
				return false, err
			}
		}
		if len(p.text) > maxBody {
			tooLarge[p] = true
			r.leaveOut(p.path, "too_large")
		}
	}
	if len(tooLarge) > 0 {
		again = true
		r.sources = slices.DeleteFunc(r.sources, func(p *wikiPage) bool { return tooLarge[p] })
	}
	return again, nil
}

// escapeFragment writes the part behind # so that it cannot end the link.
func escapeFragment(v string) string {
	var out strings.Builder
	for i := range len(v) {
		if c := v[i]; c <= ' ' || strings.IndexByte("()<>\\\"&", c) >= 0 {
			fmt.Fprintf(&out, "%%%02X", c)
		} else {
			out.WriteByte(c)
		}
	}
	return out.String()
}

// keep reads a file that a page uses, once, and stores its content unless this is a dry run.
// Content that no page gets in the end goes with the daily cleaning.
func (r *wikiReader) keep(ctx context.Context, f *wikiFile) error {
	if f.seen {
		return nil
	}
	f.seen = true
	name := path.Base(f.path)
	if exact, err := line("File name", r.names[f.path], 1, 255); err == nil && !strings.ContainsAny(exact, `/\`) {
		name = exact
	}
	name, err := line("File name", name, 1, 255)
	if err != nil {
		f.bad = "name"
		r.leaveOut(f.path, f.bad)
		return nil
	}
	bad, err := r.load(ctx, f.entry, r.s.Cfg.MaxUploadBytes, func(in io.Reader) (err error) {
		if r.in.DryRun {
			_, err = io.Copy(io.Discard, in)
			return err
		}
		f.saved, err = r.s.saveFile(ctx, name, in)
		return err
	})
	if err != nil {
		return err
	}
	if f.bad = bad; bad != "" {
		r.leaveOut(f.path, bad)
	}
	return nil
}

// write adds the pages.
func (r *wikiReader) write(ctx context.Context, q *store.Q, a Actor, spaceID string) error {
	if err := shareStandards(ctx, q, spaceID); err != nil {
		return err
	}
	if err := q.Lock(ctx, "spaces", spaceID); err != nil {
		return err
	}
	if err := r.s.mayImportBelow(ctx, q, a, spaceID, r.in.ParentID); err != nil {
		return err
	}
	sp, err := r.s.space(ctx, q, a, spaceID, canWrite)
	if err != nil {
		return err
	}
	now := r.s.clock().UnixMilli()
	below := optional(r.in.ParentID)
	where, args := siblings(spaceID, below)
	top, err := nextRank(ctx, q, "pages", where, args...)
	if err != nil {
		return err
	}
	ranks := map[*wikiPage]string{}
	rank := func(p *wikiPage) (string, error) {
		last, ok := ranks[p.parent]
		var err error
		if !ok && p.parent == nil {
			last = top
		} else {
			last, err = store.RankBetween(last, "")
		}
		ranks[p.parent] = last
		return last, err
	}
	for _, p := range r.pages {
		row := Page{PageNode: PageNode{ID: p.id, SpaceID: spaceID, ParentID: below, Title: p.title, Icon: p.icon, State: "published", UpdatedAt: now, Revision: 1},
			Body: p.text, CreatedBy: &a.UserID, UpdatedBy: &a.UserID, CreatedAt: now}
		if p.parent != nil {
			row.ParentID = &p.parent.id
		}
		if p.draft {
			row.State = "draft"
		}
		if p.archived {
			row.ArchivedAt = &now
		}
		if row.Rank, err = rank(p); err != nil {
			return err
		}
		if err := q.Insert(ctx, "pages", "id, space_id, parent_id, title, icon, body, state, created_by, updated_by, rank, revision, archived_at, created_at, updated_at",
			row.ID, row.SpaceID, row.ParentID, row.Title, row.Icon, row.Body, row.State, row.CreatedBy, row.UpdatedBy, row.Rank, row.Revision, row.ArchivedAt, now, now); err != nil {
			return err
		}
		if err := insertRevision(ctx, q, a, row, "", now); err != nil {
			return err
		}
		if err := indexPage(ctx, q, sp, row); err != nil {
			return err
		}
		for _, f := range p.files {
			f.WorkspaceID, f.PageID, f.UploadedBy = &sp.WorkspaceID, &p.id, &a.UserID
			if err := insertFile(ctx, q, f); err != nil {
				return err
			}
		}
		if _, err := insertEvent(ctx, q, a, pageEvent(sp, p.id, "page.created")); err != nil {
			return err
		}
	}
	if err := r.connect(ctx, q, a, sp); err != nil {
		return err
	}
	// Open browsers load the tree once.
	return r.s.announce(ctx, q, a, Event{WorkspaceID: sp.WorkspaceID, ProjectID: sp.ProjectID, Kind: "page.created"})
}

// connect links the pages with each other, with the issues they mention and with the pages
// that replace them.
func (r *wikiReader) connect(ctx context.Context, q *store.Q, a Actor, sp Space) error {
	made := map[string]*wikiPage{}
	for _, p := range r.pages {
		made[p.id] = p
	}
	// Many pages mention the same issue or page. An empty ID is one that the caller cannot see.
	issues, others := map[string]string{}, map[string]bool{}
	for _, p := range r.pages {
		for _, key := range p.mentions.IssueKeys {
			id, known := issues[key]
			if !known {
				var err error
				if id, err = issueByKey(ctx, q, sp.WorkspaceID, key); err == nil {
					_, _, err = r.s.issue(ctx, q, a, id, canRead)
				}
				if errors.Is(err, errNotFound) {
					id = ""
				} else if err != nil {
					return err
				}
				issues[key] = id
			}
			if id != "" {
				if err := linkPageIssue(ctx, q, p.id, id, "mention"); err != nil {
					return err
				}
			}
		}
		for _, id := range p.mentions.PageIDs {
			visible, known := others[id]
			if made[id] != nil {
				visible, known = id != p.id, true
			}
			if !known {
				_, at, err := r.s.page(ctx, q, a, id, canRead)
				if err != nil && !errors.Is(err, errNotFound) {
					return err
				}
				visible = err == nil && at.WorkspaceID == sp.WorkspaceID
				others[id] = visible
			}
			if visible {
				if err := q.Exec(ctx, `INSERT INTO page_links (from_page_id, to_page_id) VALUES (?, ?) ON CONFLICT DO NOTHING`, p.id, id); err != nil {
					return err
				}
			}
		}
	}
	next := map[*wikiPage]*wikiPage{}
	for _, p := range r.pages {
		by, _ := r.places.exact[p.replacedBy].(*wikiPage)
		circle := false
		for at := by; at != nil && !circle; at = next[at] {
			circle = at == p
		}
		if by == nil || circle || by.draft || p.replacedBy == "" {
			continue
		}
		next[p] = by
		if err := q.Exec(ctx, `UPDATE pages SET replaced_by = ? WHERE id = ?`, by.id, p.id); err != nil {
			return err
		}
	}
	return nil
}

// report fills in the pages.
func (r *wikiReader) report() {
	r.res.Pages = make([]ImportedPage, len(r.pages))
	for i, p := range r.pages {
		out := ImportedPage{Path: p.path, Title: p.title, Icon: p.icon, State: "published", Archived: p.archived}
		if p.parent != nil {
			out.Parent = &p.parent.path
		}
		if p.draft {
			out.State = "draft"
		}
		if !r.in.DryRun {
			out.PageID = &p.id
		}
		r.res.Pages[i] = out
	}
	r.res.Missing, r.res.LeftOut = orEmpty(r.res.Missing), orEmpty(r.res.LeftOut)
}
