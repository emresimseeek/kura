package service

import (
	"fmt"
	"testing"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/github/githubtest"
	"github.com/emresimseeek/kura/internal/store"
)

func TestIssueURLKey(t *testing.T) {
	sameGroups := [][]string{
		{
			"https://github.com/Nova-Works/rocket/pull/12",
			"https://www.github.com/nova-works/rocket/pull/12/",
			"https://github.com/nova-works/rocket/pull/12/files?w=1#diff-abc",
			"https://github.com/nova-works/rocket/pull/12/commits/0123456789abcdef",
			"http://www.github.com:80/nova-works/rocket/pull/012",
			"https://github.com:443/nova-works/rocket/pull/12",
		},
		{
			"https://github.com/Nova-Works/rocket/commit/0123456789ABCDEF",
			"https://www.github.com/nova-works/rocket/commit/0123456789abcdef/",
		},
		{
			"https://code.example.com/pull/7",
			"https://www.code.example.com/pull/7/",
			"https://code.example.com/pull/7/files?w=1#x",
			"http://code.example.com:80/pull/07",
			"https://code.example.com:443/pull/7/commits/abc1234",
		},
		{
			"https://gitlab.example.com/org/repo/-/merge_requests/9",
			"https://www.gitlab.example.com/org/repo/-/merge_requests/9/diffs",
		},
		{
			"https://example.com/docs/page",
			"https://www.example.com/docs/page/",
			"http://EXAMPLE.COM:80/docs/page",
		},
	}
	for i, group := range sameGroups {
		want := issueURLKey(group[0])
		for _, raw := range group[1:] {
			if got := issueURLKey(raw); got != want {
				t.Errorf("group %d: %q -> %q, want %q (%q)", i, raw, got, want, group[0])
			}
		}
	}

	if !sameIssueURL("https://code.example.com/pull/7?a=1", "https://code.example.com/pull/7") {
		t.Error("PR query should match")
	}
	distinct := []string{
		"https://github.com/nova-works/rocket/pull/12",
		"https://github.com/nova-works/rocket/pull/13",
		"https://github.com/nova-works/other/pull/12",
		"https://github.com/nova-works/rocket/issues/12",
		"https://user@github.com/nova-works/rocket/pull/12",
		"https://code.example.com/pull/7",
		"https://example.com/docs/page?a=1",
		"https://example.com/docs/page?a=2",
		"https://example.com/docs/page#one",
		"https://example.com/docs/page#two",
		"https://example.com/docs/Page",
		"https://code.example.com:8443/pull/7",
		"https://example.com/pull/0",
		"https://example.com/pull/0/files",
		"https://example.com/a%2Fb/pull/7",
		"https://example.com/a/b/pull/7",
	}
	seen := map[string]string{}
	for _, raw := range distinct {
		k := issueURLKey(raw)
		if prev, ok := seen[k]; ok {
			t.Errorf("%q and %q collided on key %q", prev, raw, k)
		}
		seen[k] = raw
	}
}

