package service

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestErrorSourcesDedupeReopenAndLimits(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
		e.clock = func() time.Time { return now }

		member := e.join("Mia", "member")
		e.refused(skip(e.CreateErrorSource(ctx, member, e.p.ID, ErrorSourceInput{Name: ptr("Prod")})), "forbidden")

		created := must(e.CreateErrorSource(ctx, e.owner, e.p.ID, ErrorSourceInput{
			Name: ptr("Prod"), MaxPerHour: ptr(int64(2)),
		}))(t)
		if !strings.HasPrefix(created.Token, errorTokenPrefix) || len(created.Token) < len(errorTokenPrefix)+40 {
			t.Fatalf("unexpected error token format: %q", created.Token)
		}

		// Listing never returns the token itself.
		list := must(e.ErrorSources(ctx, e.owner, e.p.ID))(t)
		if len(list) != 1 || list[0].TokenPrefix == "" || list[0].DroppedCount != 0 {
			t.Fatalf("unexpected error sources list: %+v", list)
		}

		// First error creates an outside issue with safe code-fenced body.
		r1 := must(e.ReceiveError(ctx, created.Token, "198.51.100.1", []byte(`{
			"title":"Database timeout 502 on req 9f8e7d6c5b4a",
			"body":"`+"```"+`text\n@owner KUR-1 <script>alert(1)</script> [click](https://evil.test)\n`+"```"+`",
			"url":"https://app.example.test/status",
			"level":"error"
		}`)))(t)
		if r1.Status != "created" || r1.Count != 1 {
			t.Fatalf("expected created count 1, got %+v", r1)
		}
		detail := must(e.Issue(ctx, e.owner, r1.ID))(t)
		if !detail.Outside || detail.Error == nil || detail.Error.Count != 1 {
			t.Fatalf("expected outside error issue, got outside=%v error=%+v", detail.Outside, detail.Error)
		}
		if !strings.Contains(detail.Description, "````text\n") || !strings.HasSuffix(detail.Description, "\n````") {
			t.Fatalf("body must be wrapped in an unbreakable code fence: %q", detail.Description)
		}

		// Same title without digits and hex counts up without comments or notifications.
		now = now.Add(time.Minute)
		r2 := must(e.ReceiveError(ctx, created.Token, "198.51.100.1", []byte(`{"title":"Database timeout 504 on req 1234567890ab"}`)))(t)
		if r2.Status != "updated" || r2.ID != r1.ID || r2.Count != 2 {
			t.Fatalf("expected deduped update on same issue, got %+v", r2)
		}
		if n := e.count(`SELECT COUNT(*) FROM comments WHERE issue_id = ?`, r1.ID); n != 0 {
			t.Fatalf("repeat must not create comment, got %d", n)
		}

		// Agents cannot claim, assign, or accept an unaccepted error issue.
		bot := e.agent(e.owner, "ErrBot")
		e.refused(skip(e.ClaimIssue(ctx, bot, r1.ID, ClaimInput{})), "approval_needed")
		e.refused(skip(e.UpdateIssue(ctx, bot, r1.ID, IssueInput{AssigneeID: &bot.UserID})), "approval_needed")
		e.refused(skip(e.AcceptOutsideIssue(ctx, bot, r1.ID)), "session_required")

		// A person accepts the issue; outside becomes false.
		accepted := must(e.AcceptOutsideIssue(ctx, e.owner, r1.ID))(t)
		if accepted.Outside {
			t.Fatal("expected outside to be cleared after acceptance")
		}

		// Finish the issue, then send the same fingerprint -> reopens to todo with one comment.
		doneStatus := e.p.status("Done")
		todoStatus := e.p.status("Todo")
		must(e.UpdateIssue(ctx, e.owner, r1.ID, IssueInput{StatusID: &doneStatus}))(t)
		now = now.Add(time.Minute)
		r3 := must(e.ReceiveError(ctx, created.Token, "198.51.100.1", []byte(`{"title":"Database timeout 500 on req deadbeef0000"}`)))(t)
		if r3.Status != "reopened" || r3.ID != r1.ID || r3.Count != 3 {
			t.Fatalf("expected reopen count 3, got %+v", r3)
		}
		if got := e.load(r1.ID); got.StatusID != todoStatus || got.ResolvedAt != nil {
			t.Fatalf("expected issue reopened in todo, got status=%s resolved=%v", got.StatusID, got.ResolvedAt)
		}
		if n := e.count(`SELECT COUNT(*) FROM comments WHERE issue_id = ?`, r1.ID); n != 1 {
			t.Fatalf("reopen must create exactly one comment, got %d", n)
		}

		// Second unique issue uses up max_per_hour = 2; third is counted as dropped.
		r4 := must(e.ReceiveError(ctx, created.Token, "198.51.100.1", []byte(`{"title":"Disk full","fingerprint":"disk-full"}`)))(t)
		if r4.Status != "created" {
			t.Fatalf("expected second new issue created, got %+v", r4)
		}
		r5 := must(e.ReceiveError(ctx, created.Token, "198.51.100.1", []byte(`{"title":"Cache crash","fingerprint":"cache-crash"}`)))(t)
		if r5.Status != "limited" {
			t.Fatalf("expected hourly limit on third new issue, got %+v", r5)
		}
		list = must(e.ErrorSources(ctx, e.owner, e.p.ID))(t)
		if list[0].DroppedCount != 1 || !strings.Contains(list[0].DroppedNote, "1 new error was left out") {
			t.Fatalf("expected dropped count and note, got %+v", list[0])
		}

		// After an hour, new issues are allowed again.
		now = now.Add(61 * time.Minute)
		r6 := must(e.ReceiveError(ctx, created.Token, "198.51.100.1", []byte(`{"title":"Cache crash","fingerprint":"cache-crash"}`)))(t)
		if r6.Status != "created" {
			t.Fatalf("expected creation after hourly window, got %+v", r6)
		}

		// Bad/disabled token returns 401 without revealing project existence.
		e.refused(skip(e.ReceiveError(ctx, "kura_err_does_not_exist_1234567890", "198.51.100.2", []byte(`{"title":"x"}`))), "unauthenticated")
		must(e.UpdateErrorSource(ctx, e.owner, created.Source.ID, ErrorSourceInput{Enabled: ptr(false)}))(t)
		e.refused(skip(e.ReceiveError(ctx, created.Token, "198.51.100.2", []byte(`{"title":"x"}`))), "unauthenticated")

		// Per-source request rate limit uses controlled clock (advance past r6's window).
		now = now.Add(61 * time.Second)
		must(e.UpdateErrorSource(ctx, e.owner, created.Source.ID, ErrorSourceInput{Enabled: ptr(true)}))(t)
		for i := range maxErrorReqPerMinute {
			_ = must(e.ReceiveError(ctx, created.Token, "198.51.100.3", []byte(fmt.Sprintf(`{"title":"Disk full","fingerprint":"disk-full","body":"n=%d"}`, i))))(t)
		}
		e.refused(skip(e.ReceiveError(ctx, created.Token, "198.51.100.3", []byte(`{"title":"Disk full","fingerprint":"disk-full"}`))), "rate_limited")
		now = now.Add(61 * time.Second)
		rAfter := must(e.ReceiveError(ctx, created.Token, "198.51.100.3", []byte(`{"title":"Disk full","fingerprint":"disk-full"}`)))(t)
		if rAfter.Status != "updated" {
			t.Fatalf("expected rate limit reset after 1m, got %+v", rAfter)
		}
	})
}

