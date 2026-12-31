package service

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// anonymous asks the public routes as somebody without an account. Each question
// comes from another address, so that the limit of requests stays out of the way.
type anonymous struct {
	e     *env
	asked int
}

func (e *env) anonymous() *anonymous { return &anonymous{e: e} }

func (v *anonymous) ip() string {
	v.asked++
	return fmt.Sprintf("198.51.%d.%d", v.asked/250, v.asked%250+1)
}

// lists gives the titles of the pages that the wiki lists, sorted.
func (v *anonymous) lists(space string) []string {
	v.e.t.Helper()
	tree, err := v.e.PublicSpacePages(v.e.t.Context(), v.ip(), space)
	if codeOf(err) == "not_found" {
		return nil
	}
	v.e.ok(err)
	titles := []string{}
	for _, n := range tree.Items {
		titles = append(titles, n.Title)
	}
	slices.Sort(titles)
	return titles
}

func (v *anonymous) page(space, page string) (PublicPage, error) {
	return v.e.PublicSpacePage(v.e.t.Context(), v.ip(), space, page)
}

// file says whether the file is served.
func (v *anonymous) file(space, file string) error {
	_, content, err := v.e.PublicSpaceFile(v.e.t.Context(), v.ip(), space, file)
	if err == nil {
		err = content.Close()
	}
	return err
}

func (e *env) newPage(space, title string, in NewPageInput) string {
	e.t.Helper()
	in.Title = title
	return must(e.CreatePage(e.t.Context(), e.owner, space, in))(e.t).ID
}

func (e *env) switchPage(page string, public, children bool) {
	e.t.Helper()
	must(e.SetPagePublic(e.t.Context(), e.owner, page, PagePublicInput{Public: public, WithChildren: children}))(e.t)
}

func (e *env) movePage(page string, in MovePageInput) {
	e.t.Helper()
	must(e.MovePage(e.t.Context(), e.owner, page, in))(e.t)
}

func (e *env) sharedSpace() string {
	e.t.Helper()
	var id string
	e.ok(e.DB.Q().Get(e.t.Context(), &id, `SELECT id FROM spaces WHERE workspace_id = ? AND project_id IS NULL`, e.ws.ID))
	return id
}

