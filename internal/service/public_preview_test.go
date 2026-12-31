package service

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// Somebody switches a wiki on after reading the preview, so visitors must then
// get exactly what the preview showed.
func TestPublicWikiPreviewIsWhatVisitorsGet(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		now := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
		e.clock = func() time.Time { return now }
		space := e.space(e.p.ID)

		draft := must(e.CreatePage(ctx, e.owner, space, NewPageInput{Title: "HIDDEN_DRAFT", State: ptr("draft")}))(t)
		other := must(e.CreatePage(ctx, e.owner, space, NewPageInput{Title: "Setup"}))(t)
		guide := must(e.CreatePage(ctx, e.owner, space, NewPageInput{Title: "Guide", ParentID: &draft.ID}))(t)
		chart := must(e.CreatePage(ctx, e.owner, space, NewPageInput{Title: "Chart", Kind: ptr("html"), Body: ptr("<h1>Chart</h1>")}))(t)
		file := must(e.AddFile(ctx, e.owner, "", guide.ID, "diagram.png", strings.NewReader("PNG")))(t)
		short := must(e.CreateShortLink(ctx, e.owner, "/p/"+other.ID))(t)
		secret := e.issue("HIDDEN_ISSUE", IssueInput{})
		must(e.UpdatePage(ctx, e.owner, guide.ID, PageInput{Body: ptr(strings.Join([]string{
			"[By ID](/p/" + other.ID + ")",
			"[By address](/w/" + e.ws.Slug + "/p/" + e.p.Key + "/wiki/" + other.ID + ")",
			"[By short link](" + short.URL + ")",
			"[The wiki](/w/" + e.ws.Slug + "/p/" + e.p.Key + "/wiki)",
			"[HIDDEN_DRAFT](/p/" + draft.ID + ")",
			"[HIDDEN_ISSUE](/i/" + secret.ID + ") " + secret.Key,
			"![diagram](" + file.URL + ")",
		}, "\n\n"))}))(t)

		text := func(v any) string {
			t.Helper()
			raw, err := json.Marshal(v)
			e.ok(err)
			return string(raw)
		}
		pages := []string{other.ID, guide.ID, chart.ID}
		tree := text(must(e.PreviewPublicPages(ctx, e.owner, space, PublicPreview{}))(t))
		previews := map[string]string{}
		for _, id := range pages {
			previews[id] = text(must(e.PreviewPublicPage(ctx, e.owner, space, id, PublicPreview{}))(t))
		}
		e.refused(skip(e.PreviewPublicPage(ctx, e.owner, space, draft.ID, PublicPreview{})), "not_found")

		// The preview switched nothing on.
		e.refused(skip(e.PublicSpacePages(ctx, "198.51.100.1", space)), "not_found")
		e.refused(skip(e.PublicSpacePage(ctx, "198.51.100.1", space, guide.ID)), "not_found")

		must(e.UpdateSpace(ctx, e.owner, space, SpaceInput{PublicWiki: ptr(true)}))(t)
		if got := text(must(e.PublicSpacePages(ctx, "198.51.100.1", space))(t)); got != tree {
			t.Errorf("tree:\npreview %s\nvisitor %s", tree, got)
		}
		for _, id := range pages {
			if got := text(must(e.PublicSpacePage(ctx, "198.51.100.1", space, id))(t)); got != previews[id] {
				t.Errorf("page %s:\npreview %s\nvisitor %s", id, previews[id], got)
			}
		}
		// Both kept what leads to pages of this wiki, and neither named the rest.
		body := previews[guide.ID]
		if n := strings.Count(body, "](/public/spaces/"+space+"/pages/"+other.ID); n != 3 {
			t.Errorf("%d of 3 links to a page of the wiki are kept: %s", n, body)
		}
		if !strings.Contains(body, "](/public/spaces/"+space+")") {
			t.Errorf("the link to the wiki is not kept: %s", body)
		}
		for _, hidden := range []string{"HIDDEN_DRAFT", "HIDDEN_ISSUE", secret.Key, draft.ID, secret.ID} {
			if strings.Contains(body+tree, hidden) {
				t.Errorf("the preview names %q: %s", hidden, body)
			}
		}
	})
}

