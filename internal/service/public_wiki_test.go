package service

import (
	"bytes"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/emresimseeek/kura/internal/live"
)

// Members see on a wiki that everybody can read it, so a change of the switch
// reaches those who read the wiki, and nobody else.
func TestPublicWikiSwitchTellsWhoReadsTheWiki(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		project := e.space(e.p.ID)
		var shared string
		e.ok(e.DB.Q().Get(ctx, &shared, `SELECT id FROM spaces WHERE workspace_id = ? AND project_id IS NULL`, e.ws.ID))
		member := e.join("Mia Member", "member")
		guest := e.join("Gus Guest", "member", e.p.ID) // Limited to the project.
		outsider := e.person("Oscar Outsider")

		subs := []*live.Subscriber{}
		for _, a := range []Actor{member, guest, outsider} {
			sub := e.Live.Subscribe(a.UserID, 0)
			defer e.Live.Unsubscribe(sub)
			subs = append(subs, sub)
		}
		// told gives how many messages of a change to the wiki of a project, or of
		// the workspace with "", each of the three got. They are sent on commit.
		told := func(projectID string) (counts [3]int) {
			t.Helper()
			for i, sub := range subs {
				for len(sub.C) > 0 {
					m := <-sub.C
					if m.Kind != "space.updated" {
						continue
					}
					if m.ProjectID != projectID || m.WorkspaceID != e.ws.ID {
						t.Errorf("message about another wiki: %+v", m)
					}
					counts[i]++
				}
			}
			return counts
		}
		set := func(space string, on bool) {
			t.Helper()
			must(e.UpdateSpace(ctx, e.owner, space, SpaceInput{PublicWiki: ptr(on)}))(t)
		}

		for _, on := range []bool{true, false} {
			set(project, on)
			if got := told(e.p.ID); got != [3]int{1, 1, 0} {
				t.Errorf("project wiki %v: member, guest, outsider got %v", on, got)
			}
			set(shared, on)
			if got := told(""); got != [3]int{1, 0, 0} {
				t.Errorf("workspace wiki %v: member, guest, outsider got %v", on, got)
			}
		}
		// Nothing changes, so there is nothing to tell.
		set(project, false)
		if got := told(e.p.ID); got != [3]int{} {
			t.Errorf("unchanged: %v", got)
		}
	})
}