func TestPublicPageAndBranch(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.clock = func() time.Time { return time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC) }
		space, shared := e.space(e.p.ID), e.sharedSpace()
		v := e.anonymous()
		reads := func(step string, want ...string) {
			t.Helper()
			slices.Sort(want)
			if got := v.lists(space); !slices.Equal(got, want) {
				t.Fatalf("%s: visitors read %q, want %q", step, got, want)
			}
		}

		top := e.newPage(space, "Top", NewPageInput{})
		root := e.newPage(space, "Root", NewPageInput{ParentID: &top})
		sub := e.newPage(space, "Sub", NewPageInput{ParentID: &root})
		reads("nothing is switched on")

		e.switchPage(root, true, false)
		reads("the page alone", "Root")
		_, err := v.page(space, sub)
		e.refused(err, "not_found")

		e.switchPage(root, true, true)
		reads("with its sub-pages", "Root", "Sub")

		later := e.newPage(space, "Later", NewPageInput{ParentID: &sub})
		reads("a later sub-page is public too", "Root", "Sub", "Later")

		e.movePage(later, MovePageInput{ParentID: &top})
		reads("moved out of the branch", "Root", "Sub")
		e.movePage(later, MovePageInput{ParentID: &sub})
		reads("moved into it", "Root", "Sub", "Later")

		// A draft or an archived page between covers what is published below it, and is not read itself.
		draft := e.newPage(space, "Draft", NewPageInput{ParentID: &root, State: ptr("draft")})
		underDraft := e.newPage(space, "Under draft", NewPageInput{ParentID: &draft})
		archived := e.newPage(space, "Archived", NewPageInput{ParentID: &root})
		underArchived := e.newPage(space, "Under archived", NewPageInput{ParentID: &archived})
		must(e.UpdatePage(ctx, e.owner, archived, PageInput{Archived: ptr(true)}))(t)
		must(e.UpdatePage(ctx, e.owner, underArchived, PageInput{Archived: ptr(false)}))(t)
		reads("draft and archived between", "Root", "Sub", "Later", "Under draft", "Under archived")
		for _, hidden := range []string{draft, archived} {
			_, err := v.page(space, hidden)
			e.refused(err, "not_found")
		}
		for _, id := range []string{underDraft, underArchived} {
			if got := must(v.page(space, id))(t).ParentID; got == nil || *got != root {
				t.Errorf("parent_id = %v, want the public page above", got)
			}
		}

		// A page in the trash between covers nothing. Only a page that stayed behind shows it.
		e.sql(`UPDATE pages SET deleted_at = 1 WHERE id = ?`, draft)
		reads("a deleted page between", "Root", "Sub", "Later", "Under archived")
		e.sql(`UPDATE pages SET deleted_at = NULL WHERE id = ?`, draft)

		// The switch of the wiki stands beside the switch of the page.
		must(e.UpdateSpace(ctx, e.owner, space, SpaceInput{PublicWiki: ptr(true)}))(t)
		reads("the whole wiki", "Top", "Root", "Sub", "Later", "Under draft", "Under archived")
		// Who turns the wiki off learns which pages stay public by themselves.
		var stay []string
		for _, n := range must(e.Pages(ctx, e.owner, space, true))(t) {
			if n.PublicBySwitch {
				stay = append(stay, n.Title)
			}
		}
		slices.Sort(stay)
		if want := []string{"Later", "Root", "Sub", "Under archived", "Under draft"}; !slices.Equal(stay, want) {
			t.Errorf("public by their own switches: %q, want %q", stay, want)
		}
		must(e.UpdateSpace(ctx, e.owner, space, SpaceInput{PublicWiki: ptr(false)}))(t)
		reads("the wiki off again", "Root", "Sub", "Later", "Under draft", "Under archived")

		// An archived project publishes nothing.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{Archived: ptr(true)}))(t)
		reads("archived project")
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{Archived: ptr(false)}))(t)

		// The trash ends the switch, so that a restore never publishes.
		e.ok(e.DeletePage(ctx, e.owner, root, false))
		reads("in the trash")
		must(e.RestorePage(ctx, e.owner, root, nil))(t)
		reads("restored")

		// Another wiki did not decide it.
		e.switchPage(root, true, true)
		e.switchPage(sub, true, false)
		e.movePage(root, MovePageInput{SpaceID: &shared})
		if n := e.count(`SELECT COUNT(*) FROM page_public`); n != 0 {
			t.Errorf("%d switches went to the other wiki", n)
		}
		if got := v.lists(shared); got != nil {
			t.Errorf("the other wiki shows %q", got)
		}
		_, err = v.page(shared, sub)
		e.refused(err, "not_found")
	})
}