func TestAddIssueURLUpdatesExistingInsteadOfDoubling(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		bot := e.agent(e.owner, "Bot")
		is := e.issue("Dedup", IssueInput{})

		// Non-GitHub pull request: different spellings update the same row, keeping
		// title when omitted and state when omitted, and upgrading kind/state when given.
		first := must(e.AddIssueURL(ctx, bot, is.ID, IssueURLInput{
			URL:   "https://code.example.com/pull/42",
			Title: "Initial PR",
			Kind:  "pull_request",
			State: ptr("merged"),
		}))(t)
		again := must(e.AddIssueURL(ctx, bot, is.ID, IssueURLInput{
			URL: "https://www.code.example.com/pull/42/files/",
		}))(t)
		if again.ID != first.ID || again.Title != "Initial PR" || again.Kind != "pull_request" || deref(again.State) != "merged" {
			t.Fatalf("empty re-add changed row: %+v (want %+v)", again, first)
		}
		retitled := must(e.AddIssueURL(ctx, e.owner, is.ID, IssueURLInput{
			URL:   "https://code.example.com/pull/42/",
			Title: "Updated PR",
		}))(t)
		if retitled.ID != first.ID || retitled.Title != "Updated PR" || deref(retitled.State) != "merged" || retitled.ByKey {
			t.Fatalf("retitle failed: %+v", retitled)
		}
		if got := must(e.IssueURLs(ctx, e.owner, is.ID))(t); len(got) != 1 {
			t.Fatalf("got %d rows, want 1: %+v", len(got), got)
		}

		// Connected repository: repeated adds before the PR is read stay one row;
		// once GitHub reads it, the existing row is linked and updated in place.
		fake, app, repo := newLife()
		r := e.follow(fake, app, repo, fake.Now(), "off").moving()
		ghIssue := e.issue("Connected", IssueInput{})
		n := repo.Open(githubtest.Pull{Title: "GitHub title", Branch: "dedup"})
		web := github.RepoURL(repo.Name())

		p1 := must(e.AddIssueURL(ctx, e.owner, ghIssue.ID, IssueURLInput{
			URL:   fmt.Sprintf("https://github.com:443/%s/pull/%d", repo.Name(), n),
			Title: "First note",
			Kind:  "pull_request",
		}))(t)
		p2 := must(e.AddIssueURL(ctx, e.owner, ghIssue.ID, IssueURLInput{
			URL: fmt.Sprintf("https://www.github.com/%s/pull/%d/files/", repo.Name(), n),
		}))(t)
		if p2.ID != p1.ID || p2.Title != "First note" {
			t.Fatalf("pre-sync duplicate: p1=%+v p2=%+v", p1, p2)
		}
		r.look()
		d := r.load(ghIssue.ID)
		if len(d.URLs) != 1 || d.URLs[0].ID != p1.ID || d.URLs[0].Title != "GitHub title" || len(d.Code) != 1 {
			t.Fatalf("after sync: urls=%+v code=%+v", d.URLs, d.Code)
		}
		// Adding an existing connected PR with an explicit title updates and returns it.
		p3 := must(e.AddIssueURL(ctx, e.owner, ghIssue.ID, IssueURLInput{
			URL:   web + fmt.Sprintf("/pull/%d/files", n),
			Title: "Edited note",
		}))(t)
		if p3.ID != p1.ID || p3.Title != "Edited note" || len(r.load(ghIssue.ID).URLs) != 1 {
			t.Fatalf("connected retitle: %+v", p3)
		}
		// On the next GitHub sync, GitHub still has the last word (matches UpdateIssueURL).
		r.look()
		if got := r.load(ghIssue.ID).URLs[0]; got.Title != "GitHub title" {
			t.Fatalf("expected GitHub sync to restore title, got %+v", got)
		}
	})
}

