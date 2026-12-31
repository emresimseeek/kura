package service

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/config"
	"github.com/emresimseeek/kura/internal/store"
)

type zipEntry struct{ name, content string }

func zipOf(t *testing.T, comment string, entries ...zipEntry) []byte {
	t.Helper()
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	if err := z.SetComment(comment); err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		w := must(z.Create(e.name))(t)
		must(io.WriteString(w, e.content))(t)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// previewed reads a ZIP as a dry run does. That needs no database.
func previewed(t *testing.T, raw []byte, newPage string) (*wikiReader, error) {
	t.Helper()
	s := &Service{Cfg: config.Config{BaseURL: "http://kura.test", MaxUploadBytes: 1000}}
	r := &wikiReader{s: s, in: WikiImportInput{DryRun: true, NewPage: newPage, File: bytes.NewReader(raw), Size: int64(len(raw))}}
	err := r.read(t.Context())
	r.report()
	return r, err
}

// drawn is the tree with a level for each two spaces.
func (r *wikiReader) drawn() []string {
	out := []string{}
	for _, p := range r.pages {
		level := 0
		for at := p.parent; at != nil; at = at.parent {
			level++
		}
		out = append(out, strings.Repeat("  ", level)+p.title)
	}
	return out
}

func TestImportTrees(t *testing.T) {
	const own = zipMark
	for _, c := range []struct {
		name, comment, newPage string
		entries                []zipEntry
		tree                   []string
		leftOut                []LeftOutEntry
	}{
		{name: "numbers, letters and case in the order", entries: []zipEntry{{"10 b.md", ""}, {"2 a.md", ""}, {"Zebra.md", ""}, {"apple.markdown", ""}, {"Örnek.md", ""}},
			tree: []string{"2 a", "10 b", "apple", "Örnek", "Zebra"}},
		{name: "titles", entries: []zipEntry{
			{"a.md", "---\ntitle: 'It''s: one' # why\ntags: [x]\n---\n# Two\n"}, {"b.md", "\ufeff\r\n# The *name* of `b` #\r\n\r\nText"}, {"c.md", "Text\n\n# Later"},
			{"d.md", "---\ntitle: \"Quote \\\" and \\u00fc\"\n---\nText"}, {"e.md", "Under\n===\n"}, {"f.md", "---\ntitle: >-\n  Long\n---\n"},
			{"g.md", "---\n\nA line on top\n\n---\n"}, {"h.md", "## Two"}, {"i.md", strings.Repeat("ü", 400)}, {"j.md", "# " + strings.Repeat("ü", 400)}},
			tree: []string{"It's: one", "The name of b", "c", `Quote " and ü`, "Under", "f", "g", "h", "i", strings.Repeat("ü", 300)}},
		{name: "folders", entries: []zipEntry{
			{"Guides/Setup.md", ""}, {"Guides.md", ""}, {"docs/README.md", "# Documents"}, {"docs/one.md", ""}, {"docs/index.md", ""}, {"api/index.md", "Text"},
			{"api/v1/get.md", ""}, {"README.md", ""}, {"img/a.png", ""}},
			tree:    []string{"api", "  v1", "    get", "Documents", "  index", "  one", "Guides", "  Setup", "README"},
			leftOut: []LeftOutEntry{{"img/a.png", "unused"}}},
		{name: "one folder around everything", newPage: "Handbook", entries: []zipEntry{{"docs-main/a.md", ""}, {"docs-main/b/c.md", ""}, {"__MACOSX/._a.md", ""}, {"docs-main/.DS_Store", ""}},
			tree: []string{"Handbook", "  a", "  b", "    c"}},
		{name: "names in another form", entries: []zipEntry{{"U\u0308ber.md", ""}, {"\u00dcber/a.md", ""}, {"GUIDE/a.md", ""}, {"guide.md", ""}},
			tree: []string{"guide", "  a", "Über", "  a"}},
		{name: "names that lead elsewhere", entries: []zipEntry{{"../a.md", ""}, {"/b.md", ""}, {`C:\c.md`, ""}, {`d\e.md`, ""}, {"f\xff.md", ""}, {"g.md", ""}, {"g.md", ""}, {"h\n.md", ""},
			{strings.Repeat("a/", 20) + "i.md", ""}, {"./j.md", ""}},
			tree: []string{"d", "  e", "g", "j"},
			leftOut: []LeftOutEntry{{"../a.md", "name"}, {"/b.md", "name"}, {"C:/c.md", "name"}, {"f\ufffd.md", "encoding"}, {"g.md", "twice"}, {"h\n.md", "name"},
				{strings.Repeat("a/", 20) + "i.md", "deep"}}},
		{name: "contents that are no text", entries: []zipEntry{{"a.md", "\xff\xfe"}, {"b.md", "a\x00b"}, {"c.md", strings.Repeat("a", maxBody+1)}, {"c/d.md", ""}, {"e.md", strings.Repeat("a", maxBody)}},
			tree: []string{"c", "  d", "e"}, leftOut: []LeftOutEntry{{"a.md", "not_text"}, {"b.md", "not_text"}, {"c.md", "too_large"}}},
		{name: "hidden files count once", entries: []zipEntry{{".git/a", ""}, {".git/b.md", ""}, {"a.md", ""}, {"b/.c/d", ""}},
			tree: []string{"a"}, leftOut: []LeftOutEntry{{".git", "hidden"}, {"b/.c", "hidden"}}},
		{name: "an export", comment: own, entries: []zipEntry{{"B.md", "# Not a title"}, {"B/10.md", ""}, {"B/2.md", ""}, {"B/README.md", ""}, {"A.md", ""}, {"_archived/Old.md", ""},
			{"_archived/Below.md", "---\nparent: \"B/2.md\"\n---\n"}, {"_archived/Own.md", "---\nparent: \"_archived/Own.md\"\n---\n"}},
			tree: []string{"B", "  10", "  2", "    Below", "  README", "A", "Old", "Own"}},
		{name: "an export with many levels", comment: own, entries: []zipEntry{{"A.md", ""}, {"A/B.md", ""}, {"A/B/" + strings.Repeat("c/", 25) + "D.md", ""}, {strings.Repeat("a", maxZipPath) + ".md", ""}},
			tree: slices.Concat([]string{"A", "  B"}, levels("c", 2, 25), []string{strings.Repeat("  ", 27) + "D"}), leftOut: []LeftOutEntry{{strings.Repeat("a", maxZipPath) + ".md", "deep"}}},
		{name: "paths of an export in another form", comment: own, entries: []zipEntry{{"O\u0308n.md", ""}, {"_archived/Old.md", "---\nparent: \"O\u0308n.md\"\n---\n"}},
			tree: []string{"Ön", "  Old"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, err := previewed(t, zipOf(t, c.comment, c.entries...), c.newPage)
			if err != nil {
				t.Fatal(err)
			}
			if got := r.drawn(); !slices.Equal(got, c.tree) {
				t.Errorf("the tree is\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(c.tree, "\n"))
			}
			if !slices.Equal(r.res.LeftOut, c.leftOut) && len(r.res.LeftOut)+len(c.leftOut) > 0 {
				t.Errorf("left out: %q, want %q", r.res.LeftOut, c.leftOut)
			}
		})
	}
}

// levels are pages with the same title, each below the one before.
func levels(title string, first, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = strings.Repeat("  ", first+i) + title
	}
	return out
}

func TestImportLinks(t *testing.T) {
	long := strings.Repeat("a", 1001)
	r, err := previewed(t, zipOf(t, "",
		zipEntry{"a.md", "[b](sub/b.md#part) [b](<./sub/B C.md> 'title') [up](/sub/) [ext](sub/b) ![p](img/p%20q.png?raw=true#w=20) [x]\n\n[x]: ../sub/b.md\n[y]: sub\\b.md\n"},
		zipEntry{"sub/b.md", "[a](../A.md) ![p](../img/p%20q.png) [none](gone.md) [out](../../a.md) [web](https://example.com/a.md) [mail](mailto:a@example.com) [here](#part)\n`[a](../a.md)` [[a]] `[[b]]`\n\n```\n[a](../a.md)\n```\n"},
		zipEntry{"sub/B C.md", "![big](../img/big.png) [p](http://kura.test/p/abc-1#x) [f](http://kura.test/api/v1/files/1) ![page](b.md)"},
		zipEntry{"img/p q.png", "picture"}, zipEntry{"img/big.png", long}, zipEntry{"img/none.png", ""}), "")
	if err != nil {
		t.Fatal(err)
	}
	// Names for the new IDs.
	text := map[string]string{}
	var ids []string
	for _, p := range r.pages {
		ids = append(ids, "/p/"+p.id, "/p/"+p.path)
		for _, f := range p.files {
			ids = append(ids, filesPath+f.ID, "FILE")
		}
	}
	for _, p := range r.pages {
		text[p.path] = strings.NewReplacer(ids...).Replace(p.text)
	}
	for path, want := range map[string]string{
		"a.md":       "[b](/p/sub/b.md#part) [b](/p/sub/B C.md 'title') [up](/p/sub/) [ext](/p/sub/b.md) ![p](FILE#w=20) [x]\n\n[x]: ../sub/b.md\n[y]: /p/sub/b.md",
		"sub/b.md":   "[a](/p/a.md) ![p](FILE) [none](gone.md) [out](../../a.md) [web](https://example.com/a.md) [mail](mailto:a@example.com) [here](#part)\n`[a](../a.md)` [[a]] `[[b]]`\n\n```\n[a](../a.md)\n```",
		"sub/B C.md": "![big](../img/big.png) [p](/p/abc-1#x) [f](http://kura.test/api/v1/files/1) ![page](b.md)",
	} {
		if text[path] != want {
			t.Errorf("%s is\n%s\nwant\n%s", path, text[path], want)
		}
	}
	if want := []MissingLink{{"a.md", "../sub/b.md"}, {"sub/b.md", "gone.md"}, {"sub/b.md", "../../a.md"}, {"sub/B C.md", "../img/big.png"}, {"sub/B C.md", "b.md"}}; !sameItems(r.res.Missing, want) {
		t.Errorf("missing: %q", r.res.Missing)
	}
	if want := []LeftOutEntry{{"img/big.png", "too_large"}, {"img/none.png", "unused"}}; !slices.Equal(r.res.LeftOut, want) {
		t.Errorf("left out: %q", r.res.LeftOut)
	}
	if r.res.Files != 1 || r.res.WikiLinks != 1 {
		t.Errorf("%d files and %d links between brackets", r.res.Files, r.res.WikiLinks)
	}
}

func sameItems[T comparable](got, want []T) bool {
	return len(got) == len(want) && !slices.ContainsFunc(want, func(v T) bool { return !slices.Contains(got, v) })
}

// A ZIP can say about itself what it wants.
func TestImportHostileZip(t *testing.T) {
	refused := func(raw []byte, want error) {
		t.Helper()
		if _, err := previewed(t, raw, ""); err != want {
			t.Errorf("got %v, want %v", err, want)
		}
	}
	refused([]byte("no ZIP"), errNoZip)
	refused(nil, errNoZip)
	many := make([]zipEntry, maxZipEntries+1)
	for i := range many {
		many[i] = zipEntry{strings.Repeat("a", 1+i%50) + "/" + strings.Repeat("b", 1+i/50), ""}
	}
	refused(zipOf(t, "", many...), errTooManyEntries)

	// A few paths with very many folders, which only an export can have.
	deep := make([]zipEntry, 6)
	for i := range deep {
		deep[i] = zipEntry{strings.Repeat(string(rune('a'+i))+"/", 1200) + "a.md", ""}
	}
	refused(zipOf(t, zipMark, deep...), errTooManyPages)

	// Links can become longer than they were in the ZIP.
	long := &wikiReader{pages: []*wikiPage{{text: strings.Repeat("a", maxZipText)}, {text: "a"}}}
	if err := long.gather(); err != errTooMuchText {
		t.Errorf("a text that became too long: %v", err)
	}

	mentions := func(n int) []zipEntry {
		out := make([]zipEntry, 0, n/500+1)
		for i := 0; i < n; i += 500 {
			var text strings.Builder
			for j := i; j < min(i+500, n); j++ {
				fmt.Fprintf(&text, "NOVA-%d ", j+1)
			}
			// The same ones again count once.
			out = append(out, zipEntry{fmt.Sprintf("%d.md", i), text.String()}, zipEntry{fmt.Sprintf("%d again.md", i), text.String()})
		}
		return out
	}
	refused(zipOf(t, "", mentions(maxZipMentions)...), nil)
	refused(zipOf(t, "", append(mentions(maxZipMentions), zipEntry{"one more.md", "[p](http://kura.test/p/x)"})...), errTooManyRefs)

	// Pictures that are too large, each found under the name of the one before.
	alike := func(n int) []zipEntry {
		out := []zipEntry{{"a.md", "![a](abcdefgh.png)"}}
		for i := range n {
			name := []byte("abcdefgh")
			for bit := range name {
				if i>>bit&1 == 1 {
					name[bit] -= 'a' - 'A'
				}
			}
			out = append(out, zipEntry{string(name) + ".png", strings.Repeat("a", 1001)})
		}
		return out
	}
	if r, err := previewed(t, zipOf(t, "", alike(3)...), ""); err != nil || len(r.res.LeftOut) != 3 {
		t.Errorf("three pictures that are too large: %v, %q", err, r.res.LeftOut)
	}
	if _, err := previewed(t, zipOf(t, "", alike(maxZipRounds+1)...), ""); codeOf(err) != "invalid" {
		t.Errorf("many pictures that are too large: %v", err)
	}

	if _, err := previewed(t, zipOf(t, "", zipEntry{"a.png", ""}), ""); codeOf(err) != "invalid" {
		t.Errorf("a ZIP without pages: %v", err)
	}

	// The directory says that the page is short, and that the sum of the other is another.
	raw := zipOf(t, "", zipEntry{"a.md", strings.Repeat("a", 5000)}, zipEntry{"b.md", "text"}, zipEntry{"c.md", ""})
	at := bytes.Index(raw, []byte("PK\x01\x02"))
	binary.LittleEndian.PutUint32(raw[at+24:], 10)
	at += 4 + bytes.Index(raw[at+4:], []byte("PK\x01\x02"))
	raw[at+16]++
	r, err := previewed(t, raw, "")
	if err != nil || !slices.Equal(r.drawn(), []string{"c"}) || !slices.Equal(r.res.LeftOut, []LeftOutEntry{{"a.md", "broken"}, {"b.md", "broken"}}) {
		t.Errorf("%v, %q, %q", err, r.drawn(), r.res.LeftOut)
	}

	var out bytes.Buffer
	z := zip.NewWriter(&out)
	link := &zip.FileHeader{Name: "link.md"}
	link.SetMode(0o777 | 1<<27)
	must(must(z.CreateHeader(link))(t).Write([]byte("/etc/passwd")))(t)
	must(z.CreateHeader(&zip.FileHeader{Name: "secret.md", Flags: 1}))(t)
	must(z.Create("a.md"))(t)
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if r, err := previewed(t, out.Bytes(), ""); err != nil || !slices.Equal(r.res.LeftOut, []LeftOutEntry{{"link.md", "link"}, {"secret.md", "encrypted"}}) {
		t.Errorf("%v, %q", err, r.res.LeftOut)
	}
}

func (e *env) wikiZipOf(a Actor, space string) []byte {
	e.t.Helper()
	var out bytes.Buffer
	e.ok(must(e.ExportSpace(e.t.Context(), a, space))(e.t).Write(&out))
	return out.Bytes()
}

func contentsOf(t *testing.T, raw []byte) map[string]string {
	t.Helper()
	z := must(zip.NewReader(bytes.NewReader(raw), int64(len(raw))))(t)
	out := map[string]string{}
	for _, f := range z.File {
		in := must(f.Open())(t)
		out[f.Name] = string(must(io.ReadAll(in))(t))
	}
	return out
}

func (e *env) importWiki(a Actor, space string, raw []byte, in WikiImportInput) (WikiImport, error) {
	in.File, in.Size = bytes.NewReader(raw), int64(len(raw))
	return e.ImportPages(e.t.Context(), a, space, in)
}

// What a wiki can hold comes back from its export as it was.
func TestWikiThereAndBack(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		space := e.space(e.p.ID)
		is := e.issue("Named", IssueInput{})
		page := func(title, body, parent string) PageDetail {
			return must(e.CreatePage(ctx, e.owner, space, NewPageInput{Title: title, Body: &body, ParentID: &parent}))(t)
		}
		change := func(id string, in PageInput) { must(e.UpdatePage(ctx, e.owner, id, in))(t) }

		z := page("Z first", "", "")
		a := page("A: second / part?", "", "")
		page("Same", "one", a.ID)
		page("same", "two", a.ID)
		page("README", "# Kept heading\n\ntext", a.ID)
		picture := must(e.AddFile(ctx, e.owner, "", a.ID, "a (b) & c.png", strings.NewReader("\x89PNG\r\n\x1a\n")))(t)
		must(e.AddFile(ctx, e.owner, "", z.ID, "notes.md", strings.NewReader("# A file, not a page")))(t)
		rich := strings.Join([]string{
			"---", "looks: like a block", "---",
			"| " + strings.Repeat("a wide column | ", 14), "|" + strings.Repeat("---|", 14), "| [z](/p/" + z.ID + ") |" + strings.Repeat(" b |", 13), "",
			"<details open>", "<summary>Label</summary>", "", "![p](/api/v1/files/" + picture.ID + "#w=320)", "", "</details>", "",
			"> [!WARNING]", "> " + is.Key + " and [@Olga Owner](/u/" + e.owner.UserID + ")", "",
			"```issues", "project_id: " + e.p.ID, "category: !done", "```", "",
			"`[z](/p/" + z.ID + ")` [issue](/i/" + is.Key + ") [part](/p/" + z.ID + "#a-part)", "", "[x]: /p/" + z.ID, "", ""}, "\n")
		change(a.ID, PageInput{Body: &rich, Icon: ptr("rocket")})
		draft, old, below := page("Draft", "", ""), page("Old", "text", ""), page("Below", "", z.ID)
		change(draft.ID, PageInput{State: ptr("draft")})
		change(old.ID, PageInput{ReplacedBy: &a.ID})
		change(below.ID, PageInput{Archived: ptr(true)})
		must(e.ConfirmPage(ctx, e.owner, z.ID, 1))(t)

		first := e.wikiZipOf(e.owner, space)
		again := e.project("Again", "AGAIN")
		to := e.space(again.ID)
		preview := must(e.importWiki(e.owner, to, first, WikiImportInput{DryRun: true}))(t)
		if n := e.count(`SELECT COUNT(*) FROM pages WHERE space_id = ?`, to); n != 0 || preview.PageID != nil {
			t.Fatalf("the preview made %d pages", n)
		}
		done := must(e.importWiki(e.owner, to, first, WikiImportInput{}))(t)
		if len(done.Pages) != 8 || len(done.Pages) != len(preview.Pages) || done.Files != 2 || done.MissingCount+done.LeftOutCount+done.Settings != 0 || done.Confirmed != 1 {
			t.Errorf("imported: %+v", done)
		}
		confirmed := regexp.MustCompile(`(?m)^---\nconfirmed: .*\nconfirmed_by: .*\n---\n\n|^confirmed(_by)?: .*\n`)
		before, after := contentsOf(t, first), contentsOf(t, e.wikiZipOf(e.owner, to))
		if len(before) != len(after) {
			t.Errorf("%d files, and %d after the way back", len(before), len(after))
		}
		// The files have the numbers of their pages.
		number := regexp.MustCompile(`_files/[0-9]+/`)
		plain := func(files map[string]string) map[string]string {
			out := map[string]string{}
			for name, text := range files {
				out[number.ReplaceAllString(name, "_files/N/")] = number.ReplaceAllString(confirmed.ReplaceAllString(text, ""), "_files/N/")
			}
			return out
		}
		before, after = plain(before), plain(after)
		for name, text := range before {
			if after[name] != text {
				t.Errorf("%s was\n%s\nand is now\n%s", name, text, after[name])
			}
		}

		var body string
		tree := []string{}
		for _, p := range must(e.Pages(ctx, e.owner, to, true))(t) {
			tree = append(tree, p.Title)
			if p.Title == a.Title {
				body = must(e.Page(ctx, e.owner, p.ID))(t).Body
			}
			if p.Title == "Old" && (p.ReplacedBy == nil || *p.ReplacedBy.Title != a.Title) || p.Confirmed != nil {
				t.Errorf("%s is %+v", p.Title, p)
			}
			if p.Title == "Below" && (p.ArchivedAt == nil || p.ParentID == nil) {
				t.Errorf("the archived page is %+v", p)
			}
		}
		slices.Sort(tree)
		if want := []string{a.Title, "Below", "Draft", "Old", "README", "Same", "Z first", "same"}; !slices.Equal(tree, want) {
			t.Errorf("the pages are %q", tree)
		}
		ids := regexp.MustCompile(`/(p|files)/[0-9a-f-]+`)
		if ids.ReplaceAllString(body, "/ID") != ids.ReplaceAllString(rich, "/ID") {
			t.Errorf("the text is\n%s", body)
		}
		if n := e.count(`SELECT COUNT(*) FROM page_issues WHERE issue_id = ? AND page_id IN (SELECT id FROM pages WHERE space_id = ?)`, is.ID, to); n != 1 {
			t.Errorf("%d pages are linked to the issue", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM page_links WHERE from_page_id IN (SELECT id FROM pages WHERE space_id = ?)`, to); n != 1 {
			t.Errorf("%d links between the pages", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE via = 'import' AND kind = 'page.created'`); n != len(done.Pages) {
			t.Errorf("%d entries in the history", n)
		}
	})
}