// Single pages are public in a wiki that is not. A visitor learns nothing about
// the pages above, beside and below them, nor what the wiki is called.
func TestPublicPageKeepsTheRestOfTheWikiPrivate(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.clock = func() time.Time { return time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC) }
		space, shared := e.space(e.p.ID), e.sharedSpace()
		v := e.anonymous()
		file := func(page, name string) File {
			return must(e.AddFile(ctx, e.owner, "", page, name, strings.NewReader("PNG "+name)))(t)
		}
		setBody := func(page string, lines ...string) {
			t.Helper()
			must(e.UpdatePage(ctx, e.owner, page, PageInput{Body: ptr(strings.Join(lines, "\n\n"))}))(t)
		}

		above := e.newPage(space, "PRIVATE_ABOVE", NewPageInput{})
		guide := e.newPage(space, "Guide", NewPageInput{ParentID: &above})
		beside := e.newPage(space, "PRIVATE_BESIDE", NewPageInput{ParentID: &above})
		below := e.newPage(space, "PRIVATE_BELOW", NewPageInput{ParentID: &guide})
		second := e.newPage(space, "Second", NewPageInput{})
		secretChart := e.newPage(space, "PRIVATE_CHART", NewPageInput{ParentID: &guide, Kind: ptr("html"), Body: ptr("<h1>Secret</h1>")})
		far := e.newPage(shared, "Far", NewPageInput{})
		farPrivate := e.newPage(shared, "PRIVATE_FAR", NewPageInput{})

		own := file(guide, "own.png")
		secondFile := file(second, "second.png")
		var hiddenFiles []File
		for i, page := range []string{above, beside, below, farPrivate} {
			f := file(page, fmt.Sprintf("hidden%d.png", i))
			setBody(page, "![x]("+f.URL+")")
			hiddenFiles = append(hiddenFiles, f)
		}
		setBody(second, "![second]("+secondFile.URL+")")
		wikiAddress := "/w/" + e.ws.Slug + "/p/" + e.p.Key + "/wiki"
		short := must(e.CreateShortLink(ctx, e.owner, "/p/"+beside))(t)
		lines := []string{
			"![own](" + own.URL + ")",
			"![second](" + secondFile.URL + ")",
			"[To second](/p/" + second + ")",
			"[To far](/p/" + far + ")",
			"[PRIVATE_ABOVE](/p/" + above + ")",
			"[PRIVATE_BESIDE](" + short.URL + ")",
			"[PRIVATE_BELOW](" + wikiAddress + "/" + below + ")",
			"[PRIVATE_FAR](/p/" + farPrivate + ")",
			"[PRIVATE_WIKI](" + wikiAddress + ")",
			"[PRIVATE_WIKI_BY_ID](/public/spaces/" + space + ")",
		}
		for i, f := range hiddenFiles {
			lines = append(lines, fmt.Sprintf("![PRIVATE_FILE%d](%s)", i, f.URL))
		}
		setBody(guide, lines...)
		setBody(far, "[To guide](/p/"+guide+")", "[PRIVATE_WIKI]("+wikiAddress+")")

		e.switchPage(guide, true, false)
		e.switchPage(second, true, false)
		e.switchPage(far, true, false)

		text := func(value any) string {
			t.Helper()
			raw, err := json.Marshal(value)
			e.ok(err)
			return string(raw)
		}
		hidden := []string{"PRIVATE", above, beside, below, farPrivate, secretChart, e.p.Name, "hidden0", "hidden1", "hidden2", "hidden3"}
		for _, f := range hiddenFiles {
			hidden = append(hidden, f.ID)
		}
		check := func(what, got string) {
			t.Helper()
			for _, word := range hidden {
				if strings.Contains(got, word) {
					t.Errorf("%s names %q: %s", what, word, got)
				}
			}
		}

		tree := must(e.PublicSpacePages(ctx, v.ip(), space))(t)
		if tree.Space.Name != "" || len(tree.Items) != 2 {
			t.Fatalf("tree = %+v, want the two switched pages of a nameless wiki", tree)
		}
		check("the tree", text(tree))
		ranks := []string{tree.Items[0].Rank, tree.Items[1].Rank}
		if ranks[0] != "000000" || ranks[1] != "000001" {
			t.Errorf("the ranks tell about the pages between: %q", ranks)
		}

		page := must(v.page(space, guide))(t)
		check("the page", text(page))
		if page.ParentID != nil {
			t.Errorf("parent_id = %q", *page.ParentID)
		}
		download := must(e.PublicSpacePageMarkdown(ctx, v.ip(), space, guide))(t)
		var md strings.Builder
		e.ok(download.Write(&md))
		check("the Markdown", md.String())
		for _, kept := range []string{
			publicSpaceFileURL(space, own.ID), publicSpaceFileURL(space, secondFile.ID),
			"/public/spaces/" + space + "/pages/" + second, "/public/spaces/" + shared + "/pages/" + far,
		} {
			if !strings.Contains(page.Body, kept) {
				t.Errorf("the page lost %s: %s", kept, page.Body)
			}
		}

		e.ok(v.file(space, own.ID))
		e.ok(v.file(space, secondFile.ID))
		for _, f := range hiddenFiles {
			e.refused(v.file(space, f.ID), "not_found")
			e.refused(v.file(shared, f.ID), "not_found")
		}
		// A private page answers as one that does not exist.
		_, missing := v.page(space, "no-such-page")
		for _, id := range []string{above, beside, below, secretChart, farPrivate} {
			if _, err := v.page(space, id); err == nil || err.Error() != missing.Error() {
				t.Errorf("page %s: %v", id, err)
			}
			_, err := e.PublicSpacePageMarkdown(ctx, v.ip(), space, id)
			e.refused(err, "not_found")
			_, err = e.PublicSpaceHTMLPage(ctx, v.ip(), space, id)
			e.refused(err, "not_found")
		}
		// A page is read in its own wiki only.
		_, err := v.page(shared, guide)
		e.refused(err, "not_found")

		// From a wiki that is public as a whole, the link to the single page stays one,
		// and the link to its wiki does not.
		must(e.UpdateSpace(ctx, e.owner, shared, SpaceInput{PublicWiki: ptr(true)}))(t)
		body := must(v.page(shared, far))(t).Body
		if !strings.Contains(body, "/public/spaces/"+space+"/pages/"+guide) {
			t.Errorf("the link to a single public page of another wiki: %s", body)
		}
		if strings.Contains(body, "PRIVATE_WIKI") || strings.Contains(body, "](/public/spaces/"+space+")") {
			t.Errorf("the link to a wiki with single public pages: %s", body)
		}

		// Switching off takes the page and its files away at once.
		e.switchPage(guide, false, false)
		_, err = v.page(space, guide)
		e.refused(err, "not_found")
		e.refused(v.file(space, own.ID), "not_found")
		e.ok(v.file(space, secondFile.ID))
	})
}

