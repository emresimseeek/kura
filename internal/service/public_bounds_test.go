package service

import (
	"context"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/store"
	"github.com/emresimseeek/kura/internal/store/storetest"
)

// alone is each on SQLite for a test that measures what the whole process allocates: it does not
// call t.Parallel, so no other test runs beside it.
func alone(t *testing.T) *env {
	t.Helper()
	db := storetest.Empty(t, store.SQLite)
	if err := db.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	e := &env{Service: newService(t, db), t: t}
	e.owner = e.person("Olga Owner")
	e.ws = must(e.CreateWorkspace(t.Context(), e.owner, WorkspaceInput{Name: ptr("Nova Works")}))(t)
	e.p = e.project("Nova", "NOVA")
	return e
}

// allocated is how many bytes fn takes from the heap.
func allocated(fn func()) uint64 {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	fn()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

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

// Many files of one long page cost one reading of its text, not one for each.
func TestPublicPageReadsAnOwningPageOnce(t *testing.T) {
	e := alone(t)
	page, first := e.publicPage(strings.Repeat("word ", 40_000))
	files := []string{first}
	var images strings.Builder
	for range 499 {
		id := store.NewID()
		files = append(files, id)
		images.WriteString(fileImage(id))
		e.sql(`INSERT INTO files (id, workspace_id, page_id, uploaded_by, name, mime_type, size, sha256, created_at)
			VALUES (?, ?, ?, ?, 'a.png', 'image/png', 1, 'x', 1)`, id, e.ws.ID, page, e.owner.UserID)
	}
	e.sql(`UPDATE pages SET body = body || ? WHERE id = ?`, images.String(), page)
	var shown PublicPage
	took := allocated(func() { shown = e.showing(files...) })
	if n := strings.Count(shown.Body, "/files/"); n != len(files) {
		t.Fatalf("shows %d files, want %d", n, len(files))
	}
	// A text for each file would be 500 times 220 KB, more than 100 MB.
	if took > 60<<20 {
		t.Errorf("allocated %d MB", took>>20)
	}
}

// A list of release notes reads each text when it is its turn, ends early when they are long,
// and is read on from where it ended without leaving a version out.
func TestPublicReleaseListEndsEarly(t *testing.T) {
	e := alone(t)
	ctx := context.Background()
	must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{PublicReleaseNotes: ptr(true)}))(t)
	const versions, long = 60, 400_000
	for i := range versions {
		must(e.PublishRelease(ctx, e.owner, e.p.ID, PublishInput{Name: "v" + strconv.Itoa(i),
			Notes: ptr(strings.Repeat("word ", long/5))}))(t)
	}
	var list PublicReleaseList
	took := allocated(func() { list = must(e.PublicReleases(ctx, "198.51.100.1", e.p.ID, versions, 0))(t) })
	if len(list.Items) != visitorAnswerBytes/long || list.Total != versions {
		t.Fatalf("%d of %d versions", len(list.Items), list.Total)
	}
	// All notes at once would be 24 MB before the first is prepared.
	if took > 20<<20 {
		t.Errorf("allocated %d MB", took>>20)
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
}
