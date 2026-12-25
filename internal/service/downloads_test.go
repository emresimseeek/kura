package service

import (
	"io"
	"strings"
	"testing"
	"time"
)

func downloadToken(ticket DownloadTicket) string {
	return ticket.DownloadURL[strings.LastIndex(ticket.DownloadURL, "/")+1:]
}

func readDownload(t *testing.T, e *env, token, ip string, consume bool) (File, string, error) {
	t.Helper()
	f, content, err := e.DownloadFile(t.Context(), token, ip, consume)
	if err != nil {
		return f, "", err
	}
	defer content.Close()
	raw, err := io.ReadAll(content)
	if err != nil {
		t.Fatal(err)
	}
	return f, string(raw), nil
}

func TestDownloadThroughLink(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		readKey := e.key(e.owner, "", []string{ScopeRead})
		readKey.Via = "mcp"
		is := e.issue("Task", IssueInput{})
		const body = "%PDF-1.4\nhello"
		const trickyName = ".envrc\u2019;id.pdf"
		f := must(e.AddFile(ctx, e.owner, is.ID, "", trickyName, strings.NewReader(body)))(t)

		e.refused(skip(e.PrepareDownload(ctx, e.owner, f.ID)), "forbidden")
		ticket := must(e.PrepareDownload(ctx, readKey, f.ID))(t)
		if ticket.Method != "GET" || ticket.ExpiresAt <= 0 || !strings.HasPrefix(ticket.DownloadURL, "http://kura.test/api/v1/downloads/") ||
			!strings.Contains(ticket.Next, "curl -sS --fail-with-body -o 'FILE' '"+ticket.DownloadURL+"'") ||
			!strings.Contains(ticket.Next, "PowerShell") || !strings.Contains(ticket.Next, "new path") ||
			strings.Contains(ticket.Next, trickyName) || strings.Contains(ticket.Next, ".envrc") ||
			strings.ContainsRune(ticket.Next, '\u2019') || strings.Contains(ticket.Next, ";id") {
			t.Fatalf("the link is %+v", ticket)
		}
		token := downloadToken(ticket)
		e.downloads.mu.Lock()
		_, hasRaw := e.downloads.tickets[token]
		_, hasHash := e.downloads.tickets[hashToken(token)]
		e.downloads.mu.Unlock()
		if hasRaw || !hasHash {
			t.Fatalf("raw stored=%v hash stored=%v", hasRaw, hasHash)
		}

		// HEAD does not consume the link.
		if got, _, err := readDownload(t, e, token, "192.0.2.40", false); err != nil || got.ID != f.ID {
			t.Fatalf("first HEAD: %+v %v", got, err)
		}
		if _, _, err := readDownload(t, e, token, "192.0.2.40", false); err != nil {
			t.Fatalf("second HEAD: %v", err)
		}

		got, data, err := readDownload(t, e, token, "192.0.2.40", true)
		if err != nil || got.ID != f.ID || data != body {
			t.Fatalf("GET: %+v %q %v", got, data, err)
		}
		_, _, used := readDownload(t, e, token, "192.0.2.40", true)
		_, _, unknown := readDownload(t, e, "not-a-token", "192.0.2.40", true)
		_, a, b := serviceStatus(used, unknown)
		if a != b {
			t.Errorf("used says %q, unknown %q", a, b)
		}
		e.refused(used, "expired")
		if _, _, err := readDownload(t, e, token, "192.0.2.40", false); err == nil {
			t.Error("HEAD worked after GET consumed the link")
		}
	})
}

func TestWrongDownloadsDoNotBlockValidLink(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		key := e.key(e.owner, "", []string{ScopeRead})
		is := e.issue("Task", IssueInput{})
		f := must(e.AddFile(ctx, e.owner, is.ID, "", "a.bin", strings.NewReader("abc")))(t)
		const ip = "192.0.2.51"
		ticket := must(e.PrepareDownload(ctx, key, f.ID))(t)
		for range maxWrongDownloads {
			_, _, err := readDownload(t, e, "wrong", ip, true)
			e.refused(err, "expired")
		}
		_, _, err := readDownload(t, e, "wrong", ip, true)
		e.refused(err, "rate_limited")
		if _, _, err := readDownload(t, e, downloadToken(ticket), ip, false); err != nil {
			t.Fatalf("HEAD valid link after misses: %v", err)
		}
		if got, data, err := readDownload(t, e, downloadToken(ticket), ip, true); err != nil || got.ID != f.ID || data != "abc" {
			t.Fatalf("GET valid link after misses: %+v %q %v", got, data, err)
		}
		// A used link counts as a miss and hits 429 once the limit is full.
		_, _, err = readDownload(t, e, downloadToken(ticket), ip, true)
		e.refused(err, "rate_limited")
	})
}