// Somebody switches a page on after reading the preview, so visitors must then
// get exactly what the preview showed.
func TestPublicPagePreviewIsWhatVisitorsGet(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.clock = func() time.Time { return time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC) }
		space := e.space(e.p.ID)
		v := e.anonymous()
		other := e.newPage(space, "PRIVATE_OTHER", NewPageInput{})
		root := e.newPage(space, "Root", NewPageInput{})
		sub := e.newPage(space, "Sub", NewPageInput{ParentID: &root})
		must(e.UpdatePage(ctx, e.owner, root, PageInput{Body: ptr("[Sub](/p/" + sub + ") [PRIVATE_OTHER](/p/" + other + ")")}))(t)

		text := func(value any) string {
			t.Helper()
			raw, err := json.Marshal(value)
			e.ok(err)
			return string(raw)
		}
		for _, children := range []bool{false, true} {
			as := PublicPreview{WithPage: root, WithChildren: children}
			tree := text(must(e.PreviewPublicPages(ctx, e.owner, space, as))(t))
			page := text(must(e.PreviewPublicPage(ctx, e.owner, space, root, as))(t))
			if strings.Contains(tree+page, "PRIVATE_OTHER") {
				t.Errorf("children %v: the preview names a private page: %s %s", children, tree, page)
			}
			if e.count(`SELECT COUNT(*) FROM page_public`) != 0 {
				t.Fatal("the preview switched something on")
			}
			e.switchPage(root, true, children)
			if got := text(must(e.PublicSpacePages(ctx, v.ip(), space))(t)); got != tree {
				t.Errorf("children %v, tree:\npreview %s\nvisitor %s", children, tree, got)
			}
			if got := text(must(v.page(space, root))(t)); got != page {
				t.Errorf("children %v, page:\npreview %s\nvisitor %s", children, page, got)
			}
			e.switchPage(root, false, false)
		}

		_, err := e.PreviewPublicPage(ctx, e.owner, space, sub, PublicPreview{WithPage: root})
		e.refused(err, "not_found")
		_, err = e.PreviewPublicPages(ctx, e.owner, e.sharedSpace(), PublicPreview{WithPage: root})
		e.refused(err, "not_found")
		e.ok(e.DeletePage(ctx, e.owner, root, false))
		_, err = e.PreviewPublicPages(ctx, e.owner, space, PublicPreview{WithPage: root})
		e.refused(err, "deleted")
	})
}