func TestPublicReleaseNotesPreviewIsWhatVisitorsGet(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		now := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
		e.clock = func() time.Time { return now }
		releases := "/w/" + e.ws.Slug + "/p/" + e.p.Key + "/releases"

		secret := e.issue("HIDDEN_ISSUE", IssueInput{})
		first := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("v1.0.0"), State: ptr("released"), Notes: ptr("First.")}))(t)
		must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("v1.1.0"), State: ptr("released"), Notes: ptr(strings.Join([]string{
			"[All versions](" + releases + ")",
			"[The first](" + releases + "/" + first.ID + ")",
			"[By address](/public/" + e.p.ID + "/releases/" + first.ID + ")",
			"- " + secret.Key + " HIDDEN_ISSUE",
		}, "\n\n"))}))(t)
		must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("HIDDEN_PLANNED"), State: ptr("planned")}))(t)

		text := func(v any) string {
			t.Helper()
			raw, err := json.Marshal(v)
			e.ok(err)
			return string(raw)
		}
		preview := text(must(e.PreviewPublicReleases(ctx, e.owner, e.p.ID, 0, 0))(t))
		second := text(must(e.PreviewPublicReleases(ctx, e.owner, e.p.ID, 1, 1))(t))
		e.refused(skip(e.PublicReleases(ctx, "198.51.100.1", e.p.ID, 0, 0)), "not_found")

		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{PublicReleaseNotes: ptr(true)}))(t)
		if got := text(must(e.PublicReleases(ctx, "198.51.100.1", e.p.ID, 0, 0))(t)); got != preview {
			t.Errorf("list:\npreview %s\nvisitor %s", preview, got)
		}
		if got := text(must(e.PublicReleases(ctx, "198.51.100.1", e.p.ID, 1, 1))(t)); got != second {
			t.Errorf("second page:\npreview %s\nvisitor %s", second, got)
		}
		if n := strings.Count(preview, "](/public/"+e.p.ID+"/releases"); n != 3 {
			t.Errorf("%d of 3 links to the release notes are kept: %s", n, preview)
		}
		for _, hidden := range []string{"HIDDEN_ISSUE", "HIDDEN_PLANNED", secret.Key} {
			if strings.Contains(preview, hidden) {
				t.Errorf("the preview names %q: %s", hidden, preview)
			}
		}
	})
}

func TestPublicPreviewNeedsTheRightOfTheSwitch(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		space := e.space(e.p.ID)
		var shared string
		e.ok(e.DB.Q().Get(ctx, &shared, `SELECT id FROM spaces WHERE workspace_id = ? AND project_id IS NULL`, e.ws.ID))
		page := must(e.CreatePage(ctx, e.owner, space, NewPageInput{Title: "Guide"}))(t)

		member := e.join("Mia Member", "member")
		viewer := e.join("Vera Viewer", "viewer")
		outsider := e.person("Oscar Outsider")
		lead := e.join("Lena Lead", "member")
		e.sql(`INSERT INTO project_members (project_id, user_id, role) VALUES (?, ?, 'lead')`, e.p.ID, lead.UserID)
		ownerKey := e.key(e.owner, "", []string{ScopeRead, ScopeWrite, ScopeDelete})
		bot := e.agent(e.owner, "Bot")
		e.sql(`INSERT INTO project_members (project_id, user_id, role) VALUES (?, ?, 'lead')`, e.p.ID, bot.UserID)
		agentSession := Actor{UserID: bot.UserID, Name: "Bot", Kind: "agent", Via: "web", SessionID: "s"}

		for _, c := range []struct {
			name string
			who  Actor
			want string
		}{
			{"member", member, "forbidden"},
			{"viewer", viewer, "forbidden"},
			{"outsider", outsider, "not_found"},
			{"key of the owner", ownerKey, "session_required"},
			{"key of an agent", bot, "session_required"},
			{"agent", agentSession, "forbidden"},
		} {
			t.Log(c.name)
			e.refused(skip(e.PreviewPublicPages(ctx, c.who, space, PublicPreview{})), c.want)
			e.refused(skip(e.PreviewPublicPage(ctx, c.who, space, page.ID, PublicPreview{})), c.want)
			e.refused(skip(e.PreviewPublicReleases(ctx, c.who, e.p.ID, 0, 0)), c.want)
		}

		// A project lead switches the wiki of the project, not that of the workspace.
		must(e.PreviewPublicPages(ctx, lead, space, PublicPreview{}))(t)
		must(e.PreviewPublicReleases(ctx, lead, e.p.ID, 0, 0))(t)
		e.refused(skip(e.PreviewPublicPages(ctx, lead, shared, PublicPreview{})), "forbidden")
		must(e.PreviewPublicPages(ctx, e.owner, shared, PublicPreview{}))(t)

		// The page of another wiki is not part of this preview.
		e.refused(skip(e.PreviewPublicPage(ctx, e.owner, shared, page.ID, PublicPreview{})), "not_found")

		// Nothing can be switched in an archived project, so there is nothing to preview.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{Archived: ptr(true)}))(t)
		e.refused(skip(e.PreviewPublicPages(ctx, e.owner, space, PublicPreview{})), "archived")
		e.refused(skip(e.PreviewPublicReleases(ctx, e.owner, e.p.ID, 0, 0)), "archived")
	})
}