func TestDownloadLinkIsOneUseInParallel(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		key := e.key(e.owner, "", []string{ScopeRead})
		is := e.issue("Task", IssueInput{})
		f := must(e.AddFile(ctx, e.owner, is.ID, "", "a.bin", strings.NewReader("abc")))(t)
		ticket := must(e.PrepareDownload(ctx, key, f.ID))(t)
		token := downloadToken(ticket)
		if won := race(8, func() error {
			_, _, err := readDownload(t, e, token, "192.0.2.41", true)
			return err
		}); won != 1 {
			t.Errorf("%d downloads of one link succeeded", won)
		}
	})
}

func TestDownloadLinkExpiresAndLimits(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		key := e.key(e.owner, "", []string{ScopeRead})
		is := e.issue("Task", IssueInput{})
		f := must(e.AddFile(ctx, e.owner, is.ID, "", "a.bin", strings.NewReader("abc")))(t)
		now := e.clock()
		e.clock = func() time.Time { return now }

		first := must(e.PrepareDownload(ctx, key, f.ID))(t)
		if want := now.Add(downloadLifetime).UnixMilli(); first.ExpiresAt != want {
			t.Errorf("expires at %d, want %d", first.ExpiresAt, want)
		}
		e.clock = func() time.Time { return now.Add(downloadLifetime) }
		_, _, err := readDownload(t, e, downloadToken(first), "192.0.2.42", true)
		e.refused(err, "expired")

		for range maxOpenDownloads {
			must(e.PrepareDownload(ctx, key, f.ID))(t)
		}
		e.refused(skip(e.PrepareDownload(ctx, key, f.ID)), "rate_limited")
		e.clock = func() time.Time { return now.Add(2 * downloadLifetime) }
		must(e.PrepareDownload(ctx, key, f.ID))(t)
		e.downloads.mu.Lock()
		open := len(e.downloads.tickets)
		e.downloads.mu.Unlock()
		if open != 1 {
			t.Errorf("%d links are open, expired ones were not swept", open)
		}
	})
}

