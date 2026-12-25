package service

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const png = "\x89PNG\r\n\x1a\n"

// upload stores a file that no text uses yet.
func (e *env) upload(a Actor, content string) File {
	e.t.Helper()
	return must(e.AddWorkspaceFile(e.t.Context(), a, e.ws.ID, "picture.png", strings.NewReader(png+content)))(e.t)
}

// read returns the content of a file, or the code of the refusal.
func (e *env) read(a Actor, id string) string {
	e.t.Helper()
	_, in, err := e.OpenFile(e.t.Context(), a, id)
	if err != nil {
		return codeOf(err)
	}
	defer in.Close()
	raw := must(io.ReadAll(in))(e.t)
	return strings.TrimPrefix(string(raw), png)
}

// age makes everything that is stored look older.
func (e *env) age(d time.Duration) {
	e.t.Helper()
	at := time.Now().Add(-d)
	e.sql(`UPDATE files SET created_at = ?`, at.UnixMilli())
	e.ok(filepath.Walk(e.Cfg.FilesDir(), func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		return os.Chtimes(path, at, at)
	}))
}

func (e *env) blobs() int {
	n := 0
	e.ok(e.Files.List(e.t.Context(), func(string, time.Time, int64) error { n++; return nil }))
	return n
}

func image(f File) string { return "![picture](" + f.URL + ")" }

func TestCleanUpOfFiles(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		up := map[string]File{}
		for _, name := range []string{"unused", "issue", "comment", "page", "template", "standard", "shared"} {
			up[name] = e.upload(e.owner, name)
		}
		is := e.issue("With a picture", IssueInput{Description: ptr(image(up["issue"]))})
		must(e.AddComment(ctx, e.owner, is.ID, "", image(up["comment"]), ""))(t)
		space := e.space(e.p.ID)
		must(e.CreatePage(ctx, e.owner, space, NewPageInput{Title: "Page", Body: ptr(image(up["page"]))}))(t)
		tpl := must(e.CreateTemplate(ctx, e.owner, e.ws.ID, TemplateInput{Name: ptr("Report"), Body: ptr(image(up["template"]))}))(t)
		must(e.CreateStandard(ctx, e.owner, e.ws.ID, WorkspaceStandardInput{TypeName: ptr("Incident"), StandardInput: StandardInput{Body: ptr(image(up["standard"]))}}))(t)
		attached := must(e.AddFile(ctx, e.owner, is.ID, "", "notes.txt", strings.NewReader("attached")))(t)
		// The same content twice is stored once.
		twin := must(e.AddFile(ctx, e.owner, is.ID, "", "same.png", strings.NewReader(png+"unused")))(t)
		must(e.SetAvatar(ctx, e.owner, "old.png", strings.NewReader(png+"old face")))(t)
		old := e.oneText(`SELECT id FROM files WHERE name = 'old.png'`)
		must(e.SetAvatar(ctx, e.owner, "new.png", strings.NewReader(png+"new face")))(t)
		avatar := e.oneText(`SELECT avatar_file_id FROM users WHERE id = ?`, e.owner.UserID)
		before := e.blobs()

		// What is new may still be waiting for its text.
		e.ok(e.CleanUp(ctx))
		if e.read(e.owner, up["unused"].ID) != "unused" || e.blobs() != before {
			t.Error("a new upload was removed")
		}

		e.age(25 * time.Hour)
		e.ok(e.CleanUp(ctx))
		for _, name := range []string{"unused", "shared"} {
			if got := e.read(e.owner, up[name].ID); got != "not_found" {
				t.Errorf("the unused upload %s: %s", name, got)
			}
		}
		if got := e.read(e.owner, old); got != "not_found" {
			t.Errorf("the replaced avatar: %s", got)
		}
		for _, name := range []string{"issue", "comment", "page", "template", "standard"} {
			if got := e.read(e.owner, up[name].ID); got != name {
				t.Errorf("the file of the %s: %s", name, got)
			}
		}
		if e.read(e.owner, attached.ID) != "attached" || e.read(e.owner, twin.ID) != "unused" || e.read(e.owner, avatar) != "new face" {
			t.Error("a file in use was removed")
		}
		// Gone are the replaced avatar and the content of "shared".
		if got := e.blobs(); got != before-2 {
			t.Errorf("%d of %d files are stored", got, before)
		}

		// A page made from a template keeps its picture without the template.
		page := must(e.CreatePage(ctx, e.owner, space, NewPageInput{Title: "From template", TemplateID: &tpl.ID}))(t)
		copied := must(e.DuplicateIssue(ctx, e.owner, is.ID, nil))(t)
		e.ok(e.DeleteTemplate(ctx, e.owner, tpl.ID))
		e.ok(e.DeleteIssue(ctx, e.owner, is.ID, false))
		e.sql(`UPDATE issues SET deleted_at = ? WHERE id = ?`, time.Now().AddDate(0, 0, -31).UnixMilli(), is.ID)
		e.age(25 * time.Hour)
		e.ok(e.CleanUp(ctx))
		if len(page.Files) != 1 || e.read(e.owner, page.Files[0].ID) != "template" || !strings.Contains(page.Body, page.Files[0].URL) {
			t.Errorf("the picture from the template is gone: %+v", page.Files)
		}
		if len(copied.Files) != 1 || e.read(e.owner, copied.Files[0].ID) != "issue" {
			t.Errorf("the picture of the copied issue is gone: %+v", copied.Files)
		}
		for _, id := range []string{up["issue"].ID, up["comment"].ID, attached.ID, twin.ID, up["template"].ID} {
			if got := e.read(e.owner, id); got != "not_found" {
				t.Errorf("a file of something deleted: %s", got)
			}
		}
		if got := e.blobs(); got != before-2-3 {
			t.Errorf("%d of %d files are stored at the end", got, before)
		}
	})
}