func TestPublicPageSwitchRightsAndWhatMembersSee(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		space, shared := e.space(e.p.ID), e.sharedSpace()
		top := e.newPage(space, "Top", NewPageInput{State: ptr("draft")})
		page := e.newPage(space, "Guide", NewPageInput{ParentID: &top})
		below := e.newPage(space, "Below", NewPageInput{ParentID: &page})
		wide := e.newPage(shared, "Wide", NewPageInput{})

		member := e.join("Mia Member", "member")
		viewer := e.join("Vera Viewer", "viewer")
		outsider := e.person("Oscar Outsider")
		lead := e.join("Lena Lead", "member")
		e.sql(`INSERT INTO project_members (project_id, user_id, role) VALUES (?, ?, 'lead')`, e.p.ID, lead.UserID)
		ownerKey := e.key(e.owner, "", []string{ScopeRead, ScopeWrite, ScopeDelete})
		bot := e.agent(e.owner, "Bot")
		e.sql(`INSERT INTO project_members (project_id, user_id, role) VALUES (?, ?, 'lead')`, e.p.ID, bot.UserID)
		agentSession := Actor{UserID: bot.UserID, Name: "Bot", Kind: "agent", Via: "web", SessionID: "s"}

		on := PagePublicInput{Public: true}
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
			e.refused(skip(e.SetPagePublic(ctx, c.who, page, on)), c.want)
		}
		e.refused(skip(e.SetPagePublic(ctx, lead, wide, on)), "forbidden")
		if n := e.count(`SELECT COUNT(*) FROM page_public`); n != 0 {
			t.Fatalf("%d switches after refusals", n)
		}

		sub := e.Live.Subscribe(member.UserID, 0)
		defer e.Live.Unsubscribe(sub)
		told := func() (n int) {
			for len(sub.C) > 0 {
				if m := <-sub.C; m.Kind == "space.updated" {
					n++
				}
			}
			return n
		}

		got := must(e.SetPagePublic(ctx, lead, page, PagePublicInput{Public: true, WithChildren: true}))(t)
		if v := got.Public; !v.Readable || v.Wiki || v.Own == nil || !v.Own.WithChildren || v.Above != nil {
			t.Errorf("own switch: %+v", v)
		}
		if told() != 1 {
			t.Error("a member was not told of the switch")
		}
		// The same again changes nothing.
		must(e.SetPagePublic(ctx, lead, page, PagePublicInput{Public: true, WithChildren: true}))(t)
		if n := e.count(`SELECT COUNT(*) FROM audit_log WHERE action = 'page.public' AND target_id = ?`, page); n != 1 || told() != 0 {
			t.Errorf("%d audit entries for one change", n)
		}

		if v := must(e.Page(ctx, member, below))(t).Public; !v.Readable || v.Own != nil || v.Above == nil || deref(v.Above.ID) != page || deref(v.Above.Title) != "Guide" {
			t.Errorf("below the switched page: %+v", v)
		}
		marks := map[string][2]bool{}
		for _, n := range must(e.Pages(ctx, member, space, false))(t) {
			marks[n.ID] = [2]bool{n.IsPublic, n.PublicBelow}
		}
		if marks[top] != [2]bool{} || marks[page] != [2]bool{true, true} || marks[below] != [2]bool{true, true} {
			t.Errorf("marks in the tree: %v", marks)
		}

		// A draft may be switched on, and is read once it is published. A reader
		// who cannot see the draft above learns no name of it.
		if v := must(e.SetPagePublic(ctx, e.owner, top, PagePublicInput{Public: true, WithChildren: true}))(t).Public; v.Readable || v.Own == nil {
			t.Errorf("draft: %+v", v)
		}
		e.switchPage(page, false, false)
		if v := must(e.Page(ctx, viewer, page))(t).Public; !v.Readable || v.Above == nil || v.Above.ID != nil || v.Above.Title != nil {
			t.Errorf("covered by a draft, read by a viewer: %+v", v)
		}
		must(e.UpdatePage(ctx, e.owner, top, PageInput{State: ptr("published")}))(t)
		if v := must(e.Page(ctx, viewer, top))(t).Public; !v.Readable || v.Own == nil {
			t.Errorf("published: %+v", v)
		}

		e.ok(e.DeletePage(ctx, e.owner, below, false))
		e.refused(skip(e.SetPagePublic(ctx, e.owner, below, on)), "deleted")
		text := must(e.Page(ctx, e.owner, below))(t)
		if text.Public.Readable {
			t.Error("a page in the trash is read")
		}
		var out strings.Builder
		download := must(e.ExportSpace(ctx, e.owner, space))(t)
		e.ok(download.Write(&out))
		target := e.space(e.project("Other", "OTHER").ID)
		must(e.ImportPages(ctx, e.owner, target, WikiImportInput{Name: download.Name, File: strings.NewReader(out.String()), Size: int64(out.Len())}))(t)
		must(e.CreateProjectFrom(ctx, e.owner, e.ws.ID, NewProjectInput{ProjectInput: ProjectInput{Name: ptr("Copy"), Key: ptr("COPY")}, CopyFrom: e.p.ID}))(t)
		if n := e.count(`SELECT COUNT(*) FROM page_public`); n != 1 {
			t.Errorf("%d switches, an export or a copy carried one", n)
		}
	})
}

