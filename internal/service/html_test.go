package service

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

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

func TestHTMLOutline(t *testing.T) {
	raw := `<!doctype html><html><head><title>Title</title><style>h1 { color: red } /* <h1>Style</h1> */</style></head>` +
		`<body><!-- <h2>Comment</h2> -->` +
		`<script>const s = "<h1>Script</h1>";</script>` +
		`<noscript><h2>Noscript</h2></noscript>` +
		`<textarea><h3>Textarea</h3></textarea>` +
		`<template><template><h4>Nested</h4></template><h5>Template</h5></template>` +
		`<template><script>const q = "</template>";</script><h6>Also hidden</h6></template>` +
		`<h1 title="a > b">Main &amp; Overview</h1>` +
		`<h2>Part <span>One</span><br>Details</h2>` +
		`<h3>   </h3><h4><!-- only comment --></h4><h5/>` +
		`<h3>Sub</h3><h4>Deep</h4><h5>Deeper</h5><h6>Deepest</h6>` +
		`</body></html>`
	got := HTMLOutline(raw)
	want := []string{
		"# Main & Overview",
		"## Part One Details",
		"### Sub",
		"#### Deep",
		"##### Deeper",
		"###### Deepest",
	}
	if len(got) != len(want) {
		t.Fatalf("HTMLOutline = %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("HTMLOutline[%d] = %q, want %q", i, got[i], want[i])
		}
	}
	if empty := HTMLOutline("<p>No headings</p>"); len(empty) != 0 {
		t.Errorf("empty HTMLOutline = %q", empty)
	}
}