func TestPublicWikiSwitchAccessAndExportImport(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		now := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
		e.clock = func() time.Time { return now }

		projSpace := e.space(e.p.ID)
		var sharedSpace string
		e.ok(e.DB.Q().Get(ctx, &sharedSpace, `SELECT id FROM spaces WHERE workspace_id = ? AND project_id IS NULL`, e.ws.ID))

		// Off by default for both project wiki and shared workspace wiki.
		spaces := must(e.Spaces(ctx, e.owner, e.ws.ID))(t)
		for _, sp := range spaces {
			if sp.PublicWiki {
				t.Fatalf("expected space %s public_wiki to be false by default", sp.ID)
			}
		}

		// Off and missing return identical 404 without the wiki name.
		_, offErr := e.PublicSpacePages(ctx, "198.51.100.1", projSpace)
		_, missErr := e.PublicSpacePages(ctx, "198.51.100.1", "no-such-space")
		if offErr == nil || missErr == nil || offErr.Error() != missErr.Error() || codeOf(offErr) != "not_found" {
			t.Fatalf("off=%v miss=%v, want identical not_found", offErr, missErr)
		}
		if strings.Contains(offErr.Error(), e.p.Name) {
			t.Fatalf("off 404 leaked space name: %v", offErr)
		}

		member := e.join("Mia Member", "member")
		viewer := e.join("Vera Viewer", "viewer")
		outsider := e.person("Oscar Outsider")
		lead := e.join("Lena Lead", "member")
		e.sql(`INSERT INTO project_members (project_id, user_id, role) VALUES (?, ?, 'lead')`, e.p.ID, lead.UserID)
		limited := e.join("Lio Limited", "member")
		e.sql(`UPDATE workspace_members SET limited = TRUE WHERE workspace_id = ? AND user_id = ?`, e.ws.ID, limited.UserID)

		ownerKey := e.key(e.owner, "", []string{ScopeRead, ScopeWrite, ScopeDelete})
		botKey := e.agent(e.owner, "Bot")
		e.sql(`INSERT INTO project_members (project_id, user_id, role) VALUES (?, ?, 'lead')`, e.p.ID, botKey.UserID)
		agentSession := Actor{UserID: botKey.UserID, Name: "Bot", Kind: "agent", Via: "web", SessionID: "s"}

		// Project wiki: non-managers, API keys, agents, and outsiders are refused.
		e.refused(skip(e.UpdateSpace(ctx, member, projSpace, SpaceInput{PublicWiki: ptr(true)})), "forbidden")
		e.refused(skip(e.UpdateSpace(ctx, viewer, projSpace, SpaceInput{PublicWiki: ptr(true)})), "forbidden")
		e.refused(skip(e.UpdateSpace(ctx, limited, projSpace, SpaceInput{PublicWiki: ptr(true)})), "not_found")
		e.refused(skip(e.UpdateSpace(ctx, outsider, projSpace, SpaceInput{PublicWiki: ptr(true)})), "not_found")
		e.refused(skip(e.UpdateSpace(ctx, ownerKey, projSpace, SpaceInput{PublicWiki: ptr(true)})), "session_required")
		e.refused(skip(e.UpdateSpace(ctx, botKey, projSpace, SpaceInput{PublicWiki: ptr(true)})), "session_required")
		e.refused(skip(e.UpdateSpace(ctx, agentSession, projSpace, SpaceInput{PublicWiki: ptr(true)})), "forbidden")

		// Shared workspace wiki: only workspace owner/admin (signed-in human) may switch it on.
		e.refused(skip(e.UpdateSpace(ctx, lead, sharedSpace, SpaceInput{PublicWiki: ptr(true)})), "forbidden")
		e.refused(skip(e.UpdateSpace(ctx, member, sharedSpace, SpaceInput{PublicWiki: ptr(true)})), "forbidden")
		e.refused(skip(e.UpdateSpace(ctx, viewer, sharedSpace, SpaceInput{PublicWiki: ptr(true)})), "forbidden")
		e.refused(skip(e.UpdateSpace(ctx, limited, sharedSpace, SpaceInput{PublicWiki: ptr(true)})), "not_found")
		e.refused(skip(e.UpdateSpace(ctx, outsider, sharedSpace, SpaceInput{PublicWiki: ptr(true)})), "not_found")
		e.refused(skip(e.UpdateSpace(ctx, ownerKey, sharedSpace, SpaceInput{PublicWiki: ptr(true)})), "session_required")
		e.refused(skip(e.UpdateSpace(ctx, botKey, sharedSpace, SpaceInput{PublicWiki: ptr(true)})), "forbidden")
		e.refused(skip(e.UpdateSpace(ctx, agentSession, sharedSpace, SpaceInput{PublicWiki: ptr(true)})), "forbidden")

		// Project lead may switch project wiki on.
		sp := must(e.UpdateSpace(ctx, lead, projSpace, SpaceInput{PublicWiki: ptr(true)}))(t)
		if !sp.PublicWiki {
			t.Fatal("expected project space public_wiki=true")
		}
		// Shared wiki stays off until workspace owner/admin turns it on.
		e.refused(skip(e.PublicSpacePages(ctx, "198.51.100.1", sharedSpace)), "not_found")
		sharedPage := must(e.CreatePage(ctx, e.owner, sharedSpace, NewPageInput{Title: "Shared Welcome", Body: ptr("Hello from shared wiki.")}))(t)
		sharedUpdated := must(e.UpdateSpace(ctx, e.owner, sharedSpace, SpaceInput{PublicWiki: ptr(true)}))(t)
		if !sharedUpdated.PublicWiki {
			t.Fatal("expected shared space public_wiki=true")
		}
		sharedTree := must(e.PublicSpacePages(ctx, "198.51.100.1", sharedSpace))(t)
		if len(sharedTree.Items) != 1 || sharedTree.Items[0].ID != sharedPage.ID {
			t.Fatalf("unexpected shared tree: %+v", sharedTree)
		}

		// Project wiki still works when project visibility is private, and hides immediately when archived.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{Visibility: ptr("private")}))(t)
		must(e.CreatePage(ctx, e.owner, projSpace, NewPageInput{Title: "Guide", Body: ptr("Public body")}))(t)
		if tree := must(e.PublicSpacePages(ctx, "198.51.100.1", projSpace))(t); len(tree.Items) != 1 {
			t.Fatalf("expected 1 public page in private project, got %d", len(tree.Items))
		}
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{Archived: ptr(true)}))(t)
		_, archErr := e.PublicSpacePages(ctx, "198.51.100.1", projSpace)
		if archErr == nil || archErr.Error() != missErr.Error() {
			t.Fatalf("archived=%v miss=%v, want identical not_found", archErr, missErr)
		}
		e.refused(skip(e.UpdateSpace(ctx, e.owner, projSpace, SpaceInput{PublicWiki: ptr(false)})), "archived")
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{Archived: ptr(false)}))(t)

		// Wiki export/import, project export/import, and copy_from do not carry public_wiki.
		wikiExp := must(e.ExportSpace(ctx, e.owner, projSpace))(t)
		var zipBuf bytes.Buffer
		e.ok(wikiExp.Write(&zipBuf))
		destProj := e.project("WikiDest", "WDST")
		destSpace := e.space(destProj.ID)
		must(e.ImportPages(ctx, e.owner, destSpace, WikiImportInput{
			Name: wikiExp.Name, File: bytes.NewReader(zipBuf.Bytes()), Size: int64(zipBuf.Len()),
		}))(t)
		for _, s2 := range must(e.Spaces(ctx, e.owner, e.ws.ID))(t) {
			if s2.ID == destSpace && s2.PublicWiki {
				t.Fatal("wiki export/import must not carry public_wiki")
			}
		}

		copied := must(e.CreateProjectFrom(ctx, e.owner, e.ws.ID, NewProjectInput{
			ProjectInput: ProjectInput{Name: ptr("Copy"), Key: ptr("COPY")},
			CopyFrom:     e.p.ID,
		}))(t)
		for _, s2 := range must(e.Spaces(ctx, e.owner, e.ws.ID))(t) {
			if deref(s2.ProjectID) == copied.ID && s2.PublicWiki {
				t.Fatal("copy_from must not carry public_wiki")
			}
		}

		projExp := must(e.ExportProject(ctx, e.owner, e.p.ID, "json"))(t)
		var rawExport bytes.Buffer
		e.ok(projExp.Write(&rawExport))
		if strings.Contains(rawExport.String(), "public_wiki") {
			t.Fatal("project export JSON must not contain public_wiki")
		}
		res := must(e.Import(ctx, e.owner, e.ws.ID, ImportInput{Data: rawExport.Bytes(), Key: "IMP"}))(t)
		for _, s2 := range must(e.Spaces(ctx, e.owner, e.ws.ID))(t) {
			if deref(s2.ProjectID) == res.ProjectID && s2.PublicWiki {
				t.Fatal("project import must not carry public_wiki")
			}
		}

		// Switching off takes effect at once.
		must(e.UpdateSpace(ctx, e.owner, projSpace, SpaceInput{PublicWiki: ptr(false)}))(t)
		e.refused(skip(e.PublicSpacePages(ctx, "198.51.100.1", projSpace)), "not_found")

		// Shared per-address rate limit (IPv6 /64 grouped), resets after 1 minute.
		must(e.UpdateSpace(ctx, e.owner, projSpace, SpaceInput{PublicWiki: ptr(true)}))(t)
		for range maxPublicReadsPerMinute {
			must(e.PublicSpacePages(ctx, "2001:db8:2::1", projSpace))(t)
		}
		e.refused(skip(e.PublicSpacePages(ctx, "2001:db8:2::2", projSpace)), "rate_limited")
		must(e.PublicSpacePages(ctx, "198.51.100.99", projSpace))(t)
		now = now.Add(time.Minute)
		must(e.PublicSpacePages(ctx, "2001:db8:2::2", projSpace))(t)
	})
}

