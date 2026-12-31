package service

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"
)

func TestPublicReleaseNotesLifecycleAndAccess(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		now := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
		e.clock = func() time.Time { return now }

		// Off by default, identical 404 to a nonexistent project and without the project name.
		if e.p.PublicReleaseNotes {
			t.Fatal("expected public_release_notes to be false by default")
		}
		_, offErr := e.PublicReleases(ctx, "198.51.100.1", e.p.ID, 0, 0)
		_, missErr := e.PublicReleases(ctx, "198.51.100.1", "no-such-project", 0, 0)
		if offErr == nil || missErr == nil || offErr.Error() != missErr.Error() || codeOf(offErr) != "not_found" {
			t.Fatalf("off=%v miss=%v, want identical not_found", offErr, missErr)
		}
		if strings.Contains(offErr.Error(), e.p.Name) {
			t.Fatalf("off 404 leaked project name: %v", offErr)
		}

		// Non-managers, API keys, agents, and automations cannot change the switch.
		member := e.join("Mia Member", "member")
		viewer := e.join("Vera Viewer", "viewer")
		outsider := e.person("Oscar Outsider")
		e.refused(skip(e.UpdateProject(ctx, member, e.p.ID, ProjectInput{PublicReleaseNotes: ptr(true)})), "forbidden")
		e.refused(skip(e.UpdateProject(ctx, viewer, e.p.ID, ProjectInput{PublicReleaseNotes: ptr(true)})), "forbidden")
		e.refused(skip(e.UpdateProject(ctx, outsider, e.p.ID, ProjectInput{PublicReleaseNotes: ptr(true)})), "not_found")

		ownerKey := e.key(e.owner, "", []string{ScopeRead, ScopeWrite, ScopeDelete})
		e.refused(skip(e.UpdateProject(ctx, ownerKey, e.p.ID, ProjectInput{PublicReleaseNotes: ptr(true)})), "session_required")
		e.refused(skip(e.CreateProject(ctx, ownerKey, e.ws.ID, ProjectInput{Name: ptr("KeyProj"), Key: ptr("KEYP"), PublicReleaseNotes: ptr(true)})), "session_required")

		botKey := e.agent(e.owner, "Bot")
		e.sql(`INSERT INTO project_members (project_id, user_id, role) VALUES (?, ?, 'lead')`, e.p.ID, botKey.UserID)
		e.refused(skip(e.UpdateProject(ctx, botKey, e.p.ID, ProjectInput{PublicReleaseNotes: ptr(true)})), "session_required")

		// Even a synthetic agent actor with a session (no key) must be refused.
		agentSession := Actor{UserID: botKey.UserID, Name: "Bot", Kind: "agent", Via: "web", SessionID: "s"}
		e.refused(skip(e.UpdateProject(ctx, agentSession, e.p.ID, ProjectInput{PublicReleaseNotes: ptr(true)})), "forbidden")

		// Prepare private data referenced in release notes.
		is := e.issue("HIDDEN_ISSUE_TITLE", IssueInput{})
		pg := must(e.CreatePage(ctx, e.owner, e.space(e.p.ID), NewPageInput{Title: "HIDDEN_PAGE_TITLE", Body: ptr("secret")}))(t)
		f := must(e.AddFile(ctx, e.owner, is.ID, "", "hidden-notes.txt", strings.NewReader("secret")))(t)
		sl := must(e.CreateShortLink(ctx, e.owner, "/p/"+pg.ID))(t)

		notes := strings.Join([]string{
			"Shipped stability fixes.<!-- HIDDEN_HTML_COMMENT -->",
			"- [HIDDEN_ISSUE_TITLE](/i/" + is.ID + ") (" + is.Key + ")",
			"- [HIDDEN_PAGE_TITLE](/p/" + pg.ID + ")",
			"- [hidden-notes.txt](" + f.URL + ")",
			"- [HIDDEN_SHORT](/s/" + sl.Code + ")",
		}, "\n")
		older := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{
			Name: ptr("v1.0.0"), State: ptr("released"), ReleaseDate: ptr("2026-12-01"), Notes: ptr("Initial release."),
		}))(t)
		newer := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{
			Name: ptr("v1.1.0"), State: ptr("released"), ReleaseDate: ptr("2026-12-30"), Notes: ptr(notes),
		}))(t)
		must(e.SetReleaseIssues(ctx, e.owner, newer.ID, ReleaseIssuesInput{Add: []string{is.ID}}))(t)
		planned := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{
			Name: ptr("v2.0.0"), State: ptr("planned"), Notes: ptr("PLANNED_SECRET"),
		}))(t)
		archived := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{
			Name: ptr("v0.9.0"), State: ptr("archived"), Notes: ptr("ARCHIVED_SECRET"),
		}))(t)

		// Switch on.
		updated := must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{PublicReleaseNotes: ptr(true)}))(t)
		if !updated.PublicReleaseNotes {
			t.Fatal("expected public_release_notes to be true after update")
		}
		// Still works when project visibility is workspace or private.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{Visibility: ptr("private")}))(t)

		list := must(e.PublicReleases(ctx, "198.51.100.1", e.p.ID, 0, 0))(t)
		if list.Total != 2 || len(list.Items) != 2 || list.Items[0].ID != newer.ID || list.Items[1].ID != older.ID {
			t.Fatalf("unexpected release list order/items/total: %+v", list)
		}
		detail := must(e.PublicRelease(ctx, "198.51.100.1", e.p.ID, newer.ID))(t)
		if detail.Notes != list.Items[0].Notes {
			t.Fatalf("list and detail notes differ:\nlist:   %q\ndetail: %q", list.Items[0].Notes, detail.Notes)
		}
		mdDl := must(e.PublicReleaseMarkdown(ctx, "198.51.100.1", e.p.ID, newer.ID))(t)
		var buf bytes.Buffer
		e.ok(mdDl.Write(&buf))
		mdText := buf.String()

		for _, hidden := range []string{
			"HIDDEN_HTML_COMMENT",
			"HIDDEN_ISSUE_TITLE", is.ID, is.Key,
			"HIDDEN_PAGE_TITLE", pg.ID,
			"hidden-notes.txt", f.ID,
			"HIDDEN_SHORT", sl.Code,
			"PLANNED_SECRET", "ARCHIVED_SECRET",
			"v2.0.0", "v0.9.0",
		} {
			if strings.Contains(detail.Notes, hidden) {
				t.Errorf("JSON notes leaked %q: %s", hidden, detail.Notes)
			}
			if strings.Contains(mdText, hidden) {
				t.Errorf("Markdown leaked %q: %s", hidden, mdText)
			}
		}
		if !strings.Contains(mdText, detail.Notes) || !strings.HasPrefix(mdText, "# v1.1.0\n\n2026-12-30\n\n") {
			t.Errorf("unexpected Markdown output:\n%s", mdText)
		}

		// Planned and archived versions do not exist for a visitor.
		for _, id := range []string{planned.ID, archived.ID} {
			e.refused(skip(e.PublicRelease(ctx, "198.51.100.1", e.p.ID, id)), "not_found")
			e.refused(skip(e.PublicReleaseMarkdown(ctx, "198.51.100.1", e.p.ID, id)), "not_found")
		}

		// copy_from does not copy public_release_notes.
		copied := must(e.CreateProjectFrom(ctx, e.owner, e.ws.ID, NewProjectInput{
			ProjectInput: ProjectInput{Name: ptr("Copy"), Key: ptr("COPY")},
			CopyFrom:     e.p.ID,
		}))(t)
		if copied.PublicReleaseNotes {
			t.Fatal("copy_from must not copy public_release_notes")
		}

		// Export and import do not carry public_release_notes.
		exported := must(e.ExportProject(ctx, e.owner, e.p.ID, "json"))(t)
		var rawExport bytes.Buffer
		e.ok(exported.Write(&rawExport))
		if strings.Contains(rawExport.String(), "public_release_notes") {
			t.Fatalf("export JSON must not include public_release_notes")
		}
		var parsed map[string]any
		e.ok(json.Unmarshal(rawExport.Bytes(), &parsed))
		res := must(e.Import(ctx, e.owner, e.ws.ID, ImportInput{Data: rawExport.Bytes(), Key: "IMP"}))(t)
		imported := must(e.Project(ctx, e.owner, res.ProjectID))(t)
		if imported.PublicReleaseNotes {
			t.Fatal("import must not enable public_release_notes")
		}
		_ = io.Discard

		// Archived project returns identical 404.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{Archived: ptr(true)}))(t)
		_, archErr := e.PublicReleases(ctx, "198.51.100.1", e.p.ID, 0, 0)
		if archErr == nil || archErr.Error() != missErr.Error() {
			t.Fatalf("archived=%v miss=%v, want identical not_found", archErr, missErr)
		}
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{Archived: ptr(false)}))(t)

		// Switching off hides everything again.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{PublicReleaseNotes: ptr(false)}))(t)
		e.refused(skip(e.PublicReleases(ctx, "198.51.100.1", e.p.ID, 0, 0)), "not_found")
		e.refused(skip(e.PublicRelease(ctx, "198.51.100.1", e.p.ID, newer.ID)), "not_found")
		e.refused(skip(e.PublicReleaseMarkdown(ctx, "198.51.100.1", e.p.ID, newer.ID)), "not_found")

		// Per-IP rate limit (IPv6 /64 grouped), resets after 1 minute.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{PublicReleaseNotes: ptr(true)}))(t)
		for range maxPublicReadsPerMinute {
			must(e.PublicReleases(ctx, "2001:db8:1::1", e.p.ID, 0, 0))(t)
		}
		e.refused(skip(e.PublicReleases(ctx, "2001:db8:1::2", e.p.ID, 0, 0)), "rate_limited")
		// Different address is not blocked.
		must(e.PublicReleases(ctx, "198.51.100.99", e.p.ID, 0, 0))(t)
		// Advancing the clock clears the sliding window.
		now = now.Add(time.Minute)
		must(e.PublicReleases(ctx, "2001:db8:1::2", e.p.ID, 0, 0))(t)
	})
}