// Names that a path cannot say, and links with the full address, survive the way back too.
func TestWikiNamesThereAndBack(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		space := e.space(e.p.ID)
		page := func(title, body, parent string) PageDetail {
			return must(e.CreatePage(ctx, e.owner, space, NewPageInput{Title: title, Body: &body, ParentID: &parent}))(t)
		}
		const composed, apart = "G\u00f6r\u00fc\u015fme", "Go\u0308ru\u0308s\u0327me"
		one, two := page(composed, "", ""), page(apart, "", "")
		page("Below one", "", one.ID)
		page("Below two", "", two.ID)
		old := page("Old", "", "")
		must(e.UpdatePage(ctx, e.owner, old.ID, PageInput{ReplacedBy: &two.ID}))(t)
		names := []string{apart + ".txt", "Plan: Q1? (final).txt", ".env.example", strings.Repeat("\u00e7", 90) + ".pdf", "same.txt"}
		files := page("Files", "", "")
		var used File
		for _, name := range names {
			used = must(e.AddFile(ctx, e.owner, "", files.ID, name, strings.NewReader("x")))(t)
		}
		base := e.Cfg.BaseURL
		text := "[words](" + base + "/p/" + one.ID + "#part) <" + base + "/p/" + one.ID + "> [f](" + base + "/api/v1/files/" + used.ID + ") [other](" + base + "/i/NONE-1)"
		must(e.UpdatePage(ctx, e.owner, files.ID, PageInput{Body: &text}))(t)

		raw := e.wikiZipOf(e.owner, space)
		paths := slices.Collect(maps.Keys(contentsOf(t, raw)))
		if !slices.ContainsFunc(paths, func(p string) bool { return strings.HasSuffix(p, "\u00e7.pdf") && len(path.Base(p)) <= 120 }) {
			t.Errorf("the long name has no extension: %q", paths)
		}
		to := e.space(e.project("Again", "AGAIN").ID)
		done := must(e.importWiki(e.owner, to, raw, WikiImportInput{}))(t)
		if done.LeftOutCount+done.MissingCount+done.Settings != 0 {
			t.Errorf("not all came back: %+v", done)
		}
		ids := map[string]string{}
		for _, p := range done.Pages {
			ids[p.Title] = *p.PageID
		}
		for title, above := range map[string]string{"Below one": composed, "Below two": apart} {
			if p := must(e.Page(ctx, e.owner, ids[title]))(t); ids[above] == "" || deref(p.ParentID) != ids[above] {
				t.Errorf("%q is not below %q", title, above)
			}
		}
		if p := must(e.Page(ctx, e.owner, ids["Old"]))(t); p.ReplacedBy == nil || *p.ReplacedBy.ID != ids[apart] {
			t.Errorf("the old page is replaced by %+v", p.ReplacedBy)
		}
		p := must(e.Page(ctx, e.owner, ids["Files"]))(t)
		var got []string
		for _, f := range p.Files {
			if got = append(got, f.Name); f.Name == "same.txt" {
				used = f
			}
		}
		if !sameItems(got, names) {
			t.Errorf("the files are %q", got)
		}
		if want := "[words](/p/" + ids[composed] + "#part) <" + base + "/p/" + one.ID + "> [f](/api/v1/files/" + used.ID + ") [other](/i/NONE-1)"; p.Body != want {
			t.Errorf("the text is\n%s\nwant\n%s", p.Body, want)
		}
	})
}

