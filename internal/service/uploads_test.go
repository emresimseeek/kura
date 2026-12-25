package service

import (
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func ticketToken(ticket UploadTicket) string {
	return ticket.UploadURL[strings.LastIndex(ticket.UploadURL, "/")+1:]
}

func TestUploadThroughLink(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx, key := t.Context(), e.key(e.owner, "", []string{ScopeRead, ScopeWrite})
		key.Via = "mcp"
		upload := func(ticket UploadTicket, length int64, body io.Reader) (File, error) {
			return e.UploadFile(ctx, ticketToken(ticket), "192.0.2.5", length, body)
		}

		is := e.issue("With a file", IssueInput{})
		body := png + "hello"
		ticket := must(e.PrepareUpload(ctx, key, is.ID, "", "", "shot.png", int64(len(body))))(t)
		if ticket.Method != "POST" || ticket.ExpiresAt <= 0 || !strings.Contains(ticket.UploadURL, "http://kura.test/api/v1/uploads/") ||
			!strings.Contains(ticket.Next, "curl -sS --fail-with-body --data-binary \"@FILE\" '"+ticket.UploadURL+"'") || !strings.Contains(ticket.Next, "markdown") || !strings.Contains(ticket.Next, "description, comment or page") {
			t.Errorf("the link is %+v", ticket)
		}
		f := must(upload(ticket, int64(len(body)), strings.NewReader(body)))(t)
		if f.Name != "shot.png" || f.Size != int64(len(body)) || f.MimeType != "image/png" || f.Markdown() != "![shot.png]("+f.URL+")" {
			t.Errorf("the upload is %+v, markdown %s", f, f.Markdown())
		}
		if deref(f.IssueID) != is.ID || deref(f.UploadedBy) != key.UserID || e.read(e.owner, f.ID) != "hello" {
			t.Errorf("the file is %+v", f)
		}
		found := false
		for _, ev := range must(e.History(ctx, e.owner, is.ID, "", "", 10))(t) {
			if ev.Kind == "issue.updated" && ev.Field == "files" && ev.Via == "mcp" && deref(ev.ActorID) == key.UserID && deref(ev.NewValue) == "shot.png" {
				found = true
			}
		}
		if !found {
			t.Error("the history does not say the file came over MCP")
		}

		page := must(e.CreatePage(ctx, e.owner, e.space(e.p.ID), NewPageInput{Title: "Page"}))(t)
		ticket = must(e.PrepareUpload(ctx, key, "", page.ID, "", "notes [1].txt", 4))(t)
		f = must(upload(ticket, 4, strings.NewReader("text")))(t)
		if deref(f.PageID) != page.ID || f.Markdown() != `[notes \[1\].txt](`+f.URL+")" {
			t.Errorf("the page file is %+v, markdown %s", f, f.Markdown())
		}

		ticket = must(e.PrepareUpload(ctx, key, "", "", e.ws.ID, "data.bin", 3))(t)
		f = must(upload(ticket, 3, strings.NewReader("abc")))(t)
		if deref(f.WorkspaceID) != e.ws.ID || f.IssueID != nil || f.PageID != nil || f.Markdown() != "[data.bin]("+f.URL+")" || e.read(key, f.ID) != "abc" {
			t.Errorf("the workspace file is %+v", f)
		}
	})
}

func TestPrepareUploadRefuses(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx, key := t.Context(), e.key(e.owner, "", []string{ScopeRead, ScopeWrite})
		key.Via = "mcp"
		read := e.key(e.owner, "", []string{ScopeRead})
		is := e.issue("Task", IssueInput{})
		page := must(e.CreatePage(ctx, e.owner, e.space(e.p.ID), NewPageInput{Title: "Page"}))(t)
		e.refused(skip(e.PrepareUpload(ctx, read, is.ID, "", "", "a.txt", 1)), "forbidden")
		e.refused(skip(e.PrepareUpload(ctx, key, is.ID, page.ID, "", "a.txt", 1)), "invalid")
		e.refused(skip(e.PrepareUpload(ctx, key, is.ID, "", "", "a.txt", 0)), "invalid")
		e.refused(skip(e.PrepareUpload(ctx, key, is.ID, "", "", "a.txt", e.Cfg.MaxUploadBytes+1)), "too_large")
		e.refused(skip(e.PrepareUpload(ctx, key, is.ID, "", "", " ", 1)), "invalid")
		ticket := must(e.PrepareUpload(ctx, key, is.ID, "", "", `dir/shot [1].png`, 1))(t)
		f := must(e.UploadFile(ctx, ticketToken(ticket), "192.0.2.6", 1, strings.NewReader("x")))(t)
		if f.Name != "shot [1].png" {
			t.Errorf("the name is %q", f.Name)
		}
	})
}