func TestHTMLSection(t *testing.T) {
	raw := `<!doctype html><html><head><title>Dashboard</title><style>.h{color:red} style-secret</style></head>` +
		`<body><p>Before</p>` +
		`<h1 title="a > b">Dashboard</h1>` +
		`<script>const fake = "<h2>Fake</h2>";</script>` +
		`<p>Intro &amp; summary.</p>` +
		`<template><h2>Hidden</h2><p>tpl-secret</p></template>` +
		`<h2>Part <span>One</span></h2><p>First body.</p>` +
		`<h3>Details</h3><p>Detail one.</p>` +
		`<h2>Part Two</h2><p>Second body.</p>` +
		`<h3>Details</h3><p>Detail two.</p>` +
		`<h2>Empty</h2>` +
		`<h2>Use ` + "`code`" + ` &amp; *stars* ##</h2><p>Literal marks.</p>` +
		`<h1>#1 Priority</h1><p>Top item.</p>` +
		`<h1>More</h1>` +
		`<h2>Level</h2><p>Outer level.</p><h3>Level</h3><p>Inner level.</p>` +
		`<h2>???</h2><p>First symbols.</p><h2>!!!</h2><p>Second symbols.</p>` +
		`<h2>Next</h2><p>After.</p>` +
		`<h2>Unclosed<p>Folded into heading</p><h2>After Unclosed</h2><p>Tail.</p>` +
		`</body></html>`

	// Every heading returned by HTMLOutline can be matched back directly (duplicates refuse).
	outline := HTMLOutline(raw)
	for _, h := range outline {
		sec, err := HTMLSection(raw, h)
		if h == "### Details" {
			says(t, err, "invalid", "2 sections", `"### Details" at offset`, `under "## Part One"`, `under "## Part Two"`, "as #details", "as #details-1", "by its address")
			continue
		}
		if err != nil {
			t.Errorf("HTMLSection(%q) failed: %v", h, err)
			continue
		}
		if sec.Heading != h {
			t.Errorf("HTMLSection(%q).Heading = %q", h, sec.Heading)
		}
	}

	// Title-matching h1 is still a section on HTML pages, includes subsections, and strips scripts/templates.
	dash, err := HTMLSection(raw, "Dashboard")
	if err != nil || dash.Heading != "# Dashboard" {
		t.Fatalf("Dashboard = %+v %v", dash, err)
	}
	for _, want := range []string{"Intro & summary.", "Part One", "Detail one.", "Second body.", "Detail two."} {
		if !strings.Contains(dash.Text, want) {
			t.Errorf("Dashboard missing %q in %q", want, dash.Text)
		}
	}
	for _, forbid := range []string{"Before", "style-secret", "Fake", "tpl-secret", "#1 Priority"} {
		if strings.Contains(dash.Text, forbid) {
			t.Errorf("Dashboard leaked %q in %q", forbid, dash.Text)
		}
	}
	p := PageDetail{Page: Page{PageNode: PageNode{Title: "Dashboard", Kind: pageKindHTML}, Body: raw}}
	if viaPage, err := p.Section("# Dashboard"); err != nil || viaPage != dash {
		t.Errorf("PageDetail.Section(# Dashboard) = %+v %v, want %+v", viaPage, err, dash)
	}

	// Case-insensitive match, section stops at next same-or-higher heading, and empty section returns "".
	if got, err := HTMLSection(raw, "part one"); err != nil || got != (TextSection{Heading: "## Part One", Text: "First body.\nDetails\nDetail one."}) {
		t.Errorf("part one = %+v %v", got, err)
	}
	if got, err := HTMLSection(raw, "Empty"); err != nil || got != (TextSection{Heading: "## Empty", Text: ""}) {
		t.Errorf("Empty = %+v %v", got, err)
	}
	if got, err := HTMLSection(raw, "Use `code` & *stars* ##"); err != nil || got != (TextSection{Heading: "## Use `code` & *stars* ##", Text: "Literal marks."}) {
		t.Errorf("literal marks = %+v %v", got, err)
	}
	if got, err := HTMLSection(raw, "#1 Priority"); err != nil || got != (TextSection{Heading: "# #1 Priority", Text: "Top item."}) {
		t.Errorf("#1 Priority = %+v %v", got, err)
	}
	if got, err := HTMLSection(raw, "Unclosed Folded into heading"); err != nil || got.Text != "" {
		t.Errorf("unclosed heading = %+v %v", got, err)
	}
	if got, err := HTMLSection(raw, "After Unclosed"); err != nil || got.Text != "Tail." {
		t.Errorf("After Unclosed = %+v %v", got, err)
	}

	// Duplicate headings: text and heading+level refuse; #slug, #slug-1 and unique slug-1 select directly.
	_, err = HTMLSection(raw, "Details")
	says(t, err, "invalid", "2 sections", `under "## Part One" as #details`, `under "## Part Two" as #details-1`, "#details-1")
	_, err = HTMLSection(raw, "details")
	says(t, err, "invalid", "2 sections", "as #details", "as #details-1")
	if got, err := HTMLSection(raw, "#details"); err != nil || got != (TextSection{Heading: "#details", Text: "Detail one."}) {
		t.Errorf("#details = %+v %v", got, err)
	}
	if got, err := HTMLSection(raw, "#details-1"); err != nil || got != (TextSection{Heading: "#details-1", Text: "Detail two."}) {
		t.Errorf("#details-1 = %+v %v", got, err)
	}
	if got, err := HTMLSection(raw, "details-1"); err != nil || got != (TextSection{Heading: "#details-1", Text: "Detail two."}) {
		t.Errorf("details-1 = %+v %v", got, err)
	}

	// Same text on two levels: unqualified refuses; level marks pick the exact one.
	_, err = HTMLSection(raw, "Level")
	says(t, err, "invalid", "2 sections", `"## Level" at offset`, `"### Level" at offset`, "as #level", "as #level-1")
	if got, err := HTMLSection(raw, "## Level"); err != nil || got != (TextSection{Heading: "## Level", Text: "Outer level.\nLevel\nInner level."}) {
		t.Errorf("## Level = %+v %v", got, err)
	}
	if got, err := HTMLSection(raw, "### Level"); err != nil || got != (TextSection{Heading: "### Level", Text: "Inner level."}) {
		t.Errorf("### Level = %+v %v", got, err)
	}

	// Headings without letters or digits get section / section-1 addresses.
	if got, err := HTMLSection(raw, "???"); err != nil || got != (TextSection{Heading: "## ???", Text: "First symbols."}) {
		t.Errorf("??? = %+v %v", got, err)
	}
	if got, err := HTMLSection(raw, "#section-1"); err != nil || got != (TextSection{Heading: "## !!!", Text: "Second symbols."}) {
		t.Errorf("#section-1 = %+v %v", got, err)
	}

	// Empty name, wrong level, missing heading, and document without headings.
	_, err = HTMLSection(raw, " ")
	says(t, err, "invalid", "Give the heading")
	_, err = HTMLSection(raw, "# Part One")
	says(t, err, "invalid", "0 matches", `"# Dashboard"`, `"## Part One"`)
	_, err = HTMLSection(raw, "Missing")
	says(t, err, "invalid", "0 matches", `"# Dashboard"`)
	_, err = HTMLSection("<p>No headings</p>", "Intro")
	says(t, err, "invalid", "0 matches", "no sections")

	// Pages near the 2 MB limit with hundreds of thousands of headings stay linear.
	t.Run("many headings", func(t *testing.T) {
		dupCount := maxHTMLBody / len("<h1>a")
		dups := strings.Repeat("<h1>a", dupCount)

		start := time.Now()
		_, err := HTMLSection(dups, "a")
		dupElapsed := time.Since(start)
		says(t, err, "invalid",
			fmt.Sprintf("%d sections", dupCount),
			"as #a-9",
			fmt.Sprintf("%d more", dupCount-maxNamed),
			fmt.Sprintf("such as #a-%d", dupCount-1),
		)
		if got := strings.Count(err.Error(), " at offset "); got != maxNamed {
			t.Errorf("duplicate refusal listed %d places, want %d: %v", got, maxNamed, err)
		}
		if strings.Contains(err.Error(), "as #a-10,") {
			t.Errorf("duplicate refusal listed more than %d places: %v", maxNamed, err)
		}

		start = time.Now()
		got, err := HTMLSection(dups, "#a")
		addrElapsed := time.Since(start)
		if err != nil || got != (TextSection{Heading: "#a", Text: ""}) {
			t.Errorf("HTMLSection(dups, #a) = %+v %v", got, err)
		}

		var distinctBuf strings.Builder
		distinctBuf.Grow(maxHTMLBody)
		distinctCount := 0
		for i := 0; ; i++ {
			entry := "<h1>h" + strconv.Itoa(i)
			if distinctBuf.Len()+len(entry) > maxHTMLBody {
				break
			}
			distinctBuf.WriteString(entry)
			distinctCount++
		}
		distinct := distinctBuf.String()

		start = time.Now()
		_, err = HTMLSection(distinct, "Missing")
		missElapsed := time.Since(start)
		says(t, err, "invalid",
			"0 matches",
			`"# h0"`,
			`"# h9"`,
			fmt.Sprintf("%d more", distinctCount-maxNamed),
		)
		if strings.Contains(err.Error(), `"# h10"`) {
			t.Errorf("missing refusal listed more than %d headings: %v", maxNamed, err)
		}
		t.Logf("many headings (%d dup, %d distinct): dup=%s addr=%s miss=%s", dupCount, distinctCount, dupElapsed, addrElapsed, missElapsed)
		const maxElapsed = 10 * time.Second
		for _, tc := range []struct {
			name    string
			elapsed time.Duration
		}{
			{"duplicate refusal", dupElapsed},
			{"address read", addrElapsed},
			{"missing refusal", missElapsed},
		} {
			if tc.elapsed > maxElapsed {
				t.Errorf("%s took %s, want <= %s", tc.name, tc.elapsed, maxElapsed)
			}
		}
	})
}