func TestDownloadChecksRightsAgain(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		is := e.issue("Task", IssueInput{})
		f := must(e.AddFile(ctx, e.owner, is.ID, "", "doc.pdf", strings.NewReader("data")))(t)
		other := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{Name: ptr("Other"), Key: ptr("OTHER")}))(t)

		// Key revoked.
		k1, tok1, err := e.CreateAPIKey(ctx, e.owner, APIKeyInput{Name: "Revoked", Scopes: []string{ScopeRead}})
		must(tok1, err)(t)
		a1 := must(e.KeyActor(ctx, tok1, "mcp", ""))(t)
		t1 := must(e.PrepareDownload(ctx, a1, f.ID))(t)
		e.ok(e.RevokeAPIKey(ctx, e.owner, k1.ID))
		_, _, err = readDownload(t, e, downloadToken(t1), "192.0.2.43", true)
		e.refused(err, "bad_key")

		// Key narrowed to another project.
		k2, tok2, err := e.CreateAPIKey(ctx, e.owner, APIKeyInput{Name: "Narrowed", Scopes: []string{ScopeRead}})
		must(tok2, err)(t)
		a2 := must(e.KeyActor(ctx, tok2, "mcp", ""))(t)
		t2 := must(e.PrepareDownload(ctx, a2, f.ID))(t)
		must(e.UpdateAPIKey(ctx, e.owner, k2.ID, APIKeyChange{ProjectIDs: &[]string{other.ID}}))(t)
		_, _, err = readDownload(t, e, downloadToken(t2), "192.0.2.43", true)
		e.refused(err, "not_found")

		// Member removed.
		mia := e.join("Mia Member", "member")
		_, mtok, err := e.CreateAPIKey(ctx, mia, APIKeyInput{Name: "Mia", Scopes: []string{ScopeRead}})
		must(mtok, err)(t)
		ma := must(e.KeyActor(ctx, mtok, "mcp", ""))(t)
		tm := must(e.PrepareDownload(ctx, ma, f.ID))(t)
		e.ok(e.RemoveMember(ctx, e.owner, e.ws.ID, mia.UserID))
		_, _, err = readDownload(t, e, downloadToken(tm), "192.0.2.43", true)
		e.refused(err, "not_found")

		// Unattached workspace file: removed member cannot download it.
		sam := e.join("Sam Member", "member")
		_, stok, err := e.CreateAPIKey(ctx, sam, APIKeyInput{Name: "Sam", Scopes: []string{ScopeRead, ScopeWrite}})
		must(stok, err)(t)
		sa := must(e.KeyActor(ctx, stok, "mcp", ""))(t)
		wf := must(e.AddWorkspaceFile(ctx, sa, e.ws.ID, "ws.bin", strings.NewReader("ws")))(t)
		tw := must(e.PrepareDownload(ctx, sa, wf.ID))(t)
		e.ok(e.RemoveMember(ctx, e.owner, e.ws.ID, sam.UserID))
		_, _, err = readDownload(t, e, downloadToken(tw), "192.0.2.43", true)
		e.refused(err, "not_found")

		// Agent owner disabled.
		lee := e.join("Lee Owner", "member")
		bot := must(e.CreateAgent(ctx, lee, e.ws.ID, "Bot"))(t)
		_, btok, err := e.CreateAPIKey(ctx, lee, APIKeyInput{UserID: bot.User.ID, Name: "BotKey", Scopes: []string{ScopeRead}})
		must(btok, err)(t)
		ba := must(e.KeyActor(ctx, btok, "mcp", ""))(t)
		tb := must(e.PrepareDownload(ctx, ba, f.ID))(t)
		must(e.AdminUpdateUser(ctx, e.admin(), lee.UserID, AdminUserInput{Disabled: ptr(true)}))(t)
		_, _, err = readDownload(t, e, downloadToken(tb), "192.0.2.43", true)
		e.refused(err, "bad_key")

		// Agent owner removed from workspace.
		pat := e.join("Pat Owner", "member")
		patBot := must(e.CreateAgent(ctx, pat, e.ws.ID, "PatBot"))(t)
		_, ptok, err := e.CreateAPIKey(ctx, pat, APIKeyInput{UserID: patBot.User.ID, Name: "PatBotKey", Scopes: []string{ScopeRead}})
		must(ptok, err)(t)
		pa := must(e.KeyActor(ctx, ptok, "mcp", ""))(t)
		tpb := must(e.PrepareDownload(ctx, pa, f.ID))(t)
		e.ok(e.RemoveMember(ctx, e.owner, e.ws.ID, pat.UserID))
		_, _, err = readDownload(t, e, downloadToken(tpb), "192.0.2.43", true)
		e.refused(err, "not_found")

		// Project hidden (made private without caller as member).
		nina := e.join("Nina Member", "member")
		_, ntok, err := e.CreateAPIKey(ctx, nina, APIKeyInput{Name: "Nina", Scopes: []string{ScopeRead}})
		must(ntok, err)(t)
		na := must(e.KeyActor(ctx, ntok, "mcp", ""))(t)
		tn := must(e.PrepareDownload(ctx, na, f.ID))(t)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{Visibility: ptr("private")}))(t)
		_, _, err = readDownload(t, e, downloadToken(tn), "192.0.2.43", true)
		e.refused(err, "not_found")
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{Visibility: ptr("workspace")}))(t)

		// File deleted.
		ownerKey := e.key(e.owner, "", []string{ScopeRead})
		td := must(e.PrepareDownload(ctx, ownerKey, f.ID))(t)
		e.ok(e.DeleteFile(ctx, e.owner, f.ID))
		_, _, err = readDownload(t, e, downloadToken(td), "192.0.2.43", true)
		e.refused(err, "not_found")

		// Issue transferred (moved) to another project.
		f2 := must(e.AddFile(ctx, e.owner, is.ID, "", "moved.pdf", strings.NewReader("moved")))(t)
		tmoved := must(e.PrepareDownload(ctx, ownerKey, f2.ID))(t)
		must(e.TransferIssue(ctx, e.owner, is.ID, TransferInput{ProjectID: other.ID}))(t)
		_, _, err = readDownload(t, e, downloadToken(tmoved), "192.0.2.43", true)
		e.refused(err, "expired")

		// Page moved to another space.
		page := must(e.CreatePage(ctx, e.owner, e.space(e.p.ID), NewPageInput{Title: "Page"}))(t)
		pf := must(e.AddFile(ctx, e.owner, "", page.ID, "p.pdf", strings.NewReader("page")))(t)
		tp := must(e.PrepareDownload(ctx, ownerKey, pf.ID))(t)
		otherSpace := e.space(other.ID)
		must(e.MovePage(ctx, e.owner, page.ID, MovePageInput{SpaceID: &otherSpace}))(t)
		_, _, err = readDownload(t, e, downloadToken(tp), "192.0.2.43", true)
		e.refused(err, "expired")

		// Workspace file claimed by an issue.
		wf2 := must(e.AddWorkspaceFile(ctx, e.owner, e.ws.ID, "claim.pdf", strings.NewReader("claim")))(t)
		tc := must(e.PrepareDownload(ctx, ownerKey, wf2.ID))(t)
		is2 := e.issue("Claims", IssueInput{})
		must(e.UpdateIssue(ctx, e.owner, is2.ID, IssueInput{Description: ptr("[claim.pdf](" + wf2.URL + ")")}))(t)
		_, _, err = readDownload(t, e, downloadToken(tc), "192.0.2.43", true)
		e.refused(err, "expired")
	})
}
