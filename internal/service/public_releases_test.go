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
		_, offErr := e.PublicReleases(ctx, "198.51.100.1", e.p.ID)
		_, missErr := e.PublicReleases(ctx, "198.51.100.1", "no-such-project")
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

		list := must(e.PublicReleases(ctx, "198.51.100.1", e.p.ID))(t)
		if len(list.Items) != 2 || list.Items[0].ID != newer.ID || list.Items[1].ID != older.ID {
			t.Fatalf("unexpected release list order/items: %+v", list.Items)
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
		_, archErr := e.PublicReleases(ctx, "198.51.100.1", e.p.ID)
		if archErr == nil || archErr.Error() != missErr.Error() {
			t.Fatalf("archived=%v miss=%v, want identical not_found", archErr, missErr)
		}
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{Archived: ptr(false)}))(t)

		// Switching off hides everything again.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{PublicReleaseNotes: ptr(false)}))(t)
		e.refused(skip(e.PublicReleases(ctx, "198.51.100.1", e.p.ID)), "not_found")
		e.refused(skip(e.PublicRelease(ctx, "198.51.100.1", e.p.ID, newer.ID)), "not_found")
		e.refused(skip(e.PublicReleaseMarkdown(ctx, "198.51.100.1", e.p.ID, newer.ID)), "not_found")

		// Per-IP rate limit (IPv6 /64 grouped), resets after 1 minute.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{PublicReleaseNotes: ptr(true)}))(t)
		for range maxPublicReadsPerMinute {
			must(e.PublicReleases(ctx, "2001:db8:1::1", e.p.ID))(t)
		}
		e.refused(skip(e.PublicReleases(ctx, "2001:db8:1::2", e.p.ID)), "rate_limited")
		// Different address is not blocked.
		must(e.PublicReleases(ctx, "198.51.100.99", e.p.ID))(t)
		// Advancing the clock clears the sliding window.
		now = now.Add(time.Minute)
		must(e.PublicReleases(ctx, "2001:db8:1::2", e.p.ID))(t)
	})
}