func TestAccessToFiles(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		other := e.project("Other", "OTHER")
		member, limited := e.join("Mia Member", "member"), e.join("Lars Limited", "member", other.ID)
		outsider := e.person("Oscar Outsider")
		waiting := e.upload(e.owner, "waiting")
		for _, a := range []Actor{member, limited, outsider, {}} {
			if got := e.read(a, waiting.ID); got == "waiting" {
				t.Errorf("%s reads an upload of someone else", a.Name)
			}
		}
		// Naming the file of someone else in a text does not hand it over.
		must(e.CreateIssue(ctx, member, e.p.ID, IssueInput{Title: ptr("Thief"), Description: ptr(image(waiting))}))(t)
		if got := e.read(member, waiting.ID); got != "not_found" {
			t.Errorf("a file was taken over by naming it: %s", got)
		}
		is := e.issue("Mine", IssueInput{Description: ptr(image(waiting))})
		if e.read(member, waiting.ID) != "waiting" || e.read(limited, waiting.ID) != "not_found" || e.read(outsider, waiting.ID) != "not_found" {
			t.Error("a file follows other rules than its issue")
		}
		e.refused(e.DeleteFile(ctx, limited, waiting.ID), "not_found")
		_, err := e.AddFile(ctx, e.owner, is.ID, "", "big.bin", io.LimitReader(zeros{}, e.Cfg.MaxUploadBytes+1))
		e.refused(err, "too_large")
	})
}

func TestUploadsRefuseWhenDiskSpaceLow(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		is := e.issue("Space", IssueInput{})
		key := e.key(e.owner, "", []string{ScopeRead, ScopeWrite})
		key.Via = "mcp"
		body := png + "payload"
		setSpace := func(free, total uint64, ok bool) {
			e.diskSpace = func() (uint64, uint64, bool, error) { return free, total, ok, nil }
		}

		// Floor is 1 GiB on a 100 GiB volume (5% would be 5 GiB).
		const largeVol = uint64(100) << 30
		setSpace((1<<30)-1, largeVol, true)
		e.refused(skip(e.AddFile(ctx, e.owner, is.ID, "", "a.png", strings.NewReader(body))), "no_space")
		e.refused(skip(e.AddWorkspaceFile(ctx, e.owner, e.ws.ID, "a.png", strings.NewReader(body))), "no_space")
		e.refused(skip(e.SetAvatar(ctx, e.owner, "a.png", strings.NewReader(body))), "no_space")
		e.refused(skip(e.PrepareUpload(ctx, key, is.ID, "", "", "a.png", int64(len(body)))), "no_space")

		// Floor is 5% (50 MiB) on a 1 GiB volume (smaller than 1 GiB).
		const smallVol = uint64(1) << 30
		floor5 := smallVol / 20
		// Enough free space before the upload, but the file pushes it below the floor.
		setSpace(floor5+uint64(len(body)-1), smallVol, true)
		e.refused(skip(e.AddWorkspaceFile(ctx, e.owner, e.ws.ID, "b.png", strings.NewReader(body))), "no_space")
		e.refused(skip(e.PrepareUpload(ctx, key, is.ID, "", "", "b.png", int64(len(body)))), "no_space")

		// A ticket prepared while space was fine is refused at upload time when space drops.
		setSpace(floor5+1024, smallVol, true)
		ticket := must(e.PrepareUpload(ctx, key, is.ID, "", "", "c.png", int64(len(body))))(t)
		setSpace(floor5+uint64(len(body)-1), smallVol, true)
		e.refused(skip(e.UploadFile(ctx, ticketToken(ticket), "192.0.2.9", int64(len(body)), strings.NewReader(body))), "no_space")

		// Exactly at the floor succeeds.
		setSpace(floor5+uint64(len(body)), smallVol, true)
		must(e.AddWorkspaceFile(ctx, e.owner, e.ws.ID, "ok.png", strings.NewReader(body)))(t)

		// Unknown volume space (S3) is not blocked.
		setSpace(0, 0, false)
		must(e.AddWorkspaceFile(ctx, e.owner, e.ws.ID, "s3.png", strings.NewReader(body)))(t)
	})
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

// oneText reads a single text.
func (e *env) oneText(query string, args ...any) string {
	e.t.Helper()
	var out string
	e.ok(e.DB.Q().Get(e.t.Context(), &out, query, args...))
	return out
}