// What the texts mention is linked once it is there and the importer can see it.
func TestImportMentions(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		mia := e.join("Mia Member", "member")
		is, moved := e.issue("Here", IssueInput{}), e.issue("Moved", IssueInput{})
		other := e.project("Other", "OTHER")
		must(e.TransferIssue(ctx, e.owner, moved.ID, TransferInput{ProjectID: other.ID}))(t)
		secret := e.project("Secret", "SECRET")
		must(e.UpdateProject(ctx, e.owner, secret.ID, ProjectInput{Visibility: ptr("private")}))(t)
		hidden := must(e.CreateIssue(ctx, e.owner, secret.ID, IssueInput{Title: ptr("Hidden")}))(t)
		space := e.space(e.p.ID)
		page := func(space, state string) string {
			return must(e.CreatePage(ctx, e.owner, space, NewPageInput{Title: "A page", State: &state}))(t).ID
		}
		seen, closed := page(space, "draft"), page(e.space(secret.ID), "published")

		text := strings.Join([]string{is.Key, moved.Key, hidden.Key, "NOVA-99999", "UTF-8", "[a](/p/" + seen + ") [b](/p/" + closed + ") [c](/p/none)"}, " ")
		text = strings.ReplaceAll(text, "(/p/", "("+e.Cfg.BaseURL+"/p/")
		res := must(e.importWiki(mia, space, zipOf(t, "", zipEntry{"a.md", text}, zipEntry{"b.md", text}), WikiImportInput{}))(t)
		for _, p := range res.Pages {
			var issues, pages []string
			e.ok(e.DB.Q().Select(ctx, &issues, `SELECT issue_id FROM page_issues WHERE page_id = ?`, *p.PageID))
			e.ok(e.DB.Q().Select(ctx, &pages, `SELECT to_page_id FROM page_links WHERE from_page_id = ?`, *p.PageID))
			if !sameItems(issues, []string{is.ID, moved.ID}) || !slices.Equal(pages, []string{seen}) {
				t.Errorf("%s is linked to the issues %q and the pages %q", p.Path, issues, pages)
			}
		}
	})
}

