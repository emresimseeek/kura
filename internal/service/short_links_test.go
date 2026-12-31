package service

import (
	"fmt"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestShortLinks(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
		e.clock = func() time.Time { return now }

		viewer := e.join("Vera Viewer", "viewer", e.p.ID)
		must(e.AddUser(ctx, "Otto Outsider", "otto@example.com", password, false))(t)
		outsider := must(e.login("otto@example.com", password, ""))(t)
		private := e.project("Secret", "SEC")
		must(e.UpdateProject(ctx, e.owner, private.ID, ProjectInput{Visibility: ptr("private")}))(t)
		secIssue := must(e.CreateIssue(ctx, e.owner, private.ID, IssueInput{Title: ptr("Hidden")}))(t)
		_, readTok, err := e.CreateAPIKey(ctx, e.owner, APIKeyInput{Name: "Read only", Scopes: []string{"read"}})
		e.ok(err)
		readKey := must(e.KeyActor(ctx, readTok, "api", ""))(t)
		_, viewerReadTok, err := e.CreateAPIKey(ctx, viewer, APIKeyInput{Name: "Viewer read", Scopes: []string{"read"}})
		e.ok(err)
		viewerReadKey := must(e.KeyActor(ctx, viewerReadTok, "api", ""))(t)
		_, viewerWriteTok, err := e.CreateAPIKey(ctx, viewer, APIKeyInput{Name: "Viewer write", Scopes: []string{"read", "write"}})
		e.ok(err)
		viewerWriteKey := must(e.KeyActor(ctx, viewerWriteTok, "api", ""))(t)

		is := e.issue("First issue", IssueInput{})
		projSpace := e.space(e.p.ID)
		sharedSpace := e.space("")
		pg := must(e.CreatePage(ctx, e.owner, projSpace, NewPageInput{Title: "Spec"}))(t)
		sharedPg := must(e.CreatePage(ctx, e.owner, sharedSpace, NewPageInput{Title: "Handbook"}))(t)
		rel := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("1.0")}))(t)
		tpl := must(e.SaveIssueTemplate(ctx, e.owner, is.ID, "Bug report"))(t)
		bot := e.agent(e.owner, "Helper")
		otherHuman := must(e.AddUser(ctx, "Nora", "nora@example.com", password, false))(t)
		e.sql(`INSERT INTO workspace_members (workspace_id, user_id, role, joined_at) VALUES (?, ?, 'member', 1)`, e.ws.ID, otherHuman.ID)
		nora := must(e.login("nora@example.com", password, ""))(t)
		standaloneQ := must(e.AskProjectQuestion(ctx, bot, e.p.ID, QuestionInput{Body: "Check?", ToUserID: otherHuman.ID}))(t)

		// Same issue via different spellings yields one code and stores /i/<id>.
		first := must(e.CreateShortLink(ctx, e.owner, "/w/"+e.ws.Slug+"/issue/"+is.Key))(t)
		if !shortCodeRe.MatchString(first.Code) || first.URL != "http://kura.test/s/"+first.Code {
			t.Fatalf("unexpected short link %+v", first)
		}
		for _, raw := range []string{
			"/i/" + is.ID,
			"/i/" + is.Key,
			"/w/" + e.ws.Slug + "/issue/" + is.Key + "/",
			"/w/" + e.ws.Slug + "/issue/" + is.Key + "#heading",
			"/w/" + e.ws.Slug + "/issue/" + is.Key + "?unknown=secret",
			"/w/" + e.ws.Slug + "/issue/" + is.ID,
		} {
			got := must(e.CreateShortLink(ctx, viewer, raw))(t)
			if got != first {
				t.Errorf("%q -> %+v, want %+v", raw, got, first)
			}
		}
		if stored := e.oneText(`SELECT path FROM short_links WHERE code = ?`, first.Code); stored != "/i/"+is.ID {
			t.Errorf("stored issue path = %q, want /i/%s", stored, is.ID)
		}

		// Two callers racing for the same page get the same single row and code.
		var wg sync.WaitGroup
		results := make([]ShortLink, 8)
		errs := make([]error, 8)
		start := make(chan struct{})
		for i := range results {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-start
				results[idx], errs[idx] = e.CreateShortLink(ctx, e.owner, "/p/"+pg.ID)
			}(i)
		}
		close(start)
		wg.Wait()
		for i := range results {
			if errs[i] != nil {
				t.Fatalf("race[%d] failed: %v", i, errs[i])
			}
			if results[i] != results[0] {
				t.Errorf("race[%d] = %+v, want %+v", i, results[i], results[0])
			}
		}
		pageLink := results[0]
		if n := e.count(`SELECT COUNT(*) FROM short_links WHERE path = ?`, "/p/"+pg.ID); n != 1 {
			t.Errorf("page short link rows = %d, want 1", n)
		}
		for _, raw := range []string{
			"/w/" + e.ws.Slug + "/p/" + e.p.Key + "/wiki/" + pg.ID,
			"/w/" + e.ws.Slug + "/p/" + strings.ToLower(e.p.Key) + "/wiki/" + pg.ID + "/",
			"/w/" + e.ws.Slug + "/p/" + e.p.Key + "/wiki/" + pg.ID + "#section",
			"/p/" + pg.ID + "?token=dropme",
		} {
			got := must(e.CreateShortLink(ctx, e.owner, raw))(t)
			if got != pageLink {
				t.Errorf("%q -> %+v, want %+v", raw, got, pageLink)
			}
		}

		// Equivalent query spellings on views, conversations, and new-issue template links.
		b1 := must(e.CreateShortLink(ctx, e.owner, "/w/"+e.ws.Slug+"/p/"+e.p.Key+"/board?issue="+is.ID+"&filters=priority%3Dhigh&token=secret"))(t)
		b2 := must(e.CreateShortLink(ctx, e.owner, "/w/"+e.ws.Slug+"/p/"+strings.ToLower(e.p.Key)+"/board/?filters=priority%3Dhigh&issue="+is.Key+"&empty="))(t)
		if b1 != b2 {
			t.Errorf("board spellings differ: %+v vs %+v", b1, b2)
		}
		if stored := e.oneText(`SELECT path FROM short_links WHERE code = ?`, b1.Code); strings.Contains(stored, "secret") || strings.Contains(stored, "empty") {
			t.Errorf("unknown or empty query stored: %q", stored)
		}
		for _, view := range []string{"list", "backlog", "calendar", "timeline", "sprints", "releases", "reports", "wiki"} {
			got := must(e.CreateShortLink(ctx, e.owner, "/w/"+e.ws.Slug+"/p/"+e.p.Key+"/"+view+"?unknown=1"))(t)
			if stored := e.oneText(`SELECT path FROM short_links WHERE code = ?`, got.Code); strings.Contains(stored, "unknown") {
				t.Errorf("%s stored unknown query: %q", view, stored)
			}
		}
		c1 := must(e.CreateShortLink(ctx, nora, "/w/"+e.ws.Slug+"/conversations?tab=you&id="+standaloneQ.ID+"&secret=1"))(t)
		c2 := must(e.CreateShortLink(ctx, e.owner, "/w/"+e.ws.Slug+"/conversations?id="+standaloneQ.ID))(t)
		if c1 != c2 {
			t.Errorf("conversation spellings differ: %+v vs %+v", c1, c2)
		}
		// Outsider who is not a party or admin cannot shorten the standalone question.
		if _, err := e.CreateShortLink(ctx, viewer, "/w/"+e.ws.Slug+"/conversations?id="+standaloneQ.ID); StatusOfCode(err) != "not_found" {
			t.Errorf("viewer on standalone question: got %v, want not_found", err)
		}
		if _, err := e.CreateShortLink(ctx, viewer, "/w/"+e.ws.Slug+"/conversations?tab=all"); StatusOfCode(err) != "not_found" {
			t.Errorf("viewer on tab=all: got %v, want not_found", err)
		}
		relLink := must(e.CreateShortLink(ctx, e.owner, "/w/"+e.ws.Slug+"/p/"+e.p.Key+"/releases/"+rel.ID))(t)
		if stored := e.oneText(`SELECT path FROM short_links WHERE code = ?`, relLink.Code); stored != "/w/"+e.ws.Slug+"/p/"+e.p.Key+"/releases/"+rel.ID {
			t.Errorf("release path = %q", stored)
		}
		n1 := must(e.CreateShortLink(ctx, e.owner, "/w/"+e.ws.Slug+"/new?template="+tpl.ID+"&project="+e.p.Key+"&title=drop"))(t)
		n2 := must(e.CreateShortLink(ctx, e.owner, "/w/"+e.ws.Slug+"/new?project="+e.p.ID+"&template="+url.QueryEscape(tpl.Name)))(t)
		if n1 != n2 {
			t.Errorf("new-issue spellings differ: %+v vs %+v", n1, n2)
		}
		if stored := e.oneText(`SELECT path FROM short_links WHERE code = ?`, n1.Code); strings.Contains(stored, "title") {
			t.Errorf("new-issue stored title: %q", stored)
		}

		// Refused addresses.
		for _, bad := range []string{
			"",
			"//evil.example/i/" + is.ID,
			"https://evil.example/i/" + is.ID,
			"http://kura.test/i/" + is.ID,
			"/w/" + e.ws.Slug + "\\issue\\" + is.Key,
			"/w/" + e.ws.Slug + "/wiki/abc%2fdef",
			"/w/" + e.ws.Slug + "/wiki/abc%2Fdef",
			"/w/" + e.ws.Slug + "/wiki/abc%2edef",
			"/w/" + e.ws.Slug + "/wiki/abc%5cdef",
			"/w/" + e.ws.Slug + "/../api/v1/me",
			"/w/" + e.ws.Slug + "/./wiki/" + pg.ID,
			"/w/" + e.ws.Slug + "/wiki/" + pg.ID + "\n",
			"/w/" + e.ws.Slug + "/wiki/" + pg.ID + "\x00",
			"/api/v1/me",
			"/settings/profile",
			"/invite/token",
			"/reset-password?token=abc",
			"/verify-email?token=abc",
			"/oauth/authorize",
			"/setup",
			"/sign-in",
			"/register",
			"/forgot-password",
			"/public/" + e.p.ID,
			"/s/" + first.Code,
			"/w/" + e.ws.Slug + "/new?template=" + tpl.ID,
			"/w/" + e.ws.Slug + "/conversations?tab=bogus",
			"/w/" + e.ws.Slug + "/p/" + e.p.Key + "/unknown",
			"/" + strings.Repeat("a", maxShortLinkPath),
		} {
			if _, err := e.CreateShortLink(ctx, e.owner, bad); StatusOfCode(err) != "invalid" {
				t.Errorf("bad path %q: got %v, want invalid", bad, err)
			}
		}

		// Access checks.
		if _, err := e.CreateShortLink(ctx, Actor{}, "/i/"+is.ID); StatusOfCode(err) != "unauthenticated" {
			t.Errorf("signed out: got %v, want unauthenticated", err)
		}
		if _, err := e.CreateShortLink(ctx, outsider, "/i/"+is.ID); StatusOfCode(err) != "not_found" {
			t.Errorf("outsider: got %v, want not_found", err)
		}
		if _, err := e.CreateShortLink(ctx, viewer, "/i/"+secIssue.ID); StatusOfCode(err) != "not_found" {
			t.Errorf("viewer on private issue: got %v, want not_found", err)
		}
		if _, err := e.CreateShortLink(ctx, readKey, "/i/"+is.ID); StatusOfCode(err) != "forbidden" {
			t.Errorf("read-only key: got %v, want forbidden", err)
		}
		if _, err := e.CreateShortLink(ctx, viewerReadKey, "/i/"+secIssue.ID); StatusOfCode(err) != "forbidden" {
			t.Errorf("viewer read-only key on private issue: got %v, want forbidden", err)
		}
		if _, err := e.CreateShortLink(ctx, viewerWriteKey, "/i/"+secIssue.ID); StatusOfCode(err) != "not_found" {
			t.Errorf("viewer write key on private issue: got %v, want not_found", err)
		}

		// Key rename, move, and workspace slug change keep issue and page short links working.
		other := e.project("Other", "OTHER")
		moved := must(e.TransferIssue(ctx, e.owner, is.ID, TransferInput{ProjectID: other.ID}))(t)
		must(e.UpdateProject(ctx, e.owner, other.ID, ProjectInput{Key: ptr("STAR")}))(t)
		must(e.UpdateWorkspace(ctx, e.owner, e.ws.ID, WorkspaceInput{Slug: ptr("renamed-ws")}))(t)
		wantIssueTarget := "/w/renamed-ws/issue/STAR-" + strings.TrimPrefix(moved.Key, "OTHER-")
		if target, ok, err := e.ResolveShortLink(ctx, e.owner, first.Code); err != nil || !ok || target != wantIssueTarget {
			t.Errorf("moved issue resolve = (%q, %v, %v), want %q", target, ok, err, wantIssueTarget)
		}
		if again := must(e.CreateShortLink(ctx, e.owner, "/w/renamed-ws/issue/"+is.Key))(t); again != first {
			t.Errorf("old key after move = %+v, want %+v", again, first)
		}

		sharedLink := must(e.CreateShortLink(ctx, e.owner, "/p/"+sharedPg.ID))(t)
		if target, ok, err := e.ResolveShortLink(ctx, e.owner, sharedLink.Code); err != nil || !ok || target != "/w/renamed-ws/wiki/"+sharedPg.ID {
			t.Errorf("shared page resolve = (%q, %v, %v)", target, ok, err)
		}
		must(e.MovePage(ctx, e.owner, sharedPg.ID, MovePageInput{SpaceID: &projSpace}))(t)
		if target, ok, err := e.ResolveShortLink(ctx, e.owner, sharedLink.Code); err != nil || !ok || target != "/w/renamed-ws/p/"+e.p.Key+"/wiki/"+sharedPg.ID {
			t.Errorf("moved page resolve = (%q, %v, %v)", target, ok, err)
		}

		// Deleted targets fall back to the stored /i/<id> or /p/<id> path.
		e.ok(e.DeleteIssue(ctx, e.owner, is.ID, false))
		if target, ok, err := e.ResolveShortLink(ctx, e.owner, first.Code); err != nil || !ok || target != "/i/"+is.ID {
			t.Errorf("trashed issue resolve = (%q, %v, %v), want /i/%s", target, ok, err, is.ID)
		}
		e.ok(e.DeletePage(ctx, e.owner, sharedPg.ID, false))
		if target, ok, err := e.ResolveShortLink(ctx, e.owner, sharedLink.Code); err != nil || !ok || target != "/p/"+sharedPg.ID {
			t.Errorf("trashed page resolve = (%q, %v, %v), want /p/%s", target, ok, err, sharedPg.ID)
		}

		// Deleting the creator keeps the link with created_by = NULL.
		creator := must(e.AddUser(ctx, "Carl", "carl@example.com", password, false))(t)
		e.sql(`INSERT INTO workspace_members (workspace_id, user_id, role, joined_at) VALUES (?, ?, 'member', 1)`, e.ws.ID, creator.ID)
		carl := must(e.login("carl@example.com", password, ""))(t)
		carlLink := must(e.CreateShortLink(ctx, carl, "/w/renamed-ws/p/"+e.p.Key+"/board?filters=priority%3Dlow"))(t)
		e.ok(e.DeleteMe(ctx, carl, password))
		if n := e.count(`SELECT COUNT(*) FROM short_links WHERE code = ? AND created_by IS NULL`, carlLink.Code); n != 1 {
			t.Errorf("short link after creator delete count = %d, want 1", n)
		}

		// Corrupt rows never redirect to unsafe paths.
		for i, unsafe := range []string{"https://evil.example", "//evil.example", "/api/v1/me", "/settings/security", "/w/a/p/B/board#frag"} {
			code := fmt.Sprintf("Bad%04d", i)
			e.sql(`INSERT INTO short_links (code, path, created_by, created_at) VALUES (?, ?, NULL, ?)`, code, unsafe, now.UnixMilli())
			if target, ok, err := e.ResolveShortLink(ctx, e.owner, code); err != nil || ok || target != "" {
				t.Errorf("unsafe row %q resolved to (%q, %v, %v)", unsafe, target, ok, err)
			}
		}

		// Hourly rate limit: existing links do not consume it.
		e.shortLinks = newLimiter(time.Hour)
		existingPath := "/w/renamed-ws/p/" + e.p.Key + "/board?filters=priority%3Dlow"
		for i := range maxShortLinksPerHour {
			p := fmt.Sprintf("/w/renamed-ws/p/%s/board?filters=priority%%3Dhigh%%20%d", e.p.Key, i)
			must(e.CreateShortLink(ctx, e.owner, p))(t)
		}
		if again := must(e.CreateShortLink(ctx, e.owner, existingPath))(t); again != carlLink {
			t.Errorf("existing link at limit = %+v, want %+v", again, carlLink)
		}
		overPath := fmt.Sprintf("/w/renamed-ws/p/%s/board?filters=priority%%3Dhigh%%20over", e.p.Key)
		if _, err := e.CreateShortLink(ctx, e.owner, overPath); StatusOfCode(err) != "rate_limited" {
			t.Errorf("over limit: got %v, want rate_limited", err)
		}
		now = now.Add(time.Hour)
		must(e.CreateShortLink(ctx, e.owner, overPath))(t)
	})
}