func TestUploadLinkIsOneUse(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx, key := t.Context(), e.key(e.owner, "", []string{ScopeRead, ScopeWrite})
		key.Via = "mcp"
		is := e.issue("Task", IssueInput{})
		ticket := must(e.PrepareUpload(ctx, key, is.ID, "", "", "a.txt", 5))(t)
		token := ticketToken(ticket)
		must(e.UploadFile(ctx, token, "192.0.2.7", 5, strings.NewReader("hello")))(t)
		_, used := e.UploadFile(ctx, token, "192.0.2.7", 5, strings.NewReader("hello"))
		_, unknown := e.UploadFile(ctx, "not-a-token", "192.0.2.7", 5, strings.NewReader("hello"))
		_, a, b := serviceStatus(used, unknown)
		if a != b {
			t.Errorf("used says %q, unknown %q", a, b)
		}
		e.refused(used, "expired")

		ticket = must(e.PrepareUpload(ctx, key, is.ID, "", "", "b.txt", 5))(t)
		second := ticketToken(ticket)
		if won := race(8, func() error {
			_, err := e.UploadFile(ctx, second, "192.0.2.7", 5, strings.NewReader("hello"))
			return err
		}); won != 1 {
			t.Errorf("%d uploads of one link succeeded", won)
		}
		if n := len(must(e.Issue(ctx, e.owner, is.ID))(t).Files); n != 2 {
			t.Errorf("the task has %d files, want 2", n)
		}
	})
}

func serviceStatus(a, b error) (int, string, string) {
	_, ca, ma := StatusOf(a)
	_, cb, mb := StatusOf(b)
	return 0, ca + " " + ma, cb + " " + mb
}

func TestUploadLinkExpires(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx, key := t.Context(), e.key(e.owner, "", []string{ScopeRead, ScopeWrite})
		key.Via = "mcp"
		now := e.clock()
		e.clock = func() time.Time { return now }
		is := e.issue("Task", IssueInput{})
		first := must(e.PrepareUpload(ctx, key, is.ID, "", "", "a.txt", 5))(t)
		if want := now.Add(uploadLifetime).UnixMilli(); first.ExpiresAt != want {
			t.Errorf("expires at %d, want %d", first.ExpiresAt, want)
		}
		e.clock = func() time.Time { return now.Add(uploadLifetime) }
		e.refused(skip(e.UploadFile(ctx, ticketToken(first), "192.0.2.8", 5, strings.NewReader("hello"))), "expired")

		second := must(e.PrepareUpload(ctx, key, is.ID, "", "", "b.txt", 5))(t)
		e.uploads.mu.Lock()
		open := len(e.uploads.tickets)
		e.uploads.mu.Unlock()
		if open != 1 {
			t.Errorf("%d links are open, the expired one was not removed", open)
		}
		e.clock = func() time.Time { return now.Add(2*uploadLifetime - time.Second) }
		must(e.UploadFile(ctx, ticketToken(second), "192.0.2.8", 5, strings.NewReader("hello")))(t)
		third := must(e.PrepareUpload(ctx, key, is.ID, "", "", "c.txt", 5))(t)
		e.clock = func() time.Time { return now.Add(3 * uploadLifetime) }
		e.refused(skip(e.UploadFile(ctx, ticketToken(third), "192.0.2.8", 5, strings.NewReader("hello"))), "expired")
	})
}

type brokenBody struct{ sent bool }

func (b *brokenBody) Read(p []byte) (int, error) {
	if !b.sent {
		b.sent = true
		return copy(p, "he"), nil
	}
	return 0, errors.New("connection reset")
}

func TestFailedUploadKeepsLink(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx, key := t.Context(), e.key(e.owner, "", []string{ScopeRead, ScopeWrite})
		key.Via = "mcp"
		is := e.issue("Task", IssueInput{})
		ticket := must(e.PrepareUpload(ctx, key, is.ID, "", "", "a.txt", 5))(t)
		token := ticketToken(ticket)
		for _, tc := range []struct {
			what   string
			length int64
			body   io.Reader
		}{
			{"too long", -1, strings.NewReader("hello world")},
			{"too short", -1, strings.NewReader("hi")},
			{"broken", -1, &brokenBody{}},
			{"another length", 6, strings.NewReader("hello")},
		} {
			e.refused(skip(e.UploadFile(ctx, token, "192.0.2.9", tc.length, tc.body)), "invalid")
			if n := len(must(e.Issue(ctx, e.owner, is.ID))(t).Files); n != 0 {
				t.Fatalf("%s stored a file", tc.what)
			}
		}
		f := must(e.UploadFile(ctx, token, "192.0.2.9", 5, strings.NewReader("hello")))(t)
		if e.read(e.owner, f.ID) != "hello" {
			t.Errorf("the retried upload has %q", e.read(e.owner, f.ID))
		}
	})
}

