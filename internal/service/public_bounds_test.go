package service

import (
	"strconv"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/store"
)

// publicPage makes a page of the public wiki with a file of its own, which its text shows
// before more.
func (e *env) publicPage(more string) (page, file string) {
	e.t.Helper()
	p := must(e.CreatePage(e.t.Context(), e.owner, e.p.SpaceID, NewPageInput{Title: "Page", Body: ptr("")}))(e.t)
	file = store.NewID()
	e.sql(`INSERT INTO files (id, workspace_id, page_id, uploaded_by, name, mime_type, size, sha256, created_at)
		VALUES (?, ?, ?, ?, 'a.png', 'image/png', 1, 'x', 1)`, file, e.ws.ID, p.ID, e.owner.UserID)
	e.sql(`UPDATE pages SET body = ? WHERE id = ?`, fileImage(file)+more, p.ID)
	return p.ID, file
}

func fileImage(id string) string { return "![](/api/v1/files/" + id + ")\n" }

// showing makes a public page that shows the given files of other pages, and reads it.
func (e *env) showing(files ...string) PublicPage {
	e.t.Helper()
	must(e.UpdateSpace(e.t.Context(), e.owner, e.p.SpaceID, SpaceInput{PublicWiki: ptr(true)}))(e.t)
	var body strings.Builder
	for _, f := range files {
		body.WriteString(fileImage(f))
	}
	p := must(e.CreatePage(e.t.Context(), e.owner, e.p.SpaceID, NewPageInput{Title: "Shows", Body: ptr(body.String())}))(e.t)
	return must(e.PublicSpacePage(e.t.Context(), "198.51.100.1", e.p.SpaceID, p.ID))(e.t)
}

// A page shows the files of only so many other pages, and of so much text of theirs.
func TestPublicPageReadsFewOtherPages(t *testing.T) {
	for name, c := range map[string]struct {
		pages int
		text  string
		shown int
	}{
		"many pages": {visitorOtherPages + 5, "words", visitorOtherPages},
		"long pages": {5, strings.Repeat("word ", visitorOtherBytes/4/5), 3},
	} {
		t.Run(name, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				files := make([]string, c.pages)
				for i := range files {
					_, files[i] = e.publicPage(c.text)
				}
				page := e.showing(files...)
				if n := strings.Count(page.Body, "/public/spaces/"+e.p.SpaceID+"/files/"); n != c.shown {
					t.Errorf("shows %d of %d files, want %d", n, c.pages, c.shown)
				}
			})
		})
	}
}

// Many files of one page cost one reading of its text. A reading for each file would soon use up
// visitorOtherBytes and hide the rest.
func TestPublicPageReadsAnOwningPageOnce(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		page, first := e.publicPage("")
		files := []string{first}
		var images strings.Builder
		for range 299 {
			id := store.NewID()
			files = append(files, id)
			images.WriteString(fileImage(id))
			e.sql(`INSERT INTO files (id, workspace_id, page_id, uploaded_by, name, mime_type, size, sha256, created_at)
				VALUES (?, ?, ?, ?, 'a.png', 'image/png', 1, 'x', 1)`, id, e.ws.ID, page, e.owner.UserID)
		}
		if len(files)*images.Len() < 2*visitorOtherBytes {
			t.Fatal("too little text to notice a second reading")
		}
		e.sql(`UPDATE pages SET body = body || ? WHERE id = ?`, images.String(), page)
		if n := strings.Count(e.showing(files...).Body, "/files/"); n != len(files) {
			t.Fatalf("shows %d files, want %d", n, len(files))
		}
	})
}

// A list of release notes ends early when they are long, and is read on from where it ended
// without leaving a version out.
func TestPublicReleaseListEndsEarly(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{PublicReleaseNotes: ptr(true)}))(t)
		const versions, long = 7, visitorAnswerBytes * 2 / 5
		for i := range versions {
			must(e.PublishRelease(ctx, e.owner, e.p.ID, PublishInput{Name: "v" + strconv.Itoa(i),
				Notes: ptr(strings.Repeat("word ", long/5))}))(t)
		}
		list := must(e.PublicReleases(ctx, "198.51.100.1", e.p.ID, versions, 0))(t)
		if len(list.Items) != 2 || list.Total != versions {
			t.Fatalf("%d of %d versions, want 2 of %d", len(list.Items), list.Total, versions)
		}
		seen := map[string]bool{}
		for offset := 0; offset < versions; {
			part := must(e.PublicReleases(ctx, "198.51.100.2", e.p.ID, versions, offset))(t)
			if len(part.Items) == 0 {
				t.Fatalf("nothing from %d on", offset)
			}
			for _, item := range part.Items {
				seen[item.Name] = true
			}
			offset += len(part.Items)
		}
		if len(seen) != versions {
			t.Errorf("read %d of %d versions", len(seen), versions)
		}
	})
}