func TestDedupeIssueURLsAndShowURLCollapseExistingDuplicates(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		now := store.Now()
		bot := e.agent(e.owner, "Bot")

		// Case 1: unlinked pair — titled open row + untitled merged row (another spelling).
		is1 := e.issue("Unlinked pair", IssueInput{})
		id1a, id1b := store.IDAt(now-1000)+store.NewID()[13:], store.IDAt(now)+store.NewID()[13:]
		e.sql(`INSERT INTO issue_urls (id, issue_id, kind, url, title, state, created_by, by_key, created_at) VALUES (?, ?, 'pull_request', 'https://github.com/org/repo/pull/5', 'Saved title', 'open', ?, TRUE, ?)`,
			id1a, is1.ID, bot.UserID, now-1000)
		e.sql(`INSERT INTO issue_urls (id, issue_id, kind, url, title, state, created_by, by_key, created_at) VALUES (?, ?, 'pull_request', 'https://www.github.com/org/repo/pull/5/files/', '', 'merged', ?, FALSE, ?)`,
			id1b, is1.ID, e.owner.UserID, now)

		// Case 2: unlinked pair — untitled row first, titled row second.
		is2 := e.issue("Title second", IssueInput{})
		id2a, id2b := store.IDAt(now-1000)+store.NewID()[13:], store.IDAt(now)+store.NewID()[13:]
		e.sql(`INSERT INTO issue_urls (id, issue_id, kind, url, title, state, created_by, by_key, created_at) VALUES (?, ?, 'link', 'https://code.example.com/pull/9', '', NULL, ?, TRUE, ?)`,
			id2a, is2.ID, bot.UserID, now-1000)
		e.sql(`INSERT INTO issue_urls (id, issue_id, kind, url, title, state, created_by, by_key, created_at) VALUES (?, ?, 'pull_request', 'https://code.example.com/pull/9/', 'Late title', 'closed', ?, TRUE, ?)`,
			id2b, is2.ID, bot.UserID, now)

		// Case 3: linked row (renamed repo, empty title) + unlinked row (former repo name, titled).
		fake, app, repo := newLife()
		r := e.follow(fake, app, repo, fake.Now(), "off").moving()
		is3 := e.issue("Linked pair", IssueInput{})
		n := repo.Open(githubtest.Pull{Title: "Original PR", Branch: "dup3"})
		r.look()
		repo.Rename("nova-works/shuttle")
		r.look()
		chID := r.change("Original PR")
		id3linked := store.IDAt(now) + store.NewID()[13:]
		id3old := store.IDAt(now-500) + store.NewID()[13:]
		e.sql(`INSERT INTO issue_urls (id, issue_id, kind, url, title, state, change_id, created_by, by_key, created_at) VALUES (?, ?, 'pull_request', ?, '', 'merged', ?, ?, TRUE, ?)`,
			id3linked, is3.ID, fmt.Sprintf("https://github.com/nova-works/shuttle/pull/%d", n), chID, bot.UserID, now)
		e.sql(`INSERT INTO issue_urls (id, issue_id, kind, url, title, state, created_by, by_key, created_at) VALUES (?, ?, 'pull_request', ?, 'Keep me', 'open', ?, FALSE, ?)`,
			id3old, is3.ID, fmt.Sprintf("https://www.github.com/Nova-Works/rocket/pull/%d/files", n), e.owner.UserID, now-500)

		e.ok(e.DedupeIssueURLs(ctx))

		u1 := must(e.IssueURLs(ctx, e.owner, is1.ID))(t)
		if len(u1) != 1 || u1[0].ID != id1a || u1[0].Title != "Saved title" || deref(u1[0].State) != "merged" || u1[0].ByKey {
			t.Fatalf("case 1: %+v", u1)
		}
		u2 := must(e.IssueURLs(ctx, e.owner, is2.ID))(t)
		if len(u2) != 1 || u2[0].ID != id2a || u2[0].Title != "Late title" || u2[0].Kind != "pull_request" || deref(u2[0].State) != "closed" {
			t.Fatalf("case 2: %+v", u2)
		}
		u3 := must(e.IssueURLs(ctx, e.owner, is3.ID))(t)
		if len(u3) != 1 || u3[0].ID != id3linked || u3[0].Title != "Keep me" || deref(u3[0].State) != "merged" || u3[0].ByKey {
			t.Fatalf("case 3: %+v", u3)
		}

		// Also verify showURL / linkChange collapses duplicate unlinked rows on sync.
		is4 := e.issue("Sync collapse", IssueInput{})
		n4 := repo.Open(githubtest.Pull{Title: "Synced PR", Branch: "dup4"})
		id4a, id4b := store.IDAt(now-500)+store.NewID()[13:], store.IDAt(now)+store.NewID()[13:]
		e.sql(`INSERT INTO issue_urls (id, issue_id, kind, url, title, state, created_by, by_key, created_at) VALUES (?, ?, 'pull_request', ?, 'Human added', 'open', ?, FALSE, ?)`,
			id4a, is4.ID, fmt.Sprintf("https://github.com/nova-works/shuttle/pull/%d", n4), e.owner.UserID, now-500)
		e.sql(`INSERT INTO issue_urls (id, issue_id, kind, url, title, state, created_by, by_key, created_at) VALUES (?, ?, 'pull_request', ?, '', 'open', ?, TRUE, ?)`,
			id4b, is4.ID, fmt.Sprintf("https://www.github.com/nova-works/shuttle/pull/%d/files", n4), bot.UserID, now)
		r.look()
		d4 := r.load(is4.ID)
		if len(d4.URLs) != 1 || d4.URLs[0].ID != id4a || d4.URLs[0].Title != "Synced PR" || d4.URLs[0].ByKey {
			t.Fatalf("case 4 (showURL): urls=%+v code=%+v", d4.URLs, d4.Code)
		}
	})
}