func TestWrongErrorTokensDoNotBlockValidToken(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
		e.clock = func() time.Time { return now }

		created := must(e.CreateErrorSource(ctx, e.owner, e.p.ID, ErrorSourceInput{Name: ptr("Prod")}))(t)
		const ip = "192.0.2.88"
		for i := range 100 {
			tok := fmt.Sprintf("kura_err_wrong_%024d", i)
			_, err := e.ReceiveError(ctx, tok, ip, []byte(`{"title":"spam"}`))
			if i < maxBadErrorPerMinute {
				e.refused(err, "unauthenticated")
			} else {
				e.refused(err, "rate_limited")
			}
		}
		got := must(e.ReceiveError(ctx, created.Token, ip, []byte(`{"title":"real error"}`)))(t)
		if got.Status != "created" {
			t.Fatalf("expected valid token accepted after wrong tokens, got %+v", got)
		}
	})
}

func TestParseErrorPayloadFormats(t *testing.T) {
	// Title cut at 300 runes and body capped at 64 KB.
	longTitle := strings.Repeat("a", 350)
	ev, err := parseErrorPayload([]byte(`{"title":"` + longTitle + `"}`))
	if err != nil || len([]rune(ev.title)) != 300 {
		t.Fatalf("expected title cut to 300 runes, got len=%d err=%v", len([]rune(ev.title)), err)
	}
	bigBody := strings.Repeat("b", maxErrorBodyBytes+1)
	if _, err := parseErrorPayload([]byte(`{"title":"x","body":"` + bigBody + `"}`)); err == nil {
		t.Fatal("expected body > 64 KB to be rejected")
	}

	// Uptime Kuma DOWN maps to error; UP is ignored.
	kumaDown, err := parseErrorPayload([]byte(`{"msg":"[API] [DOWN] 502","heartbeat":{"status":0,"msg":"502","time":"2026-12-25 12:00:00"},"monitor":{"id":7,"name":"API","url":"https://api.example.test"}}`))
	if err != nil || kumaDown.ignored || kumaDown.level != "error" || kumaDown.fingerprint != "uptime-kuma:7" {
		t.Fatalf("unexpected Uptime Kuma down mapping: %+v err=%v", kumaDown, err)
	}
	kumaUp, err := parseErrorPayload([]byte(`{"heartbeat":{"status":1,"msg":"OK"},"monitor":{"id":7,"name":"API"}}`))
	if err != nil || !kumaUp.ignored {
		t.Fatalf("expected Uptime Kuma UP ignored, got %+v err=%v", kumaUp, err)
	}

	// Better Stack incident started maps; resolved is ignored.
	bsStart, err := parseErrorPayload([]byte(`{"event":"started","data":{"type":"incident","attributes":{"name":"Web","url":"https://web.example.test","cause":"Status 500"}}}`))
	if err != nil || bsStart.ignored || bsStart.url != "https://web.example.test" || !strings.Contains(bsStart.title, "Status 500") {
		t.Fatalf("unexpected Better Stack started mapping: %+v err=%v", bsStart, err)
	}
	bsRes, err := parseErrorPayload([]byte(`{"event":"resolved","data":{"type":"incident","attributes":{"name":"Web"}}}`))
	if err != nil || !bsRes.ignored {
		t.Fatalf("expected Better Stack resolved ignored, got %+v err=%v", bsRes, err)
	}
}