func TestUploadChecksRightsAgain(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		_, token, err := e.CreateAPIKey(ctx, e.owner, APIKeyInput{Name: "Key", Scopes: []string{ScopeRead, ScopeWrite}})
		must(token, err)(t)
		key := must(e.KeyActor(ctx, token, "mcp", ""))(t)
		is := e.issue("Task", IssueInput{})
		ticket := must(e.PrepareUpload(ctx, key, is.ID, "", "", "a.txt", 1))(t)
		e.ok(e.RevokeAPIKey(ctx, e.owner, key.KeyID))
		e.refused(skip(e.UploadFile(ctx, ticketToken(ticket), "192.0.2.10", 1, strings.NewReader("x"))), "bad_key")

		mia := e.join("Mia Member", "member")
		_, mtoken, err := e.CreateAPIKey(ctx, mia, APIKeyInput{Name: "Mine", Scopes: []string{ScopeRead, ScopeWrite}})
		must(mtoken, err)(t)
		ma := must(e.KeyActor(ctx, mtoken, "mcp", ""))(t)
		ticket = must(e.PrepareUpload(ctx, ma, "", "", e.ws.ID, "a.txt", 1))(t)
		must(e.UpdateMember(ctx, e.owner, e.ws.ID, mia.UserID, MemberInput{Role: ptr("viewer")}))(t)
		e.refused(skip(e.UploadFile(ctx, ticketToken(ticket), "192.0.2.10", 1, strings.NewReader("x"))), "forbidden")

		other := e.key(e.owner, "", []string{ScopeRead, ScopeWrite})
		other.Via = "mcp"
		ticket = must(e.PrepareUpload(ctx, other, is.ID, "", "", "a.txt", 1))(t)
		e.ok(e.DeleteIssue(ctx, e.owner, is.ID, false))
		e.refused(skip(e.UploadFile(ctx, ticketToken(ticket), "192.0.2.10", 1, strings.NewReader("x"))), "deleted")

		page := must(e.CreatePage(ctx, e.owner, e.space(e.p.ID), NewPageInput{Title: "Page"}))(t)
		ticket = must(e.PrepareUpload(ctx, other, "", page.ID, "", "a.txt", 1))(t)
		e.ok(e.DeletePage(ctx, e.owner, page.ID, false))
		e.refused(skip(e.UploadFile(ctx, ticketToken(ticket), "192.0.2.10", 1, strings.NewReader("x"))), "deleted")
	})
}

func TestUploadStoppedAgent(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		bot := e.agent(e.owner, "Bot")
		bot.Via = "mcp"
		is := e.issue("Task", IssueInput{})
		must(e.ClaimIssue(ctx, bot, is.ID, ClaimInput{}))(t)
		ticket := must(e.PrepareUpload(ctx, bot, is.ID, "", "", "a.txt", 1))(t)
		must(e.StopAgent(ctx, e.owner, is.ID))(t)
		e.refused(skip(e.UploadFile(ctx, ticketToken(ticket), "192.0.2.11", 1, strings.NewReader("x"))), "stopped")
	})
}

func TestOpenUploadsLimit(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx, key := t.Context(), e.key(e.owner, "", []string{ScopeRead, ScopeWrite})
		key.Via = "mcp"
		is := e.issue("Task", IssueInput{})
		for range maxOpenUploads {
			must(e.PrepareUpload(ctx, key, is.ID, "", "", "a.txt", 1))(t)
		}
		e.refused(skip(e.PrepareUpload(ctx, key, is.ID, "", "", "a.txt", 1)), "rate_limited")
		now := e.clock()
		e.clock = func() time.Time { return now.Add(uploadLifetime) }
		must(e.PrepareUpload(ctx, key, is.ID, "", "", "a.txt", 1))(t)
	})
}

func TestWrongUploadsDoNotBlockValidLink(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx, key := t.Context(), e.key(e.owner, "", []string{ScopeRead, ScopeWrite})
		key.Via = "mcp"
		is := e.issue("Task", IssueInput{})
		const ip = "192.0.2.50"
		ticket := must(e.PrepareUpload(ctx, key, is.ID, "", "", "ok.txt", 5))(t)
		for range maxWrongUploads {
			e.refused(skip(e.UploadFile(ctx, "wrong", ip, 5, strings.NewReader("hello"))), "expired")
		}
		e.refused(skip(e.UploadFile(ctx, "wrong", ip, 5, strings.NewReader("hello"))), "rate_limited")
		f := must(e.UploadFile(ctx, ticketToken(ticket), ip, 5, strings.NewReader("hello")))(t)
		if f.Name != "ok.txt" {
			t.Errorf("got %+v", f)
		}
		// A used link counts as a miss and hits 429 once the limit is full.
		e.refused(skip(e.UploadFile(ctx, ticketToken(ticket), ip, 5, strings.NewReader("hello"))), "rate_limited")
	})
}