func TestPublicReleaseNotesDraftAndPagination(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		now := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
		e.clock = func() time.Time { return now }

		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{PublicReleaseNotes: ptr(true)}))(t)
		done := e.p.status("Done")

		// Private finished issue for draft release notes.
		priv := e.issue("DRAFT_PRIVATE_TITLE", IssueInput{StatusID: ptr(done)})
		draftRel := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("v1.0.0"), State: ptr("planned")}))(t)
		must(e.SetReleaseIssues(ctx, e.owner, draftRel.ID, ReleaseIssuesInput{Add: []string{priv.ID}}))(t)
		draftRel = must(e.ShipRelease(ctx, e.owner, draftRel.ID, ""))(t)
		if draftRel.NotesFrom != "draft" || !strings.Contains(draftRel.Notes, "DRAFT_PRIVATE_TITLE") {
			t.Fatalf("expected Kura draft notes containing issue title, got from=%q notes=%q", draftRel.NotesFrom, draftRel.Notes)
		}

		readMD := func(projID, relID string) string {
			t.Helper()
			dl := must(e.PublicReleaseMarkdown(ctx, "198.51.100.10", projID, relID))(t)
			var buf bytes.Buffer
			e.ok(dl.Write(&buf))
			return buf.String()
		}

		// Draft notes never reach a visitor as an issue list (list, detail, or Markdown).
		list := must(e.PublicReleases(ctx, "198.51.100.10", e.p.ID, 0, 0))(t)
		detail := must(e.PublicRelease(ctx, "198.51.100.10", e.p.ID, draftRel.ID))(t)
		md := readMD(e.p.ID, draftRel.ID)
		if list.Items[0].Notes != "" || detail.Notes != "" {
			t.Fatalf("draft notes leaked: list=%q detail=%q", list.Items[0].Notes, detail.Notes)
		}
		for _, hidden := range []string{"DRAFT_PRIVATE_TITLE", priv.Key, "## ", "- "} {
			if strings.Contains(md, hidden) {
				t.Errorf("draft Markdown leaked %q:\n%s", hidden, md)
			}
		}

		// PublishRelease with empty notes (creates draft notes) also stays hidden.
		priv2 := e.issue("PUBLISH_PRIVATE_TITLE", IssueInput{StatusID: ptr(done)})
		pubd := must(e.PublishRelease(ctx, e.owner, e.p.ID, PublishInput{Name: "v1.1.0", IssueKeys: []string{priv2.Key}}))(t)
		if pubd.NotesFrom != "draft" {
			t.Fatalf("expected publish draft notes, got from=%q", pubd.NotesFrom)
		}
		pubDetail := must(e.PublicRelease(ctx, "198.51.100.11", e.p.ID, pubd.ID))(t)
		pubMD := readMD(e.p.ID, pubd.ID)
		if pubDetail.Notes != "" || strings.Contains(pubMD, "PUBLISH_PRIVATE_TITLE") || strings.Contains(pubMD, priv2.Key) {
			t.Fatalf("publish draft leaked: detail=%q md=%q", pubDetail.Notes, pubMD)
		}

		// Editing a draft (notes_from='own') mixing private and public issue lines hides
		// private titles completely while keeping public items.
		pubProj := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{
			Name: ptr("PublicMix"), Key: ptr("PMIX"), Visibility: ptr("public"),
		}))(t)
		pubIssue := must(e.CreateIssue(ctx, e.owner, pubProj.ID, IssueInput{Title: ptr("MIX_PUBLIC_TITLE")}))(t)
		editedText := draftRel.Notes + "\n- [x] **" + priv2.Key + "** EDITED_PRIVATE_TITLE\n- " + pubIssue.Key + " MIX_PUBLIC_TITLE\nSummary note."
		edited := must(e.UpdateRelease(ctx, e.owner, draftRel.ID, ReleaseInput{Notes: ptr(editedText)}))(t)
		if edited.NotesFrom != "own" {
			t.Fatalf("expected notes_from=own after edit, got %q", edited.NotesFrom)
		}
		edDetail := must(e.PublicRelease(ctx, "198.51.100.12", e.p.ID, draftRel.ID))(t)
		edMD := readMD(e.p.ID, draftRel.ID)
		for _, hidden := range []string{"DRAFT_PRIVATE_TITLE", priv.Key, "EDITED_PRIVATE_TITLE", priv2.Key} {
			if strings.Contains(edDetail.Notes, hidden) {
				t.Errorf("edited draft JSON leaked %q:\n%s", hidden, edDetail.Notes)
			}
			if strings.Contains(edMD, hidden) {
				t.Errorf("edited draft Markdown leaked %q:\n%s", hidden, edMD)
			}
		}
		for _, want := range []string{
			"- [" + pubIssue.Key + "](/public/" + pubProj.ID + "?issue=" + pubIssue.Key + ") MIX_PUBLIC_TITLE",
			"Summary note.",
			"- [Sign in to view issue](/sign-in)",
		} {
			if !strings.Contains(edDetail.Notes, want) {
				t.Errorf("edited draft missing %q:\n%s", want, edDetail.Notes)
			}
		}

		// Pagination: total, limit, offset, negative offset clamp, and default/max limit.
		pageProj := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{
			Name: ptr("Paged"), Key: ptr("PGD"), PublicReleaseNotes: ptr(true),
		}))(t)
		for i := range 52 {
			day := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, i).Format("2006-01-02")
			must(e.CreateRelease(ctx, e.owner, pageProj.ID, ReleaseInput{
				Name:        ptr("r-" + day),
				State:       ptr("released"),
				ReleaseDate: ptr(day),
				Notes:       ptr("ok"),
			}))(t)
		}
		defPage := must(e.PublicReleases(ctx, "198.51.100.20", pageProj.ID, 0, 0))(t)
		if defPage.Total != 52 || len(defPage.Items) != defaultPublicReleasesLimit {
			t.Fatalf("default page: total=%d len=%d, want 52/%d", defPage.Total, len(defPage.Items), defaultPublicReleasesLimit)
		}
		p1 := must(e.PublicReleases(ctx, "198.51.100.20", pageProj.ID, 2, -5))(t)
		p2 := must(e.PublicReleases(ctx, "198.51.100.20", pageProj.ID, 2, 2))(t)
		if p1.Total != 52 || len(p1.Items) != 2 || len(p2.Items) != 2 || p1.Items[0].ID == p2.Items[0].ID {
			t.Fatalf("pagination mismatch: p1=%d/%d p2=%d/%d", p1.Total, len(p1.Items), p2.Total, len(p2.Items))
		}
		clamped := must(e.PublicReleases(ctx, "198.51.100.20", pageProj.ID, 999, 0))(t)
		if clamped.Total != 52 || len(clamped.Items) != 52 {
			t.Fatalf("clamped limit: total=%d len=%d, want 52/52", clamped.Total, len(clamped.Items))
		}
	})
}