func TestIssueURLMergeKeepsAuthorWhenPRTitleDropsKey(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		now := store.Now()
		bot := e.agent(e.owner, "Bot")
		fake, app, repo := newLife()
		r := e.follow(fake, app, repo, fake.Now(), "off").moving()

		type tc struct {
			name       string
			joinBy     string // "dedupe", "look", "add"
			addPerson  bool
			wantByKey  bool
			wantAuthor string
		}
		cases := []tc{
			{name: "dedupe keeps person over key", joinBy: "dedupe", addPerson: true, wantByKey: false, wantAuthor: e.owner.UserID},
			{name: "dedupe keeps agent key", joinBy: "dedupe", addPerson: false, wantByKey: true, wantAuthor: bot.UserID},
			{name: "look keeps person over key", joinBy: "look", addPerson: true, wantByKey: false, wantAuthor: e.owner.UserID},
			{name: "look keeps agent key", joinBy: "look", addPerson: false, wantByKey: true, wantAuthor: bot.UserID},
			{name: "add keeps person over key", joinBy: "add", addPerson: true, wantByKey: false, wantAuthor: e.owner.UserID},
			{name: "add keeps agent key", joinBy: "add", addPerson: false, wantByKey: true, wantAuthor: bot.UserID},
		}
		for i, c := range cases {
			is := e.issue(c.name, IssueInput{})
			n := repo.Open(githubtest.Pull{Title: is.Key + " initial " + c.name, Branch: fmt.Sprintf("auth-%d", i)})
			r.look()
			chID := r.change(is.Key + " initial " + c.name)
			urls := must(e.IssueURLs(ctx, e.owner, is.ID))(t)
			if len(urls) != 1 || urls[0].CreatedBy != nil || urls[0].ByKey || deref(urls[0].ChangeID) != chID {
				t.Fatalf("%s: expected Kura-created linked row, got %+v", c.name, urls)
			}
			linkedID := urls[0].ID

			botURL := fmt.Sprintf("https://www.github.com/%s/pull/%d/files", repo.Name(), n)
			personURL := fmt.Sprintf("https://github.com:443/%s/pull/%d/", repo.Name(), n)
			switch c.joinBy {
			case "dedupe", "look":
				// Insert bot row earlier than person row so preference does not rely on order.
				idBot := store.IDAt(now-500) + store.NewID()[13:]
				e.sql(`INSERT INTO issue_urls (id, issue_id, kind, url, title, state, created_by, by_key, created_at) VALUES (?, ?, 'pull_request', ?, '', 'open', ?, TRUE, ?)`,
					idBot, is.ID, botURL, bot.UserID, now-500)
				if c.addPerson {
					idPerson := store.IDAt(now) + store.NewID()[13:]
					e.sql(`INSERT INTO issue_urls (id, issue_id, kind, url, title, state, created_by, by_key, created_at) VALUES (?, ?, 'pull_request', ?, '', 'open', ?, FALSE, ?)`,
						idPerson, is.ID, personURL, e.owner.UserID, now)
				}
				if c.joinBy == "dedupe" {
					e.ok(e.DedupeIssueURLs(ctx))
				} else {
					repo.EditPull(n, is.Key+" still named "+c.name, "", false)
					r.look()
				}
			case "add":
				must(e.AddIssueURL(ctx, bot, is.ID, IssueURLInput{URL: botURL}))(t)
				if c.addPerson {
					must(e.AddIssueURL(ctx, e.owner, is.ID, IssueURLInput{URL: personURL}))(t)
				}
			}

			got := must(e.IssueURLs(ctx, e.owner, is.ID))(t)
			if len(got) != 1 || got[0].ID != linkedID || deref(got[0].CreatedBy) != c.wantAuthor || got[0].ByKey != c.wantByKey {
				t.Fatalf("%s: after join got %+v (want id=%s created_by=%s by_key=%v)", c.name, got, linkedID, c.wantAuthor, c.wantByKey)
			}

			// Dropping the issue key from the PR title must keep the link and entry.
			repo.EditPull(n, "renamed without key "+c.name, "", false)
			r.look()
			d := r.load(is.ID)
			if len(d.URLs) != 1 || d.URLs[0].ID != linkedID || deref(d.URLs[0].CreatedBy) != c.wantAuthor || d.URLs[0].ByKey != c.wantByKey {
				t.Fatalf("%s: after title drop urls=%+v", c.name, d.URLs)
			}
			link, err := loadLink(ctx, e.DB.Q(), chID, is.ID)
			if err != nil || link == nil || link.FoundIn != "address" || link.ByKey != c.wantByKey {
				t.Fatalf("%s: after title drop link=%+v err=%v (want found_in=address by_key=%v)", c.name, link, err, c.wantByKey)
			}
		}
	})
}