// Between the look before the transaction and the pages something can go away.
func TestImportMentionsGone(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		is, space := e.issue("Gone", IssueInput{}), e.space(e.p.ID)
		raw := zipOf(t, "", zipEntry{"a.md", is.Key})
		r := &wikiReader{s: e.Service, in: WikiImportInput{File: bytes.NewReader(raw), Size: int64(len(raw))}}
		e.ok(r.read(ctx))
		r.mentions = must(e.seenMentions(ctx, e.DB.Q(), e.owner, e.ws.ID, r.mentions))(t)
		if r.mentions.issues[is.Key] != is.ID {
			t.Fatalf("found %+v", r.mentions)
		}
		e.ok(e.DB.Q().Exec(ctx, `DELETE FROM issues WHERE id = ?`, is.ID))
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error { return r.write(ctx, q, e.owner, space) }))
		if n := e.count(`SELECT COUNT(*) FROM page_issues WHERE page_id = ?`, r.pages[0].id); n != 0 {
			t.Errorf("%d links to an issue that is gone", n)
		}
	})
}

// TestImportOnePage covers a Markdown file that is no ZIP.
func TestImportOnePage(t *testing.T) {
	for _, x := range []struct{ name, text, title, refused string }{
		{"Nova_ Ölçek ve mimari.md", "Text", "Nova_ Ölçek ve mimari", ""},
		{"notes.MARKDOWN", "# Plan\n\nText", "Plan", ""},
		{"README.md", "Text", "README", ""},
		{`C:\docs\.hidden.md`, "Text", "hidden", ""},
		{".md", "Text", "Untitled", ""},
		{"a.md", "a\x00b", "", "The file is not text in UTF-8"},
		{"a.md", "\xff\xfe", "", "The file is not text in UTF-8"},
		{"a.md", strings.Repeat("a", maxBody+1), "", "The file is too long for one page"},
		{"a.md", strings.Repeat("a", 4*maxBody+1), "", "The file is too long for one page"},
		{"a.html", "<p>Text</p>", "", "The file is neither a ZIP nor a Markdown file"},
	} {
		in := WikiImportInput{DryRun: true, Name: x.name, File: strings.NewReader(x.text), Size: int64(len(x.text))}
		err := in.zipped()
		r := &wikiReader{s: &Service{Cfg: config.Config{BaseURL: "http://kura.test", MaxUploadBytes: 1000}}, in: in}
		if err == nil {
			err = r.read(t.Context())
		}
		if x.refused != "" {
			if err == nil || err.Error() != x.refused {
				t.Errorf("%q: %v, want %q", x.name, err, x.refused)
			}
			continue
		}
		if err != nil {
			t.Errorf("%q: %v", x.name, err)
		} else if got := r.drawn(); !slices.Equal(got, []string{x.title}) {
			t.Errorf("%q: %q", x.name, got)
		}
	}
}