func TestMarkdownFileIDRoundTripAndRules(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		space := e.space(e.p.ID)
		member := e.join("Mia Member", "member")
		otherWS := must(e.CreateWorkspace(ctx, e.owner, WorkspaceInput{Name: ptr("Other")}))(t)
		readKey := e.key(e.owner, "", []string{ScopeRead})
		readKey.Via = "mcp"

		// 200 KB LF Markdown round-trip on page and issue.
		big := "# Long Document\n\n" + strings.Repeat("Paragraph line with **markdown** and `code`.\n", 4500)
		if len(big) < 200_000 || len(big) > maxBody {
			t.Fatalf("unexpected fixture size %d", len(big))
		}
		stagedPage := must(e.AddWorkspaceFile(ctx, e.owner, e.ws.ID, "doc.md", strings.NewReader(big)))(t)
		page := must(e.CreatePage(ctx, e.owner, space, NewPageInput{Title: "Big Doc", FileID: &stagedPage.ID}))(t)
		if page.Body != big || len(page.Files) != 0 || e.count(`SELECT COUNT(*) FROM files WHERE id = ?`, stagedPage.ID) != 0 {
			t.Fatalf("create page from file failed: len=%d files=%d", len(page.Body), len(page.Files))
		}
		pgTicket := must(e.PreparePageDownload(ctx, readKey, page.ID))(t)
		gotPGFile, gotPGData, err := readDownload(t, e, downloadToken(pgTicket), "192.0.2.70", true)
		if err != nil || gotPGData != big || gotPGFile.Name != "Big Doc.md" {
			t.Fatalf("page download: name=%q len=%d err=%v", gotPGFile.Name, len(gotPGData), err)
		}

		// BOM dropped; CRLF normalized to LF as body() does.
		withBOM := "\xef\xbb\xbf# Title\nBody line\n"
		bomFile := must(e.AddWorkspaceFile(ctx, e.owner, e.ws.ID, "bom.MARKDOWN", strings.NewReader(withBOM)))(t)
		page2 := must(e.UpdatePage(ctx, e.owner, page.ID, PageInput{FileID: &bomFile.ID, Revision: &page.Revision, Note: ptr("bom")}))(t)
		if page2.Body != "# Title\nBody line\n" || page2.Revision != 2 || len(page2.Files) != 0 {
			t.Fatalf("BOM update got rev=%d body=%q files=%d", page2.Revision, page2.Body, len(page2.Files))
		}
		crlfFile := must(e.AddWorkspaceFile(ctx, e.owner, e.ws.ID, "win.TXT", strings.NewReader("one\r\ntwo\r\n")))(t)
		page3 := must(e.UpdatePage(ctx, e.owner, page.ID, PageInput{FileID: &crlfFile.ID, Revision: &page2.Revision}))(t)
		if page3.Body != "one\ntwo\n" {
			t.Fatalf("CRLF update got %q, want %q", page3.Body, "one\ntwo\n")
		}

		// Stale revision rolls back and keeps the file for a retry.
		retryFile := must(e.AddWorkspaceFile(ctx, e.owner, e.ws.ID, "retry.md", strings.NewReader("Retry text")))(t)
		staleRev := page2.Revision
		e.refused(skip(e.UpdatePage(ctx, e.owner, page.ID, PageInput{FileID: &retryFile.ID, Revision: &staleRev})), "stale")
		if e.count(`SELECT COUNT(*) FROM files WHERE id = ?`, retryFile.ID) != 1 {
			t.Fatal("stale page update deleted retry file")
		}
		page4 := must(e.UpdatePage(ctx, e.owner, page.ID, PageInput{FileID: &retryFile.ID, Revision: &page3.Revision}))(t)
		if page4.Body != "Retry text" || e.count(`SELECT COUNT(*) FROM files WHERE id = ?`, retryFile.ID) != 0 {
			t.Fatalf("retry page update failed: %q", page4.Body)
		}

		// Issues: create, update with own staged file and with file attached to the exact issue, and download.
		stagedIssue := must(e.AddWorkspaceFile(ctx, e.owner, e.ws.ID, "task.md", strings.NewReader(big)))(t)
		is := must(e.CreateIssue(ctx, e.owner, e.p.ID, IssueInput{Title: ptr("Big Task"), FileID: &stagedIssue.ID}))(t)
		if is.Description != big || len(is.Files) != 0 || e.count(`SELECT COUNT(*) FROM files WHERE id = ?`, stagedIssue.ID) != 0 {
			t.Fatalf("create issue from file failed: len=%d files=%d", len(is.Description), len(is.Files))
		}
		isTicket := must(e.PrepareIssueDownload(ctx, readKey, is.ID))(t)
		gotISFile, gotISData, err := readDownload(t, e, downloadToken(isTicket), "192.0.2.71", true)
		if err != nil || gotISData != big || gotISFile.Name != is.Key+".md" {
			t.Fatalf("issue download: name=%q len=%d err=%v", gotISFile.Name, len(gotISData), err)
		}
		attached := must(e.AddFile(ctx, e.owner, is.ID, "", "desc.md", strings.NewReader("Attached update")))(t)
		otherIs := e.issue("Other", IssueInput{})
		e.refused(skip(e.UpdateIssue(ctx, e.owner, otherIs.ID, IssueInput{FileID: &attached.ID})), "not_found")
		is2 := must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{FileID: &attached.ID, Revision: &is.Revision}))(t)
		if is2.Description != "Attached update" || len(is2.Files) != 0 {
			t.Fatalf("update issue from attached file: desc=%q files=%d", is2.Description, len(is2.Files))
		}

		// Stale revision on issue keeps file for retry.
		isRetry := must(e.AddWorkspaceFile(ctx, e.owner, e.ws.ID, "iretry.md", strings.NewReader("Second try")))(t)
		e.refused(skip(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{FileID: &isRetry.ID, Revision: &is.Revision})), "stale")
		if e.count(`SELECT COUNT(*) FROM files WHERE id = ?`, isRetry.ID) != 1 {
			t.Fatal("stale issue update deleted retry file")
		}
		is3 := must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{FileID: &isRetry.ID, Revision: &is2.Revision}))(t)
		if is3.Description != "Second try" {
			t.Fatalf("retry issue update = %q", is3.Description)
		}

		// CreateIssueFrom with template + file_id.
		tplSrc := e.issue("Template src", IssueInput{Description: ptr("Template body")})
		tpl := must(e.SaveIssueTemplate(ctx, e.owner, tplSrc.ID, "BugTpl"))(t)
		tplFile := must(e.AddWorkspaceFile(ctx, e.owner, e.ws.ID, "tpl.md", strings.NewReader("From file wins")))(t)
		fromTpl := must(e.CreateIssueFrom(ctx, e.owner, e.p.ID, NewIssueInput{IssueInput: IssueInput{Title: ptr("With Tpl"), FileID: &tplFile.ID}, Template: tpl.ID}))(t)
		if fromTpl.Description != "From file wins" || e.count(`SELECT COUNT(*) FROM files WHERE id = ?`, tplFile.ID) != 0 {
			t.Fatalf("template + file_id = %q", fromTpl.Description)
		}

		// Conflicts with body/description/edits/section, bulk, and plan.
		conflictFile := must(e.AddWorkspaceFile(ctx, e.owner, e.ws.ID, "c.md", strings.NewReader("ok")))(t)
		e.refused(skip(e.CreatePage(ctx, e.owner, space, NewPageInput{Title: "C", Body: ptr("x"), FileID: &conflictFile.ID})), "invalid")
		e.refused(skip(e.UpdatePage(ctx, e.owner, page.ID, PageInput{Body: ptr("x"), FileID: &conflictFile.ID})), "invalid")
		e.refused(skip(e.UpdatePage(ctx, e.owner, page.ID, PageInput{FileID: &conflictFile.ID, Parts: TextChange{Edits: []TextEdit{{"a", "b"}}}})), "invalid")
		e.refused(skip(e.UpdatePage(ctx, e.owner, page.ID, PageInput{FileID: &conflictFile.ID, Parts: TextChange{Section: &TextSection{Heading: "H", Text: "T"}}})), "invalid")
		e.refused(skip(e.CreateIssue(ctx, e.owner, e.p.ID, IssueInput{Title: ptr("C"), Description: ptr("x"), FileID: &conflictFile.ID})), "invalid")
		e.refused(skip(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{Description: ptr("x"), FileID: &conflictFile.ID})), "invalid")
		e.refused(skip(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{FileID: &conflictFile.ID, Parts: TextChange{Edits: []TextEdit{{"a", "b"}}}})), "invalid")
		e.refused(skip(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{FileID: &conflictFile.ID, Parts: TextChange{Section: &TextSection{Heading: "H", Text: "T"}}})), "invalid")
		e.refused(skip(e.BulkIssues(ctx, e.owner, BulkInput{IDs: []string{is.ID}, Change: &IssueInput{FileID: &conflictFile.ID}})), "invalid")
		e.refused(skip(e.CreateIssuePlan(ctx, e.owner, e.p.ID, IssuePlanInput{Issue: IssueInput{Title: ptr("M"), FileID: &conflictFile.ID}, Plan: []PlannedIssue{{IssueInput: IssueInput{Title: ptr("S")}}}})), "invalid")
		e.refused(skip(e.CreateIssuePlan(ctx, e.owner, e.p.ID, IssuePlanInput{Issue: IssueInput{Title: ptr("M")}, Plan: []PlannedIssue{{IssueInput: IssueInput{Title: ptr("S"), FileID: &conflictFile.ID}}}})), "invalid")

		// Validation: extension, size (> 500,000), invalid UTF-8, NUL, other workspace, other user, read-only key.
		pdfFile := must(e.AddWorkspaceFile(ctx, e.owner, e.ws.ID, "spec.pdf", strings.NewReader("%PDF-1.4")))(t)
		htmlFile := must(e.AddWorkspaceFile(ctx, e.owner, e.ws.ID, "page.html", strings.NewReader("<p>hi</p>")))(t)
		nulFile := must(e.AddWorkspaceFile(ctx, e.owner, e.ws.ID, "nul.md", strings.NewReader("a\x00b")))(t)
		badUTF8File := must(e.AddWorkspaceFile(ctx, e.owner, e.ws.ID, "bad.md", bytes.NewReader([]byte{0xff, 0xfe})))(t)
		tooBigFile := must(e.AddWorkspaceFile(ctx, e.owner, e.ws.ID, "big.md", strings.NewReader(strings.Repeat("a", maxBody+1))))(t)
		foreignFile := must(e.AddWorkspaceFile(ctx, e.owner, otherWS.ID, "foreign.md", strings.NewReader("secret")))(t)
		for _, bad := range []string{pdfFile.ID, htmlFile.ID, nulFile.ID, badUTF8File.ID} {
			e.refused(skip(e.CreatePage(ctx, e.owner, space, NewPageInput{Title: "Bad", FileID: &bad})), "invalid")
			e.refused(skip(e.CreateIssue(ctx, e.owner, e.p.ID, IssueInput{Title: ptr("Bad"), FileID: &bad})), "invalid")
		}
		e.refused(skip(e.CreatePage(ctx, e.owner, space, NewPageInput{Title: "Big", FileID: &tooBigFile.ID})), "too_large")
		e.refused(skip(e.CreateIssue(ctx, e.owner, e.p.ID, IssueInput{Title: ptr("Big"), FileID: &tooBigFile.ID})), "too_large")
		e.refused(skip(e.CreatePage(ctx, e.owner, space, NewPageInput{Title: "Foreign", FileID: &foreignFile.ID})), "not_found")
		e.refused(skip(e.CreateIssue(ctx, e.owner, e.p.ID, IssueInput{Title: ptr("Foreign"), FileID: &foreignFile.ID})), "not_found")
		e.refused(skip(e.CreatePage(ctx, member, space, NewPageInput{Title: "Steal", FileID: &conflictFile.ID})), "not_found")
		e.refused(skip(e.CreateIssue(ctx, member, e.p.ID, IssueInput{Title: ptr("Steal"), FileID: &conflictFile.ID})), "not_found")
		e.refused(skip(e.CreatePage(ctx, readKey, space, NewPageInput{Title: "RO", FileID: &conflictFile.ID})), "forbidden")
		e.refused(skip(e.CreateIssue(ctx, readKey, e.p.ID, IssueInput{Title: ptr("RO"), FileID: &conflictFile.ID})), "forbidden")

		// Mentions and linked issues still run when loaded from file_id.
		mentionFile := must(e.AddWorkspaceFile(ctx, e.owner, e.ws.ID, "links.md", strings.NewReader("See "+is.Key+" and [@Mia Member](/u/"+member.UserID+")")))(t)
		linked := must(e.CreatePage(ctx, e.owner, space, NewPageInput{Title: "Links", FileID: &mentionFile.ID}))(t)
		if len(linked.Issues) != 1 || linked.Issues[0].ID != is.ID {
			t.Errorf("page created from file_id did not link mentioned issue: %+v", linked.Issues)
		}
	})
}