func TestLinkAddressKeepsCommitRowAndCollapsesDuplicatePRs(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		fake, app, repo := newLife()
		r := e.follow(fake, app, repo, fake.Now(), "off").moving()

		// PR already has duplicate unlinked spellings plus a commit URL pointing into that PR:
		// the PR spellings collapse into one linked row, and the commit row stays intact.
		is := e.issue("Commit in PR", IssueInput{})
		n := repo.Open(githubtest.Pull{Title: "PR with commit", Branch: "cpr"})
		repo.Merge(n, "merge")
		sha := repo.BranchHead("main")
		now := store.Now()
		idPR := store.IDAt(now-1000) + store.NewID()[13:]
		idPRDup := store.IDAt(now-500) + store.NewID()[13:]
		idCommit := store.IDAt(now) + store.NewID()[13:]
		commitURL := fmt.Sprintf("https://github.com/%s/commit/%s", repo.Name(), sha[:10])
		e.sql(`INSERT INTO issue_urls (id, issue_id, kind, url, title, state, created_by, by_key, created_at) VALUES (?, ?, 'pull_request', ?, 'PR note', 'open', ?, FALSE, ?)`,
			idPR, is.ID, fmt.Sprintf("https://github.com/%s/pull/%d", repo.Name(), n), e.owner.UserID, now-1000)
		e.sql(`INSERT INTO issue_urls (id, issue_id, kind, url, title, state, created_by, by_key, created_at) VALUES (?, ?, 'pull_request', ?, 'Dup PR note', 'open', ?, TRUE, ?)`,
			idPRDup, is.ID, fmt.Sprintf("https://www.github.com/%s/pull/%d/files/", repo.Name(), n), e.owner.UserID, now-500)
		e.sql(`INSERT INTO issue_urls (id, issue_id, kind, url, title, state, created_by, by_key, created_at) VALUES (?, ?, 'link', ?, 'Commit note', NULL, ?, TRUE, ?)`,
			idCommit, is.ID, commitURL, e.owner.UserID, now)
		r.look()
		d := r.load(is.ID)
		if len(d.URLs) != 2 {
			t.Fatalf("expected PR row and commit row, got urls=%+v code=%+v", d.URLs, d.Code)
		}
		var gotPR, gotCommit *IssueURL
		for i := range d.URLs {
			switch d.URLs[i].ID {
			case idPR:
				gotPR = &d.URLs[i]
			case idCommit:
				gotCommit = &d.URLs[i]
			}
		}
		if gotPR == nil || gotPR.Title != "PR with commit" || deref(gotPR.State) != github.Merged || gotPR.ChangeID == nil || gotPR.ByKey {
			t.Fatalf("unexpected PR row: %+v (all=%+v)", gotPR, d.URLs)
		}
		if gotCommit == nil || gotCommit.URL != commitURL || gotCommit.Kind != "link" || gotCommit.Title != "Commit note" || gotCommit.State != nil || gotCommit.ChangeID != nil {
			t.Fatalf("commit row was altered or removed: %+v (all=%+v)", gotCommit, d.URLs)
		}

		// When the PR has no entry yet, a commit URL still becomes the PR entry.
		isOnly := e.issue("Commit only", IssueInput{})
		n2 := repo.Open(githubtest.Pull{Title: "PR via commit", Branch: "cpr2"})
		repo.Merge(n2, "merge")
		sha2 := repo.BranchHead("main")
		idCommitOnly := store.IDAt(now+500) + store.NewID()[13:]
		e.sql(`INSERT INTO issue_urls (id, issue_id, kind, url, title, state, created_by, by_key, created_at) VALUES (?, ?, 'link', ?, 'Commit note', NULL, ?, FALSE, ?)`,
			idCommitOnly, isOnly.ID, fmt.Sprintf("https://github.com/%s/commit/%s", repo.Name(), sha2[:10]), e.owner.UserID, now+500)
		r.look()
		dOnly := r.load(isOnly.ID)
		if len(dOnly.URLs) != 1 || dOnly.URLs[0].ID != idCommitOnly || dOnly.URLs[0].Kind != "pull_request" || dOnly.URLs[0].Title != "PR via commit" || deref(dOnly.URLs[0].State) != github.Merged || dOnly.URLs[0].ChangeID == nil {
			t.Fatalf("expected commit row to become merged PR entry, got urls=%+v code=%+v", dOnly.URLs, dOnly.Code)
		}
	})
}