func TestImportPagesRights(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		space := e.space(e.p.ID)
		raw := zipOf(t, "", zipEntry{"a.md", "![p](p.png) [@V](http://kura.test/u/x)"}, zipEntry{"b.md", "![p](p.png)"}, zipEntry{"p.png", "x"})
		vic := e.join("Vic Viewer", "viewer")
		e.refused(e.MayImportPages(ctx, vic, space), "forbidden")
		e.refused(skip(e.importWiki(vic, space, raw, WikiImportInput{DryRun: true})), "forbidden")
		e.refused(e.MayImportPages(ctx, e.person("Eve Else"), space), "not_found")
		e.refused(e.MayImportPages(ctx, e.key(e.owner, "", []string{"read"}), space), "forbidden")

		other := must(e.CreatePage(ctx, e.owner, e.space(e.project("Other", "OTHER").ID), NewPageInput{Title: "Other"}))(t)
		e.refused(skip(e.importWiki(e.owner, space, raw, WikiImportInput{ParentID: other.ID})), "not_found")
		gone := must(e.CreatePage(ctx, e.owner, space, NewPageInput{Title: "Gone"}))(t)
		e.ok(e.DeletePage(ctx, e.owner, gone.ID, false))
		e.refused(skip(e.importWiki(e.owner, space, raw, WikiImportInput{ParentID: gone.ID})), "deleted")

		// Each page has a file of its own, with the same content.
		below := must(e.CreatePage(ctx, e.owner, space, NewPageInput{Title: "Below here"}))(t)
		res := must(e.importWiki(e.key(e.owner, "", nil), space, raw, WikiImportInput{ParentID: below.ID, NewPage: "All"}))(t)
		if n := e.count(`SELECT COUNT(*) FROM files WHERE page_id IN (SELECT id FROM pages WHERE parent_id = ?)`, *res.PageID); n != 2 {
			t.Errorf("%d files", n)
		}
		if p := must(e.Page(ctx, e.owner, *res.PageID))(t); p.Title != "All" || deref(p.ParentID) != below.ID || deref(p.CreatedBy) != e.owner.UserID {
			t.Errorf("the page around all is %+v", p)
		}

		// The last page cannot be written.
		r := &wikiReader{s: e.Service, in: WikiImportInput{File: bytes.NewReader(raw), Size: int64(len(raw))}}
		e.ok(r.read(ctx))
		r.pages[len(r.pages)-1].id = below.ID
		before := e.count(`SELECT COUNT(*) FROM pages`)
		if err := e.DB.Tx(ctx, func(q *store.Q) error { return r.write(ctx, q, e.owner, space) }); err == nil {
			t.Error("two pages have the same ID")
		}
		if n := e.count(`SELECT COUNT(*) FROM pages`); n != before {
			t.Errorf("%d pages were left", n-before)
		}
	})
}