func TestPublicWikiNoPrivateLeaksAndTreeRemapping(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
		e.clock = func() time.Time { return now }

		// Create a second workspace with a public wiki to prove cross-workspace isolation.
		otherWS := must(e.CreateWorkspace(ctx, e.owner, WorkspaceInput{Name: ptr("OtherWS")}))(t)
		otherProj := must(e.CreateProject(ctx, e.owner, otherWS.ID, ProjectInput{Name: ptr("OtherProj"), Key: ptr("OTH")}))(t)
		otherWSSpace := otherProj.SpaceID
		must(e.UpdateSpace(ctx, e.owner, otherWSSpace, SpaceInput{PublicWiki: ptr(true)}))(t)
		otherWSPage := must(e.CreatePage(ctx, e.owner, otherWSSpace, NewPageInput{
			Title: "MARK_OTHER_WS_PAGE_TITLE", Body: ptr("MARK_OTHER_WS_PAGE_BODY"),
		}))(t)

		// Another space in the SAME workspace: one kept private, one made public.
		privProj := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{Name: ptr("PrivProj"), Key: ptr("PRV"), Visibility: ptr("private")}))(t)
		privSpace := privProj.SpaceID
		privOtherPage := must(e.CreatePage(ctx, e.owner, privSpace, NewPageInput{
			Title: "MARK_PRIVATE_OTHER_SPACE_PAGE_TITLE", Body: ptr("MARK_PRIVATE_OTHER_SPACE_PAGE_BODY"),
		}))(t)

		pubOtherProj := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{Name: ptr("DocsProj"), Key: ptr("DOC")}))(t)
		pubOtherSpace := pubOtherProj.SpaceID
		must(e.UpdateSpace(ctx, e.owner, pubOtherSpace, SpaceInput{PublicWiki: ptr(true)}))(t)
		pubOtherPage := must(e.CreatePage(ctx, e.owner, pubOtherSpace, NewPageInput{
			Title: "Companion Docs", Body: ptr("Cross-space public doc."),
		}))(t)
		pubOtherFile := must(e.AddFile(ctx, e.owner, "", pubOtherPage.ID, "MARK_OTHER_SPACE_FILE.txt", strings.NewReader("MARK_OTHER_SPACE_FILE_CONTENT")))(t)
		must(e.UpdatePage(ctx, e.owner, pubOtherPage.ID, PageInput{Body: ptr("See [file](" + pubOtherFile.URL + ")")}))(t)

		// Main public wiki space.
		spaceID := e.space(e.p.ID)
		must(e.UpdateSpace(ctx, e.owner, spaceID, SpaceInput{PublicWiki: ptr(true)}))(t)

		// Watcher/confirmer user whose name must never leak via confirmation or watching.
		confirmer := e.join("MARK_CONFIRMER_NAME", "member")
		watcher := e.join("MARK_WATCHER_NAME", "member")

		// Private issue and private file attached to it.
		privIssue := e.issue("MARK_PRIVATE_ISSUE_TITLE", IssueInput{})
		issueFile := must(e.AddFile(ctx, e.owner, privIssue.ID, "", "MARK_ISSUE_FILE.txt", strings.NewReader("MARK_ISSUE_FILE_CONTENT")))(t)

		// Public tree hierarchy:
		// root (published)
		//   └─ draftParent (draft)
		//        └─ archivedParent (published, archived_at set directly to test child below archived)
		//             └─ child (published)
		//                  └─ deletedParent (trashed)
		//                       └─ grandchild (published, deleted_at NULL directly to test lifting)
		root := must(e.CreatePage(ctx, e.owner, spaceID, NewPageInput{Title: "Root Guide", Body: ptr("Root overview.")}))(t)
		draftParent := must(e.CreatePage(ctx, e.owner, spaceID, NewPageInput{
			Title: "MARK_DRAFT_TITLE", ParentID: &root.ID, State: ptr("draft"), Body: ptr("MARK_DRAFT_BODY"),
		}))(t)
		draftFile := must(e.AddFile(ctx, e.owner, "", draftParent.ID, "MARK_DRAFT_FILE.txt", strings.NewReader("MARK_DRAFT_FILE_CONTENT")))(t)
		draftHTML := must(e.CreatePage(ctx, e.owner, spaceID, NewPageInput{
			Title: "MARK_DRAFT_HTML_TITLE", Kind: ptr("html"), State: ptr("draft"), Body: ptr("<p>MARK_DRAFT_HTML_BODY</p>"),
		}))(t)
		archivedParent := must(e.CreatePage(ctx, e.owner, spaceID, NewPageInput{
			Title: "MARK_ARCHIVED_TITLE", ParentID: &draftParent.ID, Body: ptr("MARK_ARCHIVED_BODY"),
		}))(t)
		archivedFile := must(e.AddFile(ctx, e.owner, "", archivedParent.ID, "MARK_ARCHIVED_FILE.txt", strings.NewReader("MARK_ARCHIVED_FILE_CONTENT")))(t)
		child := must(e.CreatePage(ctx, e.owner, spaceID, NewPageInput{
			Title: "Child Guide", ParentID: &archivedParent.ID, Body: ptr("Initial body."),
		}))(t)
		deletedParent := must(e.CreatePage(ctx, e.owner, spaceID, NewPageInput{
			Title: "MARK_DELETED_TITLE", ParentID: &child.ID, Body: ptr("MARK_DELETED_BODY"),
		}))(t)
		grandchild := must(e.CreatePage(ctx, e.owner, spaceID, NewPageInput{
			Title: "Grandchild Guide", ParentID: &deletedParent.ID, Body: ptr("Nested below deleted."),
		}))(t)
		// Mark ancestors archived/deleted directly while leaving descendants public,
		// simulating a public page sitting below an archived or deleted ancestor.
		e.sql(`UPDATE pages SET archived_at = ? WHERE id = ?`, now.UnixMilli(), archivedParent.ID)
		e.sql(`UPDATE pages SET deleted_at = ? WHERE id = ?`, now.UnixMilli(), deletedParent.ID)

		// Also create a published HTML page and an archived HTML page.
		pubHTML := must(e.CreatePage(ctx, e.owner, spaceID, NewPageInput{
			Title: "Interactive Chart", Kind: ptr("html"), Body: ptr("<h1>Chart</h1><script>console.log(1)</script>"),
		}))(t)
		archivedHTML := must(e.CreatePage(ctx, e.owner, spaceID, NewPageInput{
			Title: "MARK_ARCHIVED_HTML_TITLE", Kind: ptr("html"), Body: ptr("<p>MARK_ARCHIVED_HTML_BODY</p>"),
		}))(t)
		must(e.UpdatePage(ctx, e.owner, archivedHTML.ID, PageInput{Archived: ptr(true)}))(t)

		// Files attached to child:
		// - shownInlineFile: shown via ![...](/api/v1/files/id#width=320)
		// - shownRefFile: shown via used reference image
		// - oldRevFile: ONLY in revision 1, removed in revision 2
		// - unrefFile: attached to page, never referenced in body
		// - commentFile: ONLY inside <!-- ... -->
		// - codeFile: ONLY inside a fenced code block
		// - unusedDefFile: ONLY in an unused reference definition
		shownInlineFile := must(e.AddFile(ctx, e.owner, "", child.ID, "diagram.png", strings.NewReader("PNGDATA")))(t)
		shownRefFile := must(e.AddFile(ctx, e.owner, "", child.ID, "guide.txt", strings.NewReader("PUBLIC_GUIDE_CONTENT")))(t)
		oldRevFile := must(e.AddFile(ctx, e.owner, "", child.ID, "MARK_OLD_REV_FILE.txt", strings.NewReader("MARK_OLD_REV_FILE_CONTENT")))(t)
		unrefFile := must(e.AddFile(ctx, e.owner, "", child.ID, "MARK_UNREF_FILE.txt", strings.NewReader("MARK_UNREF_FILE_CONTENT")))(t)
		commentFile := must(e.AddFile(ctx, e.owner, "", child.ID, "MARK_COMMENT_FILE.txt", strings.NewReader("MARK_COMMENT_FILE_CONTENT")))(t)
		codeFile := must(e.AddFile(ctx, e.owner, "", child.ID, "MARK_CODE_FILE.txt", strings.NewReader("MARK_CODE_FILE_CONTENT")))(t)
		unusedDefFile := must(e.AddFile(ctx, e.owner, "", child.ID, "MARK_UNUSED_DEF_FILE.txt", strings.NewReader("MARK_UNUSED_DEF_FILE_CONTENT")))(t)
		// Files placed only inside passages removed by the visitor filter:
		listIssueFile := must(e.AddFile(ctx, e.owner, "", child.ID, "MARK_LIST_ISSUE_FILE.txt", strings.NewReader("MARK_LIST_ISSUE_FILE_CONTENT")))(t)
		listContFile := must(e.AddFile(ctx, e.owner, "", child.ID, "MARK_LIST_CONT_FILE.txt", strings.NewReader("MARK_LIST_CONT_FILE_CONTENT")))(t)
		privLinkFile := must(e.AddFile(ctx, e.owner, "", child.ID, "MARK_PRIV_LINK_FILE.txt", strings.NewReader("MARK_PRIV_LINK_FILE_CONTENT")))(t)
		privIssueLinkFile := must(e.AddFile(ctx, e.owner, "", child.ID, "MARK_PRIV_ISSUE_LINK_FILE.txt", strings.NewReader("MARK_PRIV_ISSUE_LINK_FILE_CONTENT")))(t)
		privShortLinkFile := must(e.AddFile(ctx, e.owner, "", child.ID, "MARK_PRIV_SHORT_LINK_FILE.txt", strings.NewReader("MARK_PRIV_SHORT_LINK_FILE_CONTENT")))(t)
		privRefLinkFile := must(e.AddFile(ctx, e.owner, "", child.ID, "MARK_PRIV_REF_LINK_FILE.txt", strings.NewReader("MARK_PRIV_REF_LINK_FILE_CONTENT")))(t)
		privHTMLAnchorFile := must(e.AddFile(ctx, e.owner, "", child.ID, "MARK_PRIV_HTML_A_FILE.txt", strings.NewReader("MARK_PRIV_HTML_A_FILE_CONTENT")))(t)
		removedRefDefFile := must(e.AddFile(ctx, e.owner, "", child.ID, "MARK_REMOVED_REF_DEF_FILE.txt", strings.NewReader("MARK_REMOVED_REF_DEF_FILE_CONTENT")))(t)
		// File shown inside a removed passage AND a second time outside it: must stay visible.
		reusedFile := must(e.AddFile(ctx, e.owner, "", child.ID, "reused.png", strings.NewReader("REUSED_PNG_DATA")))(t)

		// Sibling public page in the SAME space owning a file hidden by a removed list item.
		sibling := must(e.CreatePage(ctx, e.owner, spaceID, NewPageInput{Title: "Sibling Guide", Body: ptr("Sibling.")}))(t)
		siblingHiddenFile := must(e.AddFile(ctx, e.owner, "", sibling.ID, "MARK_SIBLING_HIDDEN_FILE.txt", strings.NewReader("MARK_SIBLING_HIDDEN_FILE_CONTENT")))(t)
		must(e.UpdatePage(ctx, e.owner, sibling.ID, PageInput{
			Body: ptr("- " + privIssue.Key + " ![x](" + siblingHiddenFile.URL + ")"),
		}))(t)

		// Short links: private issue, private page, private file, public page.
		slPrivIssue := must(e.CreateShortLink(ctx, e.owner, "/i/"+privIssue.ID))(t)
		slPrivPage := must(e.CreateShortLink(ctx, e.owner, "/p/"+draftParent.ID))(t)
		slPrivFileCode := "Ab12Cd9"
		e.sql(`INSERT INTO short_links (code, path, created_by, created_at) VALUES (?, ?, ?, ?)`, slPrivFileCode, draftFile.URL, e.owner.UserID, now.UnixMilli())
		slPubPage := must(e.CreateShortLink(ctx, e.owner, "/p/"+root.ID))(t)

		// Old revision containing marked text and oldRevFile.
		must(e.UpdatePage(ctx, e.owner, child.ID, PageInput{
			Body: ptr("MARK_OLD_REV_BODY ![" + oldRevFile.Name + "](" + oldRevFile.URL + ")"),
			Note: ptr("MARK_OLD_REV_NOTE"),
		}))(t)

		// Current revision of child with every link form: tables, code links, short links,
		// reference links, HTML comments, code blocks, bare keys, and valid public links/files.
		currentBody := strings.Join([]string{
			"Welcome to the public guide. <!-- MARK_HTML_COMMENT ![" + commentFile.Name + "](" + commentFile.URL + ") -->",
			"",
			"| Item | Link | Bare |",
			"| --- | --- | --- |",
			"| Issue | [MARK_TABLE_ISSUE](/i/" + privIssue.ID + ") | " + privIssue.Key + " |",
			"| Page | [MARK_TABLE_PAGE](/p/" + privOtherPage.ID + ") | /p/" + archivedParent.ID + " |",
			"| File | [MARK_TABLE_FILE](" + draftFile.URL + ") | " + archivedFile.URL + " |",
			"| IssueFile | [MARK_ISSUE_LINK](" + issueFile.URL + ") | " + unrefFile.URL + " |",
			"| CrossWS | [MARK_OTHER_WS_LINK](/public/spaces/" + otherWSSpace + "/pages/" + otherWSPage.ID + ") | ok |",
			"| CrossSpaceFile | [MARK_CROSS_FILE](/api/v1/public/spaces/" + pubOtherSpace + "/files/" + pubOtherFile.ID + ") | ok |",
			"| PublicPage | [Root](/p/" + root.ID + "#intro) | [Companion](/p/" + pubOtherPage.ID + ") |",
			"",
			"Code link issue: [`MARK_CODE_ISSUE`](/i/" + privIssue.ID + ")",
			"Code link page: [`MARK_CODE_PAGE`](/p/" + draftParent.ID + ")",
			"Code link file: [`MARK_CODE_FILE`](" + draftFile.URL + ")",
			"Short private issue: [MARK_SL_ISSUE](/s/" + slPrivIssue.Code + ")",
			"Short private page: [MARK_SL_PAGE](/s/" + slPrivPage.Code + ")",
			"Short private file: [MARK_SL_FILE](/s/" + slPrivFileCode + ")",
			"Short public page: [Root short](/s/" + slPubPage.Code + ")",
			"Mention: [@" + e.owner.Name + "](/u/" + e.owner.UserID + ")",
			"List item with private issue:",
			"- " + privIssue.Key + " MARK_LIST_PRIVATE_ISSUE_REST",
			"  ![cont](" + listContFile.URL + ")",
			"- " + privIssue.Key + " ![listfile](" + listIssueFile.URL + ")",
			"- " + privIssue.Key + " ![removedref][removedimg]",
			"Private inline link image: [![x](" + privLinkFile.URL + ")](/p/" + draftParent.ID + ")",
			"Private issue link image: [![x](" + privIssueLinkFile.URL + ")](/i/" + privIssue.ID + ")",
			"Private short link image: [![x](" + privShortLinkFile.URL + ")](/s/" + slPrivPage.Code + ")",
			"Private ref link image: [![x](" + privRefLinkFile.URL + ")][privref]",
			`Private HTML anchor image: <a href="/p/` + draftParent.ID + `">![x](` + privHTMLAnchorFile.URL + `)</a>`,
			`Hidden then shown again: <a href="/p/` + draftParent.ID + `">![x](` + reusedFile.URL + `)</a>`,
			"Sibling hidden file: [MARK_SIBLING_HIDDEN_LINK](" + siblingHiddenFile.URL + ")",
			"",
			"Shown inline: ![diagram](" + shownInlineFile.URL + "#width=320)",
			"Shown reused: ![reused](" + reusedFile.URL + ")",
			"Shown ref: [guide][pubguide]",
			"",
			"```",
			"code sample with " + codeFile.URL,
			"```",
			"",
			"[pubguide]: " + shownRefFile.URL,
			"[unuseddef]: " + unusedDefFile.URL,
			"[removedimg]: " + removedRefDefFile.URL,
			"[privref]: /p/" + privOtherPage.ID,
			"Using [MARK_PRIV_REF][privref].",
		}, "\n")
		child = must(e.UpdatePage(ctx, e.owner, child.ID, PageInput{
			Body:       ptr(currentBody),
			ReplacedBy: ptr(root.ID),
		}))(t)
		must(e.UpdatePage(ctx, e.owner, child.ID, PageInput{Note: ptr("MARK_CURRENT_NOTE")}))(t)
		// Link issue, add comment, confirm page, watch page, set skill line.
		e.ok(e.LinkPageIssue(ctx, e.owner, child.ID, privIssue.ID))
		must(e.AddComment(ctx, e.owner, "", child.ID, "MARK_PAGE_COMMENT_BODY", ""))(t)
		must(e.ConfirmPage(ctx, confirmer, child.ID, child.Revision))(t)
		e.ok(e.SetWatching(ctx, watcher, "", child.ID, true))
		e.sql(`UPDATE pages SET skill_line = 'MARK_SKILL_LINE', skill_approved_revision = revision WHERE id = ?`, child.ID)

		// Fetch every public endpoint.
		tree := must(e.PublicSpacePages(ctx, "198.51.100.1", spaceID))(t)
		treeJSON, err := json.Marshal(tree)
		e.ok(err)

		// Verify tree contains only public pages with lifted parent IDs.
		gotIDs := make([]string, len(tree.Items))
		parentByID := map[string]string{}
		for i, n := range tree.Items {
			gotIDs[i] = n.ID
			parentByID[n.ID] = deref(n.ParentID)
		}
		for _, want := range []string{root.ID, child.ID, grandchild.ID, pubHTML.ID} {
			if !slices.Contains(gotIDs, want) {
				t.Errorf("tree missing public page %s (got %v)", want, gotIDs)
			}
		}
		for _, hidden := range []string{draftParent.ID, draftHTML.ID, archivedParent.ID, archivedHTML.ID, deletedParent.ID} {
			if slices.Contains(gotIDs, hidden) {
				t.Errorf("tree leaked hidden page %s", hidden)
			}
		}
		if parentByID[child.ID] != root.ID {
			t.Errorf("child parent_id=%q, want lifted %q", parentByID[child.ID], root.ID)
		}
		if parentByID[grandchild.ID] != child.ID {
			t.Errorf("grandchild parent_id=%q, want lifted %q", parentByID[grandchild.ID], child.ID)
		}

		// Public page JSON & Markdown.
		pubPage := must(e.PublicSpacePage(ctx, "198.51.100.1", spaceID, child.ID))(t)
		pageJSON, err := json.Marshal(pubPage)
		e.ok(err)

		// Strictly allow-list JSON keys of PublicPage and PublicPageNode.
		var pageMap map[string]any
		e.ok(json.Unmarshal(pageJSON, &pageMap))
		wantPageKeys := []string{"author_name", "body", "files", "html_url", "icon", "id", "kind", "markdown_url", "parent_id", "space", "space_id", "title", "updated_at"}
		gotPageKeys := make([]string, 0, len(pageMap))
		for k := range pageMap {
			gotPageKeys = append(gotPageKeys, k)
		}
		slices.Sort(gotPageKeys)
		if !slices.Equal(gotPageKeys, wantPageKeys) {
			t.Fatalf("PublicPage JSON keys = %v, want %v", gotPageKeys, wantPageKeys)
		}
		if pubPage.AuthorName != e.owner.Name {
			t.Errorf("author_name = %q, want %q", pubPage.AuthorName, e.owner.Name)
		}
		if deref(pubPage.ParentID) != root.ID {
			t.Errorf("PublicPage parent_id = %q, want lifted %q", deref(pubPage.ParentID), root.ID)
		}
		// Only actively shown files of child appear in pubPage.Files.
		gotFileIDs := make([]string, len(pubPage.Files))
		for i, f := range pubPage.Files {
			gotFileIDs[i] = f.ID
		}
		slices.Sort(gotFileIDs)
		wantFileIDs := []string{shownInlineFile.ID, shownRefFile.ID, reusedFile.ID}
		slices.Sort(wantFileIDs)
		if !slices.Equal(gotFileIDs, wantFileIDs) {
			t.Fatalf("PublicPage files = %v, want %v", gotFileIDs, wantFileIDs)
		}

		// Plain Markdown matches filtered JSON body.
		mdDl := must(e.PublicSpacePageMarkdown(ctx, "198.51.100.1", spaceID, child.ID))(t)
		var mdBuf bytes.Buffer
		e.ok(mdDl.Write(&mdBuf))
		mdText := mdBuf.String()
		if !strings.Contains(mdText, pubPage.Body) || !strings.HasPrefix(mdText, "# Child Guide\n\n") {
			t.Errorf("Markdown did not match filtered JSON body:\nMD:\n%s\nJSON body:\n%s", mdText, pubPage.Body)
		}

		// Every canary mark must be absent across tree JSON, page JSON, and Markdown.
		canaries := []string{
			"MARK_DRAFT_TITLE", "MARK_DRAFT_BODY", draftParent.ID,
			"MARK_DRAFT_HTML_TITLE", "MARK_DRAFT_HTML_BODY", draftHTML.ID,
			"MARK_ARCHIVED_TITLE", "MARK_ARCHIVED_BODY", archivedParent.ID,
			"MARK_ARCHIVED_HTML_TITLE", "MARK_ARCHIVED_HTML_BODY", archivedHTML.ID,
			"MARK_DELETED_TITLE", "MARK_DELETED_BODY", deletedParent.ID,
			"MARK_PAGE_COMMENT_BODY",
			"MARK_OLD_REV_BODY", "MARK_OLD_REV_NOTE", "MARK_CURRENT_NOTE",
			"MARK_PRIVATE_ISSUE_TITLE", privIssue.Key, privIssue.ID,
			"MARK_PRIVATE_OTHER_SPACE_PAGE_TITLE", "MARK_PRIVATE_OTHER_SPACE_PAGE_BODY", privOtherPage.ID,
			"MARK_OTHER_WS_PAGE_TITLE", "MARK_OTHER_WS_PAGE_BODY", otherWSPage.ID,
			"MARK_OTHER_WS_LINK", "MARK_CROSS_FILE", pubOtherFile.ID, "MARK_OTHER_SPACE_FILE",
			"MARK_DRAFT_FILE.txt", draftFile.ID,
			"MARK_ARCHIVED_FILE.txt", archivedFile.ID,
			"MARK_ISSUE_FILE.txt", issueFile.ID,
			"MARK_OLD_REV_FILE.txt", oldRevFile.ID,
			"MARK_UNREF_FILE.txt", unrefFile.ID,
			"MARK_COMMENT_FILE.txt", commentFile.ID,
			"MARK_UNUSED_DEF_FILE.txt", unusedDefFile.ID,
			"MARK_LIST_ISSUE_FILE.txt", listIssueFile.ID,
			"MARK_LIST_CONT_FILE.txt", listContFile.ID,
			"MARK_PRIV_LINK_FILE.txt", privLinkFile.ID,
			"MARK_PRIV_ISSUE_LINK_FILE.txt", privIssueLinkFile.ID,
			"MARK_PRIV_SHORT_LINK_FILE.txt", privShortLinkFile.ID,
			"MARK_PRIV_REF_LINK_FILE.txt", privRefLinkFile.ID,
			"MARK_PRIV_HTML_A_FILE.txt", privHTMLAnchorFile.ID,
			"MARK_REMOVED_REF_DEF_FILE.txt", removedRefDefFile.ID,
			"MARK_SIBLING_HIDDEN_FILE.txt", siblingHiddenFile.ID,
			"MARK_SIBLING_HIDDEN_LINK",
			"MARK_CONFIRMER_NAME", confirmer.UserID,
			"MARK_WATCHER_NAME", watcher.UserID,
			"MARK_SKILL_LINE",
			"MARK_HTML_COMMENT",
			"MARK_TABLE_ISSUE", "MARK_TABLE_PAGE", "MARK_TABLE_FILE", "MARK_ISSUE_LINK",
			"MARK_CODE_ISSUE", "MARK_CODE_PAGE", "MARK_CODE_FILE",
			"MARK_SL_ISSUE", slPrivIssue.Code,
			"MARK_SL_PAGE", slPrivPage.Code,
			"MARK_SL_FILE", slPrivFileCode,
			"MARK_LIST_PRIVATE_ISSUE_REST",
			"MARK_PRIV_REF",
			e.owner.UserID,
		}
		for _, mark := range canaries {
			for name, payload := range map[string]string{
				"tree JSON": string(treeJSON),
				"page JSON": string(pageJSON),
				"markdown":  mdText,
			} {
				if strings.Contains(payload, mark) {
					t.Errorf("%s leaked %q:\n%s", name, mark, payload)
				}
			}
		}

		// Public cross-links, short link to public page, and shown files were rewritten.
		for _, want := range []string{
			"/public/spaces/" + spaceID + "/pages/" + root.ID + "#intro",
			"/public/spaces/" + pubOtherSpace + "/pages/" + pubOtherPage.ID,
			"/public/spaces/" + spaceID + "/pages/" + root.ID,
			"@" + e.owner.Name,
			publicSpaceFileURL(spaceID, shownInlineFile.ID) + "#width=320",
			publicSpaceFileURL(spaceID, reusedFile.ID),
			publicSpaceFileURL(spaceID, shownRefFile.ID),
			"[Sign in to view](/sign-in)",
		} {
			if !strings.Contains(pubPage.Body, want) {
				t.Errorf("filtered body missing %q:\n%s", want, pubPage.Body)
			}
		}

		// Hidden pages return 404 on every public page route.
		for _, hiddenID := range []string{draftParent.ID, draftHTML.ID, archivedParent.ID, archivedHTML.ID, deletedParent.ID, privOtherPage.ID, otherWSPage.ID, pubOtherPage.ID} {
			e.refused(skip(e.PublicSpacePage(ctx, "198.51.100.2", spaceID, hiddenID)), "not_found")
			e.refused(skip(e.PublicSpacePageMarkdown(ctx, "198.51.100.2", spaceID, hiddenID)), "not_found")
			e.refused(skip(e.PublicSpaceHTMLPage(ctx, "198.51.100.2", spaceID, hiddenID)), "not_found")
		}

		// Shown files open with 200; every private or non-shown file returns 404 even with the right ID.
		for _, okFile := range []string{shownInlineFile.ID, shownRefFile.ID, reusedFile.ID} {
			_, content, err := e.PublicSpaceFile(ctx, "198.51.100.2", spaceID, okFile)
			e.ok(err)
			data, err := io.ReadAll(content)
			e.ok(content.Close())
			e.ok(err)
			if len(data) == 0 {
				t.Errorf("file %s returned empty content", okFile)
			}
		}
		for _, deniedFile := range []string{
			draftFile.ID, archivedFile.ID, issueFile.ID, oldRevFile.ID, unrefFile.ID, commentFile.ID, codeFile.ID, unusedDefFile.ID, pubOtherFile.ID,
			listIssueFile.ID, listContFile.ID, privLinkFile.ID, privIssueLinkFile.ID, privShortLinkFile.ID, privRefLinkFile.ID, privHTMLAnchorFile.ID, removedRefDefFile.ID, siblingHiddenFile.ID,
		} {
			e.refused(func() error { _, _, err := e.PublicSpaceFile(ctx, "198.51.100.2", spaceID, deniedFile); return err }(), "not_found")
		}
		if sib := must(e.PublicSpacePage(ctx, "198.51.100.2", spaceID, sibling.ID))(t); len(sib.Files) != 0 {
			t.Fatalf("sibling page leaked hidden files: %+v", sib.Files)
		}

		// HTML page: JSON omits raw body and markdown_url; Markdown route returns 404; HTML route serves raw doc.
		htmlMeta := must(e.PublicSpacePage(ctx, "198.51.100.3", spaceID, pubHTML.ID))(t)
		if htmlMeta.Kind != pageKindHTML || htmlMeta.Body != "" || htmlMeta.MarkdownURL != "" || htmlMeta.HTMLURL != publicSpaceHTMLURL(spaceID, pubHTML.ID) {
			t.Fatalf("unexpected public HTML metadata: %+v", htmlMeta)
		}
		e.refused(skip(e.PublicSpacePageMarkdown(ctx, "198.51.100.3", spaceID, pubHTML.ID)), "not_found")
		e.refused(skip(e.PublicSpaceHTMLPage(ctx, "198.51.100.3", spaceID, child.ID)), "not_found")
		if got := must(e.PublicSpaceHTMLPage(ctx, "198.51.100.3", spaceID, pubHTML.ID))(t); !strings.Contains(got, "<h1>Chart</h1>") {
			t.Fatalf("unexpected public HTML body: %q", got)
		}
	})
}

func TestSafeMarkdownNameUTF8(t *testing.T) {
	tests := []struct {
		name  string
		title string
		want  string
	}{
		{
			name:  "turkish",
			title: "a" + strings.Repeat("ş", 41),
			want:  "a" + strings.Repeat("ş", 39) + ".md",
		},
		{
			name:  "cyrillic",
			title: "a" + strings.Repeat("ж", 41),
			want:  "a" + strings.Repeat("ж", 39) + ".md",
		},
		{
			name:  "japanese",
			title: strings.Repeat("日", 30),
			want:  strings.Repeat("日", 26) + ".md",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := safeMarkdownName(tc.title, "page")
			if !utf8.ValidString(got) {
				t.Fatalf("invalid UTF-8 filename %q", got)
			}
			if got != tc.want {
				t.Fatalf("safeMarkdownName(%q) = %q, want %q", tc.title, got, tc.want)
			}
			if stem := strings.TrimSuffix(got, ".md"); len(stem) > 80 {
				t.Fatalf("stem length %d exceeds 80 bytes", len(stem))
			}
		})
	}
}