func TestIssueURLMergeKeepsDeletedPersonVouch(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		now := store.Now()
		bot := e.agent(e.owner, "Bot")
		fake, app, repo := newLife()
		r := e.follow(fake, app, repo, fake.Now(), "off").moving()

		// (a) Unlinked deleted-person row (created_by NULL, by_key FALSE) and an agent-key
		// row, in both orders, across DedupeIssueURLs and AddIssueURL (both before the PR
		// is read by Kura and after it is already known in git_changes).
		type unlinkedCase struct {
			name         string
			deletedFirst bool
			joinBy       string // "dedupe", "add_unread", "add_known"
		}
		unlinkedCases := []unlinkedCase{
			{name: "dedupe deleted first", deletedFirst: true, joinBy: "dedupe"},
			{name: "dedupe key first", deletedFirst: false, joinBy: "dedupe"},
			{name: "add unread PR deleted first", deletedFirst: true, joinBy: "add_unread"},
			{name: "add unread PR key first", deletedFirst: false, joinBy: "add_unread"},
			{name: "add known PR deleted first", deletedFirst: true, joinBy: "add_known"},
			{name: "add known PR key first", deletedFirst: false, joinBy: "add_known"},
		}
		for i, c := range unlinkedCases {
			is := e.issue(c.name, IssueInput{})
			n := repo.Open(githubtest.Pull{Title: "No key " + c.name, Branch: fmt.Sprintf("del-u-%d", i)})
			if c.joinBy == "add_known" {
				r.look()
			}
			firstURL := fmt.Sprintf("https://github.com/%s/pull/%d", repo.Name(), n)
			secondURL := fmt.Sprintf("https://www.github.com/%s/pull/%d/files/", repo.Name(), n)
			idFirst := store.IDAt(now-500) + store.NewID()[13:]
			idSecond := store.IDAt(now) + store.NewID()[13:]
			switch c.joinBy {
			case "dedupe":
				if c.deletedFirst {
					e.sql(`INSERT INTO issue_urls (id, issue_id, kind, url, title, state, created_by, by_key, created_at) VALUES (?, ?, 'pull_request', ?, '', 'open', NULL, FALSE, ?)`, idFirst, is.ID, firstURL, now-500)
					e.sql(`INSERT INTO issue_urls (id, issue_id, kind, url, title, state, created_by, by_key, created_at) VALUES (?, ?, 'pull_request', ?, '', 'open', ?, TRUE, ?)`, idSecond, is.ID, secondURL, bot.UserID, now)
				} else {
					e.sql(`INSERT INTO issue_urls (id, issue_id, kind, url, title, state, created_by, by_key, created_at) VALUES (?, ?, 'pull_request', ?, '', 'open', ?, TRUE, ?)`, idFirst, is.ID, firstURL, bot.UserID, now-500)
					e.sql(`INSERT INTO issue_urls (id, issue_id, kind, url, title, state, created_by, by_key, created_at) VALUES (?, ?, 'pull_request', ?, '', 'open', NULL, FALSE, ?)`, idSecond, is.ID, secondURL, now)
				}
				e.ok(e.DedupeIssueURLs(ctx))
			case "add_unread", "add_known":
				if c.deletedFirst {
					e.sql(`INSERT INTO issue_urls (id, issue_id, kind, url, title, state, created_by, by_key, created_at) VALUES (?, ?, 'pull_request', ?, '', 'open', NULL, FALSE, ?)`, idFirst, is.ID, firstURL, now-500)
					must(e.AddIssueURL(ctx, bot, is.ID, IssueURLInput{URL: secondURL}))(t)
				} else {
					e.sql(`INSERT INTO issue_urls (id, issue_id, kind, url, title, state, created_by, by_key, created_at) VALUES (?, ?, 'pull_request', ?, '', 'open', ?, TRUE, ?)`, idFirst, is.ID, firstURL, bot.UserID, now-500)
					e.sql(`INSERT INTO issue_urls (id, issue_id, kind, url, title, state, created_by, by_key, created_at) VALUES (?, ?, 'pull_request', ?, '', 'open', NULL, FALSE, ?)`, idSecond, is.ID, secondURL, now)
					must(e.AddIssueURL(ctx, bot, is.ID, IssueURLInput{URL: secondURL}))(t)
				}
			}

			got := must(e.IssueURLs(ctx, e.owner, is.ID))(t)
			if len(got) != 1 || got[0].ID != idFirst || got[0].ByKey || got[0].CreatedBy != nil {
				t.Fatalf("%s: after join got %+v (want id=%s created_by=nil by_key=false)", c.name, got, idFirst)
			}
			r.look()
			chID := r.change("No key " + c.name)
			d := r.load(is.ID)
			if len(d.URLs) != 1 || d.URLs[0].ID != idFirst || d.URLs[0].ByKey || d.URLs[0].CreatedBy != nil {
				t.Fatalf("%s: after look urls=%+v", c.name, d.URLs)
			}
			link, err := loadLink(ctx, e.DB.Q(), chID, is.ID)
			if err != nil || link == nil || link.FoundIn != "address" || link.ByKey {
				t.Fatalf("%s: after look link=%+v err=%v (want found_in=address by_key=false)", c.name, link, err)
			}
		}

		// An unlinked deleted-person row may still take over the author of a living person row.
		isPerson := e.issue("Deleted takes living person", IssueInput{})
		idDel := store.IDAt(now-500) + store.NewID()[13:]
		idLiving := store.IDAt(now) + store.NewID()[13:]
		e.sql(`INSERT INTO issue_urls (id, issue_id, kind, url, title, state, created_by, by_key, created_at) VALUES (?, ?, 'pull_request', 'https://code.example.com/pull/55', '', 'open', NULL, FALSE, ?)`, idDel, isPerson.ID, now-500)
		e.sql(`INSERT INTO issue_urls (id, issue_id, kind, url, title, state, created_by, by_key, created_at) VALUES (?, ?, 'pull_request', 'https://www.code.example.com/pull/55/files/', '', 'open', ?, FALSE, ?)`, idLiving, isPerson.ID, e.owner.UserID, now)
		e.ok(e.DedupeIssueURLs(ctx))
		uPerson := must(e.IssueURLs(ctx, e.owner, isPerson.ID))(t)
		if len(uPerson) != 1 || uPerson[0].ID != idDel || uPerson[0].ByKey || deref(uPerson[0].CreatedBy) != e.owner.UserID {
			t.Fatalf("deleted+living person: got %+v", uPerson)
		}

		// A Kura-created linked row joined with both an unlinked deleted-person row and an
		// unlinked agent-key row must stay vouched regardless of row order.
		for i, deletedFirst := range []bool{true, false} {
			isMix := e.issue(fmt.Sprintf("Kura+deleted+key %v", deletedFirst), IssueInput{})
			nMix := repo.Open(githubtest.Pull{Title: isMix.Key + " mix", Branch: fmt.Sprintf("del-mix-%d", i)})
			r.look()
			chID := r.change(isMix.Key + " mix")
			idA := store.IDAt(now-500) + store.NewID()[13:]
			idB := store.IDAt(now) + store.NewID()[13:]
			urlA := fmt.Sprintf("https://www.github.com/%s/pull/%d/files", repo.Name(), nMix)
			urlB := fmt.Sprintf("https://github.com:443/%s/pull/%d/", repo.Name(), nMix)
			if deletedFirst {
				e.sql(`INSERT INTO issue_urls (id, issue_id, kind, url, title, state, created_by, by_key, created_at) VALUES (?, ?, 'pull_request', ?, '', 'open', NULL, FALSE, ?)`, idA, isMix.ID, urlA, now-500)
				e.sql(`INSERT INTO issue_urls (id, issue_id, kind, url, title, state, created_by, by_key, created_at) VALUES (?, ?, 'pull_request', ?, '', 'open', ?, TRUE, ?)`, idB, isMix.ID, urlB, bot.UserID, now)
			} else {
				e.sql(`INSERT INTO issue_urls (id, issue_id, kind, url, title, state, created_by, by_key, created_at) VALUES (?, ?, 'pull_request', ?, '', 'open', ?, TRUE, ?)`, idA, isMix.ID, urlA, bot.UserID, now-500)
				e.sql(`INSERT INTO issue_urls (id, issue_id, kind, url, title, state, created_by, by_key, created_at) VALUES (?, ?, 'pull_request', ?, '', 'open', NULL, FALSE, ?)`, idB, isMix.ID, urlB, now)
			}
			e.ok(e.DedupeIssueURLs(ctx))
			// Also edit the title while still naming the key before dropping it,
			// confirming the deleted person's vouch survives intermediate title edits.
			repo.EditPull(nMix, isMix.Key+" mix edited", "", false)
			r.look()
			repo.EditPull(nMix, "mix renamed without key", "", false)
			r.look()
			link, err := loadLink(ctx, e.DB.Q(), chID, isMix.ID)
			if err != nil || link == nil || link.FoundIn != "hand" || link.ByKey {
				t.Fatalf("kura+deleted+key (deletedFirst=%v): link=%+v err=%v", deletedFirst, link, err)
			}
			urls := must(e.IssueURLs(ctx, e.owner, isMix.ID))(t)
			if len(urls) != 1 || urls[0].ByKey || urls[0].CreatedBy != nil {
				t.Fatalf("kura+deleted+key (deletedFirst=%v): urls=%+v", deletedFirst, urls)
			}
		}

		// (b) Linked entry with found_in='address' added by a person whose account is then
		// deleted: agent AddIssueURL, DedupeIssueURLs, and showURL must not overwrite it with
		// the key, and merging the PR must keep link.ByKey FALSE.
		for i, joinBy := range []string{"add", "dedupe", "look"} {
			former := e.join(fmt.Sprintf("Former %d", i), "member", e.p.ID)
			is := e.issue("Deleted linked "+joinBy, IssueInput{})
			n := repo.Open(githubtest.Pull{Title: "Linked address " + joinBy, Branch: fmt.Sprintf("del-l-%d", i)})
			r.look()
			chID := r.change("Linked address " + joinBy)
			prURL := fmt.Sprintf("https://github.com/%s/pull/%d", repo.Name(), n)
			added := must(e.AddIssueURL(ctx, former, is.ID, IssueURLInput{URL: prURL}))(t)
			e.sql(`DELETE FROM users WHERE id = ?`, former.UserID)

			afterDel := must(e.IssueURLs(ctx, e.owner, is.ID))(t)
			if len(afterDel) != 1 || afterDel[0].ID != added.ID || afterDel[0].CreatedBy != nil || afterDel[0].ByKey || deref(afterDel[0].ChangeID) != chID {
				t.Fatalf("linked %s: unexpected row after deleting user: %+v", joinBy, afterDel)
			}

			dupURL := fmt.Sprintf("https://www.github.com/%s/pull/%d/files/", repo.Name(), n)
			switch joinBy {
			case "add":
				must(e.AddIssueURL(ctx, bot, is.ID, IssueURLInput{URL: dupURL}))(t)
			case "dedupe", "look":
				idBot := store.IDAt(now) + store.NewID()[13:]
				e.sql(`INSERT INTO issue_urls (id, issue_id, kind, url, title, state, created_by, by_key, created_at) VALUES (?, ?, 'pull_request', ?, '', 'open', ?, TRUE, ?)`, idBot, is.ID, dupURL, bot.UserID, now)
				if joinBy == "dedupe" {
					e.ok(e.DedupeIssueURLs(ctx))
				} else {
					r.look()
				}
			}

			afterJoin := must(e.IssueURLs(ctx, e.owner, is.ID))(t)
			if len(afterJoin) != 1 || afterJoin[0].ID != added.ID || afterJoin[0].CreatedBy != nil || afterJoin[0].ByKey {
				t.Fatalf("linked %s: after join got %+v (want id=%s created_by=nil by_key=false)", joinBy, afterJoin, added.ID)
			}

			repo.Merge(n, "merge")
			r.look()
			d := r.load(is.ID)
			if len(d.URLs) != 1 || d.URLs[0].ID != added.ID || d.URLs[0].CreatedBy != nil || d.URLs[0].ByKey || deref(d.URLs[0].State) != github.Merged {
				t.Fatalf("linked %s: after merge urls=%+v", joinBy, d.URLs)
			}
			link, err := loadLink(ctx, e.DB.Q(), chID, is.ID)
			if err != nil || link == nil || link.FoundIn != "address" || link.ByKey {
				t.Fatalf("linked %s: after merge link=%+v err=%v (want found_in=address by_key=false)", joinBy, link, err)
			}
		}
	})
}

func TestImportJoinsDuplicateIssueURLs(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		is := e.issue("Import target", IssueInput{})
		now := store.Now()
		m := &importer{q: e.DB.Q()}
		e.ok(m.url(ctx, is.ID, IssueURL{
			URL:       "https://github.com/org/repo/pull/7",
			Title:     "",
			Kind:      "pull_request",
			State:     ptr("merged"),
			CreatedAt: now - 1000,
		}))
		e.ok(m.url(ctx, is.ID, IssueURL{
			URL:       "https://www.github.com/org/repo/pull/7/files/",
			Title:     "Imported title",
			Kind:      "pull_request",
			State:     ptr("open"),
			CreatedAt: now,
		}))
		urls := must(e.IssueURLs(ctx, e.owner, is.ID))(t)
		if len(urls) != 1 || urls[0].Title != "Imported title" || deref(urls[0].State) != "merged" {
			t.Fatalf("imported urls: %+v", urls)
		}
	})
}
