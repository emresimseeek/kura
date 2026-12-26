package service

import (
	"bytes"
	"encoding/json"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/store"
)

func TestHTMLText(t *testing.T) {
	raw := `<!doctype html><html><head><title>Quarterly Report</title><style>.hidden{color:red} /* css-secret */</style></head>` +
		`<body><!-- comment-secret --><h1>Sales &amp; Margin</h1>` +
		`<script>const jsSecret = "</div> not-text"; if (a < b && c > d) { alert(1); }</script>` +
		`<noscript>noscript-secret</noscript><template>template-secret</template>` +
		`<p title="a > b">Revenue grew <strong>12%</strong>.</p><div><br>Done</div></body></html>`

	got := HTMLText(raw)
	for _, want := range []string{"Quarterly Report", "Sales & Margin", "Revenue grew 12%.", "Done"} {
		if !strings.Contains(got, want) {
			t.Errorf("HTMLText missing %q in %q", want, got)
		}
	}
	for _, forbid := range []string{"css-secret", "comment-secret", "jsSecret", "not-text", "noscript-secret", "template-secret", "<h1", "title="} {
		if strings.Contains(got, forbid) {
			t.Errorf("HTMLText leaked %q in %q", forbid, got)
		}
	}
}

func TestHTMLPagesLifecycleAndSafety(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		space := e.space(e.p.ID)
		otherSpace := e.space("")
		member := e.join("Mia Member", "member")
		viewer := e.join("Vera Viewer", "viewer")
		outsider := e.person("Oscar Outsider")

		tpl := must(e.CreateTemplate(ctx, e.owner, e.ws.ID, TemplateInput{Name: ptr("Spec"), Body: ptr("## Plan\n")}))(t)
		e.refused(skip(e.CreatePage(ctx, e.owner, space, NewPageInput{Title: "Bad", Kind: ptr("bogus")})), "invalid")
		e.refused(skip(e.CreatePage(ctx, e.owner, space, NewPageInput{Title: "Bad", Kind: ptr("html"), TemplateID: &tpl.ID})), "invalid")
		e.refused(skip(e.CreatePage(ctx, e.owner, space, NewPageInput{Title: "Bad", Kind: ptr("html"), Body: ptr(strings.Repeat("a", maxHTMLBody+1))})), "too_large")
		e.refused(skip(e.CreatePage(ctx, e.owner, space, NewPageInput{Title: "Bad", Kind: ptr("html"), Body: ptr("a\x00b")})), "invalid")

		// Upload staging file -> create HTML page consumes the file row so it is not listed as an attachment.
		const v1 = `<!doctype html><html><head><style>.hide{display:none} styletoken</style></head><body><h1>First Report</h1><script>scripttoken = 1;</script><p>alphaquadrant @Mia ` + `NOVA-1` + `</p></body></html>`
		staged := must(e.AddWorkspaceFile(ctx, e.owner, e.ws.ID, "report.html", strings.NewReader(v1)))(t)
		e.refused(skip(e.CreatePage(ctx, e.owner, space, NewPageInput{Title: "No", FileID: &staged.ID})), "invalid")
		e.refused(skip(e.CreatePage(ctx, e.owner, space, NewPageInput{Title: "No", Kind: ptr("html"), Body: ptr(v1), FileID: &staged.ID})), "invalid")
		e.refused(skip(e.CreatePage(ctx, member, space, NewPageInput{Title: "Steal", Kind: ptr("html"), FileID: &staged.ID})), "not_found")

		p := must(e.CreatePage(ctx, e.owner, space, NewPageInput{Title: "Report", Kind: ptr("html"), FileID: &staged.ID, State: ptr("draft")}))(t)
		if p.Kind != "html" || p.Body != v1 || len(p.Files) != 0 || len(p.Issues) != 0 {
			t.Fatalf("created page = %+v", p)
		}
		if n := e.count(`SELECT COUNT(*) FROM files WHERE id = ?`, staged.ID); n != 0 {
			t.Errorf("staging file %s was not consumed", staged.ID)
		}

		// Draft HTML page is invisible to viewers and outsiders; markdown pages answer 404 on HTMLPage.
		e.refused(skip(e.HTMLPage(ctx, viewer, p.ID)), "not_found")
		e.refused(skip(e.HTMLPage(ctx, outsider, p.ID)), "not_found")
		md := must(e.CreatePage(ctx, e.owner, space, NewPageInput{Title: "Link", Body: ptr("See [Report](/p/" + p.ID + ")")}))(t)
		e.refused(skip(e.HTMLPage(ctx, e.owner, md.ID)), "not_found")

		// Publish and replace via file_id; partial Markdown edits are refused.
		must(e.UpdatePage(ctx, e.owner, p.ID, PageInput{State: ptr("published")}))(t)
		e.refused(skip(e.UpdatePage(ctx, e.owner, p.ID, PageInput{Parts: TextChange{Edits: []TextEdit{{"First", "Second"}}}})), "invalid")
		if got := must(e.HTMLPage(ctx, viewer, p.ID))(t); got != v1 {
			t.Fatalf("viewer HTMLPage mismatch: %q", got)
		}

		// Search indexes extracted text only (no script/style tokens).
		if hits := must(e.Search(ctx, viewer, e.ws.ID, SearchInput{Q: "alphaquadrant"}))(t); len(hits) != 1 || hits[0].ID != p.ID {
			t.Fatalf("search alphaquadrant = %+v", hits)
		} else if passage := hits[0].Passage; len(passage) == 0 || strings.Contains(passage[0].Text, "<p>") {
			t.Errorf("search passage leaked HTML tags: %+v", passage)
		}
		for _, secret := range []string{"scripttoken", "styletoken"} {
			if hits := must(e.Search(ctx, viewer, e.ws.ID, SearchInput{Q: secret}))(t); len(hits) != 0 {
				t.Errorf("search leaked %s: %+v", secret, hits)
			}
		}

		const v2 = `<!doctype html><html><body><h1>Second Report</h1><p>betaquadrant</p></body></html>`
		staged2 := must(e.AddFile(ctx, e.owner, "", p.ID, "report-v2.html", strings.NewReader(v2)))(t)
		p2 := must(e.UpdatePage(ctx, e.owner, p.ID, PageInput{FileID: &staged2.ID, Revision: &p.Revision, Note: ptr("v2")}))(t)
		if p2.Revision != 2 || p2.Body != v2 || len(p2.Files) != 0 {
			t.Fatalf("updated page = %+v", p2)
		}

		// Restore revision 1, move space, trash and restore from trash.
		restored := must(e.RestorePage(ctx, e.owner, p.ID, ptr(int64(1))))(t)
		if restored.Kind != "html" || restored.Body != v1 || restored.Revision != 3 {
			t.Fatalf("restored page = %+v", restored)
		}
		must(e.MovePage(ctx, e.owner, p.ID, MovePageInput{SpaceID: &otherSpace}))(t)
		if got := must(e.Page(ctx, e.owner, p.ID))(t); got.Kind != "html" || got.SpaceID != otherSpace {
			t.Fatalf("moved page = %+v", got)
		}
		e.ok(e.DeletePage(ctx, e.owner, p.ID, false))
		must(e.RestorePage(ctx, e.owner, p.ID, nil))(t)
		if got := must(e.Page(ctx, e.owner, p.ID))(t); got.Kind != "html" || got.DeletedAt != nil {
			t.Fatalf("untrashed page = %+v", got)
		}

		// Draft->publish mentions: readers who could not see the draft learn of mentions on publish,
		// while editors who already saw the draft are not notified twice.
		draftMD := must(e.CreatePage(ctx, e.owner, space, NewPageInput{
			Title: "Draft Mentions", State: ptr("draft"),
			Body: ptr("Hi [@Mia Member](/u/" + member.UserID + ") and [@Vera Viewer](/u/" + viewer.UserID + ")"),
		}))(t)
		if items := must(e.Notifications(ctx, viewer, NotificationQuery{}))(t).Items; len(items) != 0 {
			t.Errorf("viewer heard of draft mention before publish: %+v", items)
		}
		if items := must(e.Notifications(ctx, member, NotificationQuery{}))(t).Items; len(items) != 1 {
			t.Errorf("member did not hear of draft mention on create: %+v", items)
		}
		must(e.UpdatePage(ctx, e.owner, draftMD.ID, PageInput{State: ptr("published")}))(t)
		if items := must(e.Notifications(ctx, viewer, NotificationQuery{}))(t).Items; len(items) != 1 {
			t.Errorf("viewer did not hear of draft mention on publish: %+v", items)
		}
		if items := must(e.Notifications(ctx, member, NotificationQuery{}))(t).Items; len(items) != 1 {
			t.Errorf("member got duplicate notification on publish: %+v", items)
		}

		// Briefing Around returns extracted HTML text; skills refuse HTML; standards clear/skip HTML.
		is := e.issue("Linked", IssueInput{})
		e.ok(e.LinkPageIssue(ctx, e.owner, p.ID, is.ID))
		_, aroundPages, err := e.Around(ctx, viewer, is.ID, 80)
		if err != nil {
			t.Fatal(err)
		}
		if got := aroundPages[p.ID]; !strings.Contains(got, "alphaquadrant") || strings.Contains(got, "scripttoken") || strings.Contains(got, "<h1>") {
			t.Errorf("Around returned %q for HTML page", got)
		}
		e.refused(skip(e.SetPageSkill(ctx, e.owner, p.ID, SkillInput{Line: "Use for charts"})), "invalid")
		e.sql(`UPDATE pages SET template_id = ?, standard_missing = '[{"kind":"section","name":"Plan"}]' WHERE id = ?`, tpl.ID, p.ID)
		if err := e.DB.Tx(ctx, func(q *store.Q) error { return markPages(ctx, q, "pg.id = ?", p.ID) }); err != nil {
			t.Fatal(err)
		}
		if got := must(e.Page(ctx, e.owner, p.ID))(t); len(got.StandardMissing) != 0 {
			t.Errorf("HTML page kept standard_missing = %+v", got.StandardMissing)
		}

		// Wiki export and import round-trip keeps kind, raw HTML bytes and metadata.
		must(e.MovePage(ctx, e.owner, p.ID, MovePageInput{SpaceID: &space}))(t)
		must(e.UpdatePage(ctx, e.owner, p.ID, PageInput{Icon: ptr("chart-column")}))(t)
		exp := must(e.ExportSpace(ctx, e.owner, space))(t)
		var zipBuf bytes.Buffer
		if err := exp.Write(&zipBuf); err != nil {
			t.Fatal(err)
		}
		dest := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{Name: ptr("Imported"), Key: ptr("IMP")}))(t)
		must(e.ImportPages(ctx, e.owner, dest.SpaceID, WikiImportInput{Name: exp.Name, File: bytes.NewReader(zipBuf.Bytes()), Size: int64(zipBuf.Len())}))(t)
		nodes := must(e.Pages(ctx, e.owner, dest.SpaceID, true))(t)
		found := false
		for _, n := range nodes {
			if n.Title == "Report" {
				found = true
				got := must(e.Page(ctx, e.owner, n.ID))(t)
				if got.Kind != "html" || got.Body != v1 || got.Icon != "chart-column" {
					t.Errorf("imported HTML page = kind:%s icon:%s body:%q", got.Kind, got.Icon, got.Body)
				}
			}
		}
		if !found {
			t.Fatalf("imported wiki lacks HTML page: %+v", nodes)
		}

		// Project transfer export and import preserves HTML kind and revisions.
		var raw bytes.Buffer
		if err := must(e.ExportProject(ctx, e.owner, e.p.ID, "json"))(t).Write(&raw); err != nil {
			t.Fatal(err)
		}
		var parsed struct {
			Pages []dumpPage `json:"pages"`
		}
		if err := json.Unmarshal(raw.Bytes(), &parsed); err != nil {
			t.Fatal(err)
		}
		sawDump := false
		for _, dp := range parsed.Pages {
			if dp.ID == p.ID {
				sawDump = true
				if dp.Kind != "html" || len(dp.Revisions) != 3 {
					t.Errorf("dump page = kind:%s revs:%d", dp.Kind, len(dp.Revisions))
				}
			}
		}
		if !sawDump {
			t.Fatal("project export omitted HTML page")
		}
		transferred := must(e.Import(ctx, e.owner, e.ws.ID, ImportInput{Data: raw.Bytes(), Key: "TRN"}))(t)
		trnNodes := must(e.Pages(ctx, e.owner, e.space(transferred.ProjectID), true))(t)
		foundTrn := false
		for _, n := range trnNodes {
			if n.Title == "Report" {
				foundTrn = true
				if got := must(e.Page(ctx, e.owner, n.ID))(t); got.Kind != "html" || got.Body != v1 {
					t.Errorf("transferred HTML page = kind:%s body:%q", got.Kind, got.Body)
				}
			}
		}
		if !foundTrn {
			t.Fatalf("transferred project lacks HTML page: %+v", trnNodes)
		}

		// Backup preserves html_pages.
		archive := filepath.Join(t.TempDir(), "backup.tar.gz")
		if _, err := e.Backup(ctx, archive); err != nil {
			t.Fatal(err)
		}
		check := must(e.CheckBackup(ctx, archive))(t)
		if check.State != checkGood {
			t.Fatalf("backup check = %+v", check)
		}
		_ = io.Discard
	})
}