// An agent or a key writes pages wherever it may, but what exists stays where
// only a person can make it readable without an account.
func TestOnlyAPersonMovesAPageToWhereEverybodyReadsIt(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		space, shared := e.space(e.p.ID), e.sharedSpace()
		bot := e.agent(e.owner, "Bot")
		ownerKey := e.key(e.owner, "", []string{ScopeRead, ScopeWrite, ScopeDelete})
		open := e.newPage(space, "Handbook", NewPageInput{})
		inside := e.newPage(space, "Inside", NewPageInput{ParentID: &open})
		private := e.newPage(space, "Private", NewPageInput{})
		withChild := e.newPage(space, "Box", NewPageInput{State: ptr("draft")})
		e.newPage(space, "In the box", NewPageInput{ParentID: &withChild})
		draft := e.newPage(space, "Draft", NewPageInput{State: ptr("draft")})
		alone := e.newPage(space, "Alone", NewPageInput{})
		e.switchPage(open, true, true)
		e.switchPage(alone, true, false)
		must(e.UpdateSpace(ctx, e.owner, shared, SpaceInput{PublicWiki: ptr(true)}))(t)

		below := MovePageInput{ParentID: &open}
		for _, who := range []Actor{bot, ownerKey} {
			for _, id := range []string{private, withChild, draft} {
				e.refused(skip(e.MovePage(ctx, who, id, below)), "session_required")
			}
			e.refused(skip(e.MovePage(ctx, who, private, MovePageInput{SpaceID: &shared})), "session_required")
			e.refused(skip(e.MovePage(ctx, who, private, MovePageInput{ParentID: &inside})), "session_required")
		}
		if n := e.count(`SELECT COUNT(*) FROM pages WHERE parent_id IN (?, ?)`, open, inside); n != 1 {
			t.Fatalf("%d pages moved after the refusals", n-1)
		}

		// What is readable already may be moved, and a new page may be written there.
		must(e.MovePage(ctx, bot, inside, MovePageInput{ParentID: &open}))(t)
		must(e.MovePage(ctx, bot, alone, below))(t)
		must(e.CreatePage(ctx, bot, space, NewPageInput{Title: "New", ParentID: &open}))(t)
		// Out of the public place, and between private ones, is free too.
		must(e.MovePage(ctx, bot, inside, MovePageInput{ParentID: &private}))(t)
		must(e.MovePage(ctx, bot, draft, MovePageInput{ParentID: &private}))(t)
		if n := e.count(`SELECT COUNT(*) FROM audit_log WHERE action = 'page.public_by_move'`); n != 0 {
			t.Fatalf("%d entries although nothing became public", n)
		}

		// A person does it, and the audit log says so.
		must(e.MovePage(ctx, e.owner, private, below))(t)
		if n := e.count(`SELECT COUNT(*) FROM audit_log WHERE action = 'page.public_by_move' AND target_id = ? AND target_name = 'Private' AND details LIKE ? AND details LIKE '%"title":"Private"%' AND details LIKE '%"title":"Inside"%'`, private, `%"pages":2%`); n != 1 {
			t.Errorf("%d audit entries for two pages that became public", n)
		}
	})
}