// A short link is passed on, so to somebody without an account it says no more
// than the screen they can open anyway.
func TestShortLinkForSomebodyWithoutAccount(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		space, shared := e.space(e.p.ID), e.sharedSpace()
		is := e.issue("Plan", IssueInput{})
		page := e.newPage(space, "Guide", NewPageInput{})
		welcome := e.newPage(shared, "Welcome", NewPageInput{})
		release := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("v1.0.0"), State: ptr("released")}))(t)

		base := "/w/" + e.ws.Slug
		project := base + "/p/" + e.p.Key
		link := func(path string) string {
			t.Helper()
			return must(e.CreateShortLink(ctx, e.owner, path))(t).Code
		}
		issue, guide, wide := link("/i/"+is.ID), link("/p/"+page), link("/p/"+welcome)
		links := map[string]string{
			"board":          link(project + "/board"),
			"board with one": link(project + "/board?issue=" + is.Key),
			"wiki":           link(project + "/wiki"),
			"shared wiki":    link(base + "/wiki"),
			"releases":       link(project + "/releases"),
			"release":        link(project + "/releases/" + release.ID),
			"conversations":  link(base + "/conversations"),
			"new issue":      link(base + "/new"),
		}
		leads := func(code string) string {
			t.Helper()
			target, ok, err := e.ResolveShortLink(ctx, Actor{}, code)
			if err != nil || !ok {
				t.Fatalf("resolve: %v, %v", ok, err)
			}
			return target
		}
		back := func(code string) string { return "/sign-in?redirect=%2Fs%2F" + code }

		// Nothing is public: an ID, or the way to the sign-in and back.
		if got := leads(issue); got != "/i/"+is.ID {
			t.Errorf("issue: %q", got)
		}
		if got := leads(guide); got != "/p/"+page {
			t.Errorf("page: %q", got)
		}
		for name, code := range links {
			if got := leads(code); got != back(code) {
				t.Errorf("%s: %q", name, got)
			}
		}

		// What is public is reached without an account.
		e.switchPage(page, true, false)
		if got := leads(guide); got != "/public/spaces/"+space+"/pages/"+page {
			t.Errorf("public page: %q", got)
		}
		if got := leads(links["wiki"]); got != "/public/spaces/"+space {
			t.Errorf("wiki with a public page: %q", got)
		}
		must(e.UpdateSpace(ctx, e.owner, shared, SpaceInput{PublicWiki: ptr(true)}))(t)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{Visibility: ptr("public"), PublicReleaseNotes: ptr(true)}))(t)
		public := "/public/" + e.p.ID
		for name, want := range map[string]string{
			"board":          public,
			"board with one": public + "?issue=" + is.Key,
			"shared wiki":    "/public/spaces/" + shared,
			"releases":       public + "/releases",
			"release":        public + "/releases/" + release.ID,
			"conversations":  back(links["conversations"]),
			"new issue":      back(links["new issue"]),
		} {
			if got := leads(links[name]); got != want {
				t.Errorf("%s: %q, want %q", name, got, want)
			}
		}
		if got := leads(issue); got != public+"?issue="+is.Key {
			t.Errorf("issue of a public project: %q", got)
		}
		if got := leads(wide); got != "/public/spaces/"+shared+"/pages/"+welcome {
			t.Errorf("page of a public wiki: %q", got)
		}
	})
}

