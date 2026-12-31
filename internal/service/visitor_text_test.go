package service

import (
	"strings"
	"testing"
)

func TestFilterTextForVisitor(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		q := e.DB.Q()

		privIssue := e.issue("SECRET_ISSUE_TITLE", IssueInput{})
		pubProj := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{
			Name:       ptr("Public"),
			Key:        ptr("PUB"),
			Visibility: ptr("public"),
		}))(t)
		pubIssue := must(e.CreateIssue(ctx, e.owner, pubProj.ID, IssueInput{Title: ptr("Public issue")}))(t)

		spaceID := e.space(e.p.ID)
		privPage := must(e.CreatePage(ctx, e.owner, spaceID, NewPageInput{
			Title: "SECRET_PAGE_TITLE",
			Body:  ptr("SECRET_PAGE_BODY"),
		}))(t)
		privFile := must(e.AddFile(ctx, e.owner, privIssue.ID, "", "secret-report.pdf", strings.NewReader("classified")))(t)
		privImg := must(e.AddFile(ctx, e.owner, privIssue.ID, "", "secret-shot.png", strings.NewReader("\x89PNG\r\n\x1a\n")))(t)

		slPrivIssue := must(e.CreateShortLink(ctx, e.owner, "/i/"+privIssue.ID))(t)
		slPrivPage := must(e.CreateShortLink(ctx, e.owner, "/p/"+privPage.ID))(t)
		slPubIssue := must(e.CreateShortLink(ctx, e.owner, "/i/"+pubIssue.ID))(t)
		slBoard := must(e.CreateShortLink(ctx, e.owner, "/w/"+e.ws.Slug+"/p/"+e.p.Key+"/board"))(t)

		// Move a copy check via former key link (archived/private stays redacted, public redirects to current key).
		pubArchived := must(e.CreateIssue(ctx, e.owner, pubProj.ID, IssueInput{Title: ptr("ARCHIVED_PUB_TITLE")}))(t)
		must(e.UpdateIssue(ctx, e.owner, pubArchived.ID, IssueInput{Archived: ptr(true)}))(t)

		// Public release notes link allowed; planned release link redacted.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{PublicReleaseNotes: ptr(true)}))(t)
		relOut := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("v1.0.0"), State: ptr("released")}))(t)
		relPlan := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("v2.0.0"), State: ptr("planned")}))(t)

		md := strings.Join([]string{
			"Intro with SHA-256 and UTF-8 and [external](https://example.com/docs).",
			"Comment: <!-- SECRET_COMMENT -->done.",
			"Direct issue: [SECRET_ISSUE_TITLE](/i/" + privIssue.ID + ") and " + privIssue.Key + ".",
			"Archived pub issue: [ARCHIVED_PUB_TITLE](/i/" + pubArchived.ID + ") and " + pubArchived.Key + ".",
			"Public issue: [Public issue](/i/" + pubIssue.ID + ") and " + pubIssue.Key + " and [pub short](/s/" + slPubIssue.Code + ").",
			"Issue in external label: [Fix " + privIssue.Key + "](https://example.com/ext).",
			"Slug issue: [SECRET_ISSUE_TITLE](/w/" + e.ws.Slug + "/issue/" + privIssue.Key + ").",
			"Direct page: [SECRET_PAGE_TITLE](/p/" + privPage.ID + "#secret-heading).",
			"Wiki slug page: [SECRET_PAGE_TITLE](/w/" + e.ws.Slug + "/p/" + e.p.Key + "/wiki/" + privPage.ID + ").",
			"File link: [secret-report.pdf](" + privFile.URL + ").",
			"Image: ![secret-shot.png](" + privImg.URL + "#width=320).",
			"Image in external link: [![secret-shot.png](" + privImg.URL + ")](https://example.com).",
			"Image in private link: [![secret-shot.png](" + privImg.URL + ")](/i/" + privIssue.ID + ").",
			"Mention: [@Olga Owner](/u/" + e.owner.UserID + ") and profile [SECRET_PROFILE](/u/" + e.owner.UserID + ").",
			"Short links: [SL_ISSUE](/s/" + slPrivIssue.Code + ") [SL_PAGE](/s/" + slPrivPage.Code + ") [SL_BOARD](/s/" + slBoard.Code + ") [SL_MISS](/s/Ab12Cd3).",
			"Table:",
			"| Col1 | Col2 | Col3 |",
			"| --- | --- | --- |",
			"| " + privIssue.Key + " | [`SECRET_CODE_LINK`](/p/" + privPage.ID + ") | [secret-report.pdf](" + privFile.URL + ") |",
			"Encoded/evaded: [ENC1](/%70/" + privPage.ID + ") [ENC2](/api/v1/%66iles/" + privFile.ID + ") [DOT](/w/../p/" + privPage.ID + ") [ENT](&#47;p/" + privPage.ID + ") [BS](/\\p/" + privPage.ID + ") [PROTO](//kura.test/p/" + privPage.ID + ").",
			"BaseURL bare: http://kura.test/p/" + privPage.ID + ". Bare path: /i/" + privIssue.ID + ", and /api/v1/files/" + privFile.ID + ".",
			"HTML: <a href=\"/p/" + privPage.ID + "\">SECRET_HTML_LINK</a> and <img src=\"&#47;api/v1/files/" + privImg.ID + "\" alt=\"SECRET_HTML_IMG\">.",
			"Ref links: [SECRET_REF_PAGE][rpage] and [rfile][] and [rshort] and ![SECRET_REF_IMG][rimg].",
			"Public release: [v1.0.0](/public/" + e.p.ID + "/releases/" + relOut.ID + ") and planned [SECRET_PLAN](/public/" + e.p.ID + "/releases/" + relPlan.ID + ").",
			"Code stays: `" + privIssue.Key + "` and `[keep](/p/" + privPage.ID + ")`.",
			"```md",
			"[code-block](/p/example-id)",
			"```",
			"",
			"[rpage]: /p/" + privPage.ID,
			"[rfile]: " + privFile.URL,
			"[rshort]: /s/" + slPrivIssue.Code,
			"[rimg]: " + privImg.URL,
		}, "\n")

		got, err := e.filterTextForVisitor(ctx, q, md, visitorResolver{workspaceID: e.ws.ID})
		e.ok(err)

		for _, forbidden := range []string{
			"SECRET_COMMENT",
			"SECRET_ISSUE_TITLE", privIssue.ID, privIssue.Key,
			"ARCHIVED_PUB_TITLE", pubArchived.ID, pubArchived.Key,
			"SECRET_PAGE_TITLE", "SECRET_PAGE_BODY", privPage.ID, "secret-heading",
			"secret-report.pdf", privFile.ID,
			"secret-shot.png", privImg.ID,
			"SECRET_PROFILE", e.owner.UserID,
			"SL_ISSUE", "SL_PAGE", "SL_BOARD", "SL_MISS",
			slPrivIssue.Code, slPrivPage.Code, slBoard.Code,
			"SECRET_CODE_LINK",
			"ENC1", "ENC2", "DOT", "ENT", "BS", "PROTO",
			"SECRET_HTML_LINK", "SECRET_HTML_IMG",
			"SECRET_REF_PAGE", "SECRET_REF_IMG", "[rpage]:", "[rfile]:", "[rshort]:", "[rimg]:",
			"SECRET_PLAN", relPlan.ID,
			"/i/", "/p/", "/u/", "/s/", "/api/v1/files/",
		} {
			// Skip bare keys / paths that intentionally remain inside literal code spans.
			if forbidden == privIssue.Key {
				if strings.Count(got, privIssue.Key) != 1 || !strings.Contains(got, "`"+privIssue.Key+"`") {
					t.Errorf("private key %q leaked outside code:\n%s", forbidden, got)
				}
				continue
			}
			if forbidden == privPage.ID {
				if strings.Count(got, privPage.ID) != 1 || !strings.Contains(got, "`[keep](/p/"+privPage.ID+")`") {
					t.Errorf("private page ID %q leaked outside code:\n%s", forbidden, got)
				}
				continue
			}
			if forbidden == "/p/" {
				if strings.Count(got, "/p/") != 2 || !strings.Contains(got, "`[keep](/p/"+privPage.ID+")`") || !strings.Contains(got, "[code-block](/p/example-id)") {
					t.Errorf("/p/ leaked outside code:\n%s", got)
				}
				continue
			}
			if strings.Contains(got, forbidden) {
				t.Errorf("visitor text leaked %q:\n%s", forbidden, got)
			}
		}

		for _, want := range []string{
			"SHA-256 and UTF-8 and [external](https://example.com/docs).",
			"[Sign in to view issue](/sign-in)",
			"[Sign in to view page](/sign-in)",
			"[Sign in to view file](/sign-in)",
			"[Sign in to view](/sign-in)",
			"[Fix Sign in to view issue](https://example.com/ext).",
			"[Sign in to view file](https://example.com).",
			"@Olga Owner",
			"[Public issue](/public/" + pubProj.ID + "?issue=" + pubIssue.Key + ")",
			"[" + pubIssue.Key + "](/public/" + pubProj.ID + "?issue=" + pubIssue.Key + ")",
			"[pub short](/public/" + pubProj.ID + "?issue=" + pubIssue.Key + ")",
			"[v1.0.0](/public/" + e.p.ID + "/releases/" + relOut.ID + ")",
			"`[keep](/p/" + privPage.ID + ")`",
			"[code-block](/p/example-id)",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("visitor text missing %q:\n%s", want, got)
			}
		}

		// Filter must never emit an image syntax pointing at /sign-in (which causes broken loads).
		if strings.Contains(got, "![Sign in") {
			t.Errorf("redacted image kept image syntax:\n%s", got)
		}

		// Idempotence: filtering a second time produces the exact same output.
		again, err := e.filterTextForVisitor(ctx, q, got, visitorResolver{workspaceID: e.ws.ID})
		e.ok(err)
		if again != got {
			t.Errorf("filterTextForVisitor is not idempotent:\nfirst:\n%s\nsecond:\n%s", got, again)
		}
	})
}