// What lies in the trash below a page is not covered by its switch, before a move or
// after it, but the page right below the moved one would be once it is restored.
func TestTrashBelowAPageThatMovesWithinAPublicPlace(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		space := e.space(e.p.ID)
		bot := e.agent(e.owner, "Bot")
		open := e.newPage(space, "Handbook", NewPageInput{})
		inside := e.newPage(space, "Inside", NewPageInput{ParentID: &open})
		old := e.newPage(space, "Old", NewPageInput{ParentID: &inside})
		e.newPage(space, "Below old", NewPageInput{ParentID: &old})
		alone := e.newPage(space, "Alone", NewPageInput{})
		gone := e.newPage(space, "Gone", NewPageInput{ParentID: &alone})
		e.switchPage(open, true, true)
		e.switchPage(alone, true, false)
		e.ok(e.DeletePage(ctx, e.owner, old, false))
		e.ok(e.DeletePage(ctx, e.owner, gone, false))

		must(e.MovePage(ctx, bot, inside, MovePageInput{AfterID: ptr("")}))(t)
		e.refused(skip(e.MovePage(ctx, bot, alone, MovePageInput{ParentID: &open})), "session_required")
	})
}

// A key without the right to delete keeps an attached file that it takes the
// text of. An upload that waits for its place is used up as before.
func TestTakingTheTextOfAFileRemovesItOnlyWithTheRightToDelete(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		space := e.space(e.p.ID)
		writer := e.key(e.owner, "", []string{ScopeRead, ScopeWrite})
		page := e.newPage(space, "Guide", NewPageInput{})
		is := e.issue("Plan", IssueInput{})
		onPage := must(e.AddFile(ctx, e.owner, "", page, "notes.md", strings.NewReader("# Notes")))(t)
		onIssue := must(e.AddFile(ctx, e.owner, is.ID, "", "plan.md", strings.NewReader("# Plan")))(t)

		if got := must(e.UpdatePage(ctx, writer, page, PageInput{FileID: &onPage.ID}))(t); got.Body != "# Notes" {
			t.Errorf("body = %q", got.Body)
		}
		must(e.UpdateIssue(ctx, writer, is.ID, IssueInput{FileID: &onIssue.ID}))(t)
		if n := e.count(`SELECT COUNT(*) FROM files WHERE id IN (?, ?)`, onPage.ID, onIssue.ID); n != 2 {
			t.Errorf("%d of 2 attached files are left", n)
		}
		must(e.UpdatePage(ctx, e.owner, page, PageInput{FileID: &onPage.ID}))(t)
		if n := e.count(`SELECT COUNT(*) FROM files WHERE id = ?`, onPage.ID); n != 0 {
			t.Error("a person's use of an attached file did not take it")
		}
	})
}