// A session is no right to read: who may not read the target of a short link
// learns none of its names from it.
func TestShortLinkForSomebodyWhoMayNotReadIt(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		space, shared := e.space(e.p.ID), e.sharedSpace()
		is := e.issue("Plan", IssueInput{})
		page := e.newPage(space, "Guide", NewPageInput{})
		welcome := e.newPage(shared, "Welcome", NewPageInput{})
		release := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("v1.0.0"), State: ptr("released")}))(t)

		base := "/w/" + e.ws.Slug
		project := base + "/p/" + e.p.Key
		link := func(path string) string {
			t.Helper()
			return must(e.CreateShortLink(ctx, e.owner, path))(t).Code
		}
		issue, guide, wide := link("/i/"+is.ID), link("/p/"+page), link("/p/"+welcome)
		ofProject := map[string]string{
			"board":          link(project + "/board"),
			"board with one": link(project + "/board?issue=" + is.Key),
			"wiki":           link(project + "/wiki"),
			"releases":       link(project + "/releases"),
			"release":        link(project + "/releases/" + release.ID),
		}
		ofWorkspace := map[string]string{
			"shared wiki":   link(base + "/wiki"),
			"conversations": link(base + "/conversations"),
			"new issue":     link(base + "/new"),
		}

		member := e.join("Mia", "member")
		removed := e.join("Rob", "member", e.p.ID)
		foreigner := e.person("Fay")
		must(e.CreateWorkspace(ctx, foreigner, WorkspaceInput{Name: ptr("Elsewhere")}))(t)

		leads := func(a Actor, code string) string {
			t.Helper()
			target, ok, err := e.ResolveShortLink(ctx, a, code)
			if err != nil || ok != (target != "") {
				t.Fatalf("resolve: %q, %v, %v", target, ok, err)
			}
			return target
		}
		ids := map[string]string{issue: "/i/" + is.ID, guide: "/p/" + page, wide: "/p/" + welcome}
		reads := func(who string, a Actor, codes map[string]string, may bool) {
			t.Helper()
			for name, code := range codes {
				if got := leads(a, code); (got != "") != may {
					t.Errorf("%s, %s: %q", who, name, got)
				}
			}
		}
		namesNothing := func(who string, a Actor, codes ...string) {
			t.Helper()
			for _, code := range codes {
				if got := leads(a, code); got != ids[code] {
					t.Errorf("%s: %q, want %q", who, got, ids[code])
				}
			}
		}

		for who, a := range map[string]Actor{"member": member, "removed later": removed} {
			reads(who, a, ofProject, true)
			if got := leads(a, issue); got != base+"/issue/"+is.Key {
				t.Errorf("%s, issue: %q", who, got)
			}
			if got := leads(a, guide); got != project+"/wiki/"+page {
				t.Errorf("%s, page: %q", who, got)
			}
		}
		reads("member", member, ofWorkspace, true)

		e.ok(e.RemoveProjectMember(ctx, e.owner, e.p.ID, removed.UserID))
		reads("out of the project", removed, ofProject, false)
		namesNothing("out of the project", removed, issue, guide)
		e.ok(e.RemoveMember(ctx, e.owner, e.ws.ID, removed.UserID))
		for who, a := range map[string]Actor{"removed member": removed, "member of another workspace": foreigner} {
			reads(who, a, ofProject, false)
			reads(who, a, ofWorkspace, false)
			namesNothing(who, a, issue, guide, wide)
		}

		// What everybody reads, they read too.
		e.switchPage(page, true, false)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{Visibility: ptr("public")}))(t)
		if got := leads(foreigner, guide); got != "/public/spaces/"+space+"/pages/"+page {
			t.Errorf("public page: %q", got)
		}
		if got := leads(foreigner, ofProject["board"]); got != "/public/"+e.p.ID {
			t.Errorf("public project: %q", got)
		}
	})
}

// The screen decides where a short link leads. What one of its parameters named
// and is gone or closed is left out, and an issue is only found under its own key.
func TestShortLinkOfAScreenWithAParameterThatNoLongerResolves(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		base := "/w/" + e.ws.Slug
		project := base + "/p/" + e.p.Key
		link := func(path string) string {
			t.Helper()
			return must(e.CreateShortLink(ctx, e.owner, path))(t).Code
		}
		leads := func(who string, a Actor, code, want string) {
			t.Helper()
			target, ok, err := e.ResolveShortLink(ctx, a, code)
			if err != nil || !ok || target != want {
				t.Errorf("%s: %q, %v, %v, want %q", who, target, ok, err, want)
			}
		}

		first := e.issue("First", IssueInput{})
		gone := e.issue("Gone", IssueInput{})
		closed := e.project("Closed", "HID")
		secret := must(e.CreateIssue(ctx, e.owner, closed.ID, IssueInput{Title: ptr("Secret")}))(t)
		template := must(e.SaveIssueTemplate(ctx, e.owner, first.ID, "Bug"))(t)

		member := e.join("Mia", "member", e.p.ID)
		leaver := e.join("Lee", "member")
		withLeaver := link(base + "/conversations?with=" + leaver.UserID)
		all := link(base + "/conversations?tab=all")
		withSecret := link(project + "/board?issue=" + secret.Key)
		withGone := link(project + "/list?issue=" + gone.Key)
		form := link(base + "/new?project=" + e.p.Key + "&template=" + template.ID)

		e.ok(e.RemoveMember(ctx, e.owner, e.ws.ID, leaver.UserID))
		e.ok(e.DeleteIssue(ctx, e.owner, gone.ID, false))
		e.ok(e.DeleteIssue(ctx, e.owner, gone.ID, true))
		e.ok(e.DeleteIssueTemplate(ctx, e.owner, template.ID))

		leads("a person who left", e.owner, withLeaver, base+"/conversations")
		leads("a tab of admins", member, all, base+"/conversations")
		leads("an issue of a closed project", member, withSecret, project+"/board")
		leads("an issue that is gone", member, withGone, project+"/list")
		leads("a template that is gone", member, form, base+"/new?project="+e.p.Key)

		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{Visibility: ptr("public")}))(t)
		foreigner := e.person("Fay")
		public := "/public/" + e.p.ID
		for who, a := range map[string]Actor{"visitor": {}, "foreigner": foreigner} {
			// HID-1 is not the first issue of this project.
			leads(who+", issue of another project", a, withSecret, public)
			leads(who+", issue that is gone", a, withGone, public)
		}

		// An earlier key of the project still names its issues.
		old := link(project + "/board?issue=" + first.Key)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{Key: ptr("STAR")}))(t)
		leads("earlier key", Actor{}, old, public+"?issue=STAR-1")
	})
}

func TestShortLinkWithoutAccountIsLimitedLikeThePublicScreens(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		is := e.issue("Plan", IssueInput{})
		code := must(e.CreateShortLink(ctx, e.owner, "/i/"+is.ID))(t).Code
		visitor := Actor{IP: "192.0.2.7"}
		for range maxPublicReadsPerMinute {
			if _, ok, err := e.ResolveShortLink(ctx, visitor, code); err != nil || !ok {
				t.Fatalf("resolve: %v, %v", ok, err)
			}
		}
		_, _, err := e.ResolveShortLink(ctx, visitor, code)
		e.refused(err, "rate_limited")
		for who, a := range map[string]Actor{"another address": {IP: "192.0.2.8"}, "with a session": e.owner} {
			if _, ok, err := e.ResolveShortLink(ctx, a, code); err != nil || !ok {
				t.Errorf("%s: %v, %v", who, ok, err)
			}
		}
	})
}
