package service

import (
	"strings"
	"testing"
	"time"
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

		// Archived and trashed issues in a public project stay redacted.
		pubArchived := must(e.CreateIssue(ctx, e.owner, pubProj.ID, IssueInput{Title: ptr("ARCHIVED_PUB_TITLE")}))(t)
		must(e.UpdateIssue(ctx, e.owner, pubArchived.ID, IssueInput{Archived: ptr(true)}))(t)
		pubTrashed := must(e.CreateIssue(ctx, e.owner, pubProj.ID, IssueInput{Title: ptr("TRASHED_PUB_TITLE")}))(t)
		e.ok(e.DeleteIssue(ctx, e.owner, pubTrashed.ID, false))

		// Public release notes link allowed; planned release link redacted.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{PublicReleaseNotes: ptr(true)}))(t)
		relOut := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("v1.0.0"), State: ptr("released")}))(t)
		relPlan := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("v2.0.0"), State: ptr("planned")}))(t)

		md := strings.Join([]string{
			"Intro with SHA-256 and UTF-8 and [external](https://example.com/docs).",
			"Comment: <!-- SECRET_COMMENT -->done.",
			"Direct issue: [SECRET_ISSUE_TITLE](/i/" + privIssue.ID + ") and " + privIssue.Key + ".",
			"Archived pub issue: [ARCHIVED_PUB_TITLE](/i/" + pubArchived.ID + ") and " + pubArchived.Key + ".",
			"Trashed pub issue: [TRASHED_PUB_TITLE](/i/" + pubTrashed.ID + ") and " + pubTrashed.Key + ".",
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
			"Colon prefix: Details:/p/" + privPage.ID + " and Details:https://kura.test/w/" + e.ws.Slug + "/p/" + e.p.Key + "/board and See:https://example.com/keep.",
			"Query only: [SECRET_QUERY_PRIV](?issue=" + privIssue.Key + ") and [SECRET_QUERY_VIEW](?view=secret) and [PubQuery](?issue=" + pubIssue.Key + ").",
			"Malformed/nested: [SECRET_BADQUOTE](/p/" + privPage.ID + ` "a "b" c")` + " and [SECRET_NESTED [x](/p/" + privPage.ID + ")](/i/" + privIssue.ID + ") and ![SECRET_BADIMG](" + privImg.URL + ` "a "b" c")` + " and [NestedPub [x](https://example.com)](/i/" + pubIssue.ID + ").",
			"HTML: <a href=\"/p/" + privPage.ID + "\">SECRET_HTML_LINK</a> and <img src=\"&#47;api/v1/files/" + privImg.ID + "\" alt=\"SECRET_HTML_IMG\">.",
			"Ref links: [SECRET_REF_PAGE][rpage] and [rfile][] and [rshort] and ![SECRET_REF_IMG][rimg].",
			"Ref colon in paragraph: [rcolon_page]: more text, [rcolon_file]: file text, [rcolon_issue]: issue text.",
			"- [rcolon_page]: list item text",
			"Ref with code: [SECRET_CODE_REF_PAGE][`rcp`] and [`SECRET_CODE_SHORT_PAGE`] and [SECRET_CODE_REF_FILE][`rcf`] and [`SECRET_CODE_SHORT_FILE`] and [SECRET_CODE_REF_ISSUE][`rci`] and [`SECRET_CODE_SHORT_ISSUE`].",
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
			"[rcolon_page]: /p/" + privPage.ID,
			"[rcolon_file]: " + privFile.URL,
			"[rcolon_issue]: /i/" + privIssue.ID,
			"[`rcp`]: /p/" + privPage.ID,
			"[`SECRET_CODE_SHORT_PAGE`]: /p/" + privPage.ID,
			"[`rcf`]: " + privFile.URL,
			"[`SECRET_CODE_SHORT_FILE`]: " + privFile.URL,
			"[`rci`]: /i/" + privIssue.ID,
			"[`SECRET_CODE_SHORT_ISSUE`]: /i/" + privIssue.ID,
		}, "\n")

		got, err := e.filterTextForVisitor(ctx, q, md, visitorResolver{workspaceID: e.ws.ID})
		e.ok(err)

		for _, forbidden := range []string{
			"SECRET_COMMENT",
			"SECRET_ISSUE_TITLE", privIssue.ID, privIssue.Key,
			"ARCHIVED_PUB_TITLE", pubArchived.ID, pubArchived.Key,
			"TRASHED_PUB_TITLE", pubTrashed.ID, pubTrashed.Key,
			"SECRET_PAGE_TITLE", "SECRET_PAGE_BODY", privPage.ID, "secret-heading",
			"secret-report.pdf", privFile.ID,
			"secret-shot.png", privImg.ID,
			"SECRET_PROFILE", e.owner.UserID,
			"SL_ISSUE", "SL_PAGE", "SL_BOARD", "SL_MISS",
			slPrivIssue.Code, slPrivPage.Code, slBoard.Code,
			"SECRET_CODE_LINK",
			"ENC1", "ENC2", "DOT", "ENT", "BS", "PROTO",
			"SECRET_QUERY_PRIV", "SECRET_QUERY_VIEW",
			"SECRET_BADQUOTE", "SECRET_NESTED", "SECRET_BADIMG",
			"SECRET_HTML_LINK", "SECRET_HTML_IMG",
			"SECRET_REF_PAGE", "SECRET_REF_IMG",
			"SECRET_CODE_REF_PAGE", "SECRET_CODE_SHORT_PAGE",
			"SECRET_CODE_REF_FILE", "SECRET_CODE_SHORT_FILE",
			"SECRET_CODE_REF_ISSUE", "SECRET_CODE_SHORT_ISSUE",
			"[rpage]:", "[rfile]:", "[rshort]:", "[rimg]:",
			"[rcolon_page]:", "[rcolon_file]:", "[rcolon_issue]:",
			"[`rcp`]:", "[`rcf`]:", "[`rci`]:",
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
			// Colon-prefix shortcut ref lines keep ": more text" after the placeholder, not ": /p/...".
			if forbidden == "[rcolon_page]:" || forbidden == "[rcolon_file]:" || forbidden == "[rcolon_issue]:" {
				if strings.Contains(got, forbidden) {
					t.Errorf("visitor text leaked %q:\n%s", forbidden, got)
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
			"Colon prefix: Details:[Sign in to view page](/sign-in) and Details:[Sign in to view](/sign-in) and See:https://example.com/keep.",
			"[PubQuery](/public/" + pubProj.ID + "?issue=" + pubIssue.Key + ").",
			"[NestedPub [x](https://example.com)](/public/" + pubProj.ID + "?issue=" + pubIssue.Key + ").",
			"[Sign in to view page](/sign-in): more text, [Sign in to view file](/sign-in): file text, [Sign in to view issue](/sign-in): issue text.",
			"- [Sign in to view page](/sign-in): list item text",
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

		// Non-link round brackets must be filtered as prose, their label checked as a
		// shortcut reference, and valid link titles filtered as plain text. Use
		// dedicated items whose keys/IDs appear nowhere else in the note so Pass 1a
		// collection inside brackets and titles is verified too.
		parenIssue := e.issue("PAREN_PRIV_ISSUE_TITLE", IssueInput{})
		parenTitleIssue := e.issue("PAREN_LINK_TITLE_ISSUE", IssueInput{})
		parenPage := must(e.CreatePage(ctx, e.owner, spaceID, NewPageInput{Title: "PAREN_PRIV_PAGE_TITLE", Body: ptr("secret")}))(t)
		parenFile := must(e.AddFile(ctx, e.owner, parenIssue.ID, "", "paren-secret.pdf", strings.NewReader("classified")))(t)
		parenPubIssue := must(e.CreateIssue(ctx, e.owner, pubProj.ID, IssueInput{Title: ptr("Paren public")}))(t)
		parenMD := strings.Join([]string{
			"Ref in parens: [see](the page [PAREN_REF_PAGE][prp]) and [see](the file [PAREN_REF_FILE][prf]) and [see](the issue [PAREN_REF_ISSUE][pri]).",
			"Shortcut before parens: [PAREN_SHORT_PAGE](see below) and [PAREN_SHORT_FILE](see below) and [PAREN_SHORT_ISSUE](see below).",
			"Key/URL/HTML in parens: [see](note " + parenIssue.Key + " and https://kura.test/w/" + e.ws.Slug + "/issue/" + parenIssue.Key + " and https://kura.test/w/" + e.ws.Slug + "/issue/" + parenPubIssue.Key + " and <a href=\"/p/" + parenPage.ID + "\">PAREN_HTML_PAGE</a> and <a href=\"" + parenFile.URL + "\">PAREN_HTML_FILE</a> and <a href=\"/i/" + parenIssue.ID + "\">PAREN_HTML_ISSUE</a>).",
			"Valid link title: [docs](https://example.com \"" + parenTitleIssue.Key + " and [PAREN_TITLE_PAGE][prp] and " + parenFile.URL + "\") and [paren title](https://example.com \"a ) " + parenTitleIssue.Key + "\").",
			"List item shortcut before parens:",
			"- [PAREN_SHORT_ISSUE](see below) PAREN_ITEM_REST",
			"",
			"[prp]: /p/" + parenPage.ID,
			"[prf]: " + parenFile.URL,
			"[pri]: /i/" + parenIssue.ID,
			"[PAREN_SHORT_PAGE]: /p/" + parenPage.ID,
			"[PAREN_SHORT_FILE]: " + parenFile.URL,
			"[PAREN_SHORT_ISSUE]: /i/" + parenIssue.ID,
		}, "\n")
		parenGot, err := e.filterTextForVisitor(ctx, q, parenMD, visitorResolver{workspaceID: e.ws.ID})
		e.ok(err)
		for _, hidden := range []string{
			"PAREN_PRIV_ISSUE_TITLE", parenIssue.ID, parenIssue.Key,
			"PAREN_LINK_TITLE_ISSUE", parenTitleIssue.ID, parenTitleIssue.Key,
			"PAREN_PRIV_PAGE_TITLE", parenPage.ID,
			"paren-secret.pdf", parenFile.ID,
			"PAREN_REF_PAGE", "PAREN_REF_FILE", "PAREN_REF_ISSUE",
			"PAREN_SHORT_PAGE", "PAREN_SHORT_FILE", "PAREN_SHORT_ISSUE",
			"PAREN_HTML_PAGE", "PAREN_HTML_FILE", "PAREN_HTML_ISSUE",
			"PAREN_TITLE_PAGE", "PAREN_ITEM_REST",
			"[prp]:", "[prf]:", "[pri]:",
			"/p/", "/i/", "/api/v1/files/",
		} {
			if strings.Contains(parenGot, hidden) {
				t.Errorf("non-link parens / link title leaked %q:\n%s", hidden, parenGot)
			}
		}
		for _, want := range []string{
			"[see](the page [Sign in to view page](/sign-in)) and [see](the file [Sign in to view file](/sign-in)) and [see](the issue [Sign in to view issue](/sign-in)).",
			"Shortcut before parens: [Sign in to view page](/sign-in)(see below) and [Sign in to view file](/sign-in)(see below) and [Sign in to view issue](/sign-in)(see below).",
			"note [Sign in to view issue](/sign-in) and [Sign in to view issue](/sign-in) and /public/" + pubProj.ID + "?issue=" + parenPubIssue.Key + " and [Sign in to view page](/sign-in) and [Sign in to view file](/sign-in) and [Sign in to view issue](/sign-in)",
			`[docs](https://example.com "Sign in to view issue and Sign in to view page and Sign in to view file")`,
			`[paren title](https://example.com "a ) Sign in to view issue")`,
			"- [Sign in to view issue](/sign-in)",
		} {
			if !strings.Contains(parenGot, want) {
				t.Errorf("non-link parens / link title missing %q:\n%s", want, parenGot)
			}
		}
		parenAgain, err := e.filterTextForVisitor(ctx, q, parenGot, visitorResolver{workspaceID: e.ws.ID})
		e.ok(err)
		if parenAgain != parenGot {
			t.Errorf("non-link parens / link title not idempotent:\nfirst:\n%s\nsecond:\n%s", parenGot, parenAgain)
		}

		// Non-ASCII letters after backslash in reference labels and plain text,
		// adjacent unlinked bracket runs, and escaped backslashes before shortcuts.
		bsPage := must(e.CreatePage(ctx, e.owner, spaceID, NewPageInput{Title: "BACKSLASH_PRIV_PAGE", Body: ptr("secret")}))(t)
		bsIssue := e.issue("BACKSLASH_PRIV_ISSUE", IssueInput{})
		bsFile := must(e.AddFile(ctx, e.owner, bsIssue.ID, "", "bs-secret.pdf", strings.NewReader("classified")))(t)
		refEdgeMD := strings.Join([]string{
			"Unicode escape shortcut: [Yedek C:\\Şirket planı].",
			"Unicode escape full ref: [BS_FULL_WORDS][C:\\Şirket].",
			"Plain unicode escape: C:\\Şirket stays intact.",
			"Page adjacent (a): [Fix][API][BS_ADJ_PAGE_A].",
			"Page adjacent (b): [Fix][BS_ADJ_PAGE_B][bspr].",
			"Page escaped backslash (c): \\\\[BS_ESC_PAGE_C].",
			"Page after external ref: [text][bsext][BS_AFTER_EXT_PAGE].",
			"File adjacent (a): [Fix][API][BS_ADJ_FILE_A].",
			"File adjacent (b): [Fix][BS_ADJ_FILE_B][bsfr].",
			"File escaped backslash (c): \\\\[BS_ESC_FILE_C].",
			"File after external ref: [text][bsext][BS_AFTER_EXT_FILE].",
			"Issue adjacent (a): [Fix][API][BS_ADJ_ISSUE_A].",
			"Issue adjacent (b): [Fix][BS_ADJ_ISSUE_B][bsir].",
			"Issue escaped backslash (c): \\\\[BS_ESC_ISSUE_C].",
			"Issue after external ref: [text][bsext][BS_AFTER_EXT_ISSUE].",
			"List item shortcut before undefined bracket:",
			"- [BS_LIST_ISSUE][undef] BS_LIST_REST",
			"- [BS_LIST_PAGE][undef] BS_LIST_KEEP",
			"",
			"[Yedek C:\\Şirket planı]: /p/" + bsPage.ID,
			"[C:\\Şirket]: /p/" + bsPage.ID,
			"[bsext]: https://example.com/ext",
			"[BS_ADJ_PAGE_A]: /p/" + bsPage.ID,
			"[bspr]: /p/" + bsPage.ID,
			"[BS_ESC_PAGE_C]: /p/" + bsPage.ID,
			"[BS_AFTER_EXT_PAGE]: /p/" + bsPage.ID,
			"[BS_ADJ_FILE_A]: " + bsFile.URL,
			"[bsfr]: " + bsFile.URL,
			"[BS_ESC_FILE_C]: " + bsFile.URL,
			"[BS_AFTER_EXT_FILE]: " + bsFile.URL,
			"[BS_ADJ_ISSUE_A]: /i/" + bsIssue.ID,
			"[bsir]: /i/" + bsIssue.ID,
			"[BS_ESC_ISSUE_C]: /i/" + bsIssue.ID,
			"[BS_AFTER_EXT_ISSUE]: /i/" + bsIssue.ID,
			"[BS_LIST_ISSUE]: /i/" + bsIssue.ID,
			"[BS_LIST_PAGE]: /p/" + bsPage.ID,
		}, "\n")
		refEdgeGot, err := e.filterTextForVisitor(ctx, q, refEdgeMD, visitorResolver{workspaceID: e.ws.ID})
		e.ok(err)
		for _, hidden := range []string{
			"BACKSLASH_PRIV_PAGE", bsPage.ID,
			"BACKSLASH_PRIV_ISSUE", bsIssue.ID,
			"bs-secret.pdf", bsFile.ID,
			"BS_FULL_WORDS",
			"BS_ADJ_PAGE_A", "BS_ADJ_PAGE_B", "BS_ESC_PAGE_C", "BS_AFTER_EXT_PAGE",
			"BS_ADJ_FILE_A", "BS_ADJ_FILE_B", "BS_ESC_FILE_C", "BS_AFTER_EXT_FILE",
			"BS_ADJ_ISSUE_A", "BS_ADJ_ISSUE_B", "BS_ESC_ISSUE_C", "BS_AFTER_EXT_ISSUE",
			"BS_LIST_ISSUE", "BS_LIST_REST", "BS_LIST_PAGE",
			"[bspr]:", "[bsfr]:", "[bsir]:",
			"/p/", "/i/", "/api/v1/files/",
			"\uFFFD",
		} {
			if strings.Contains(refEdgeGot, hidden) {
				t.Errorf("unicode backslash / adjacent ref leaked %q:\n%s", hidden, refEdgeGot)
			}
		}
		for _, want := range []string{
			"Unicode escape shortcut: [Sign in to view page](/sign-in).",
			"Unicode escape full ref: [Sign in to view page](/sign-in).",
			"Plain unicode escape: C:\\Şirket stays intact.",
			"Page adjacent (a): [Fix][Sign in to view page](/sign-in).",
			"Page adjacent (b): [Fix][Sign in to view page](/sign-in).",
			"Page escaped backslash (c): \\\\[Sign in to view page](/sign-in).",
			"Page after external ref: [text][bsext][Sign in to view page](/sign-in).",
			"File adjacent (a): [Fix][Sign in to view file](/sign-in).",
			"File adjacent (b): [Fix][Sign in to view file](/sign-in).",
			"File escaped backslash (c): \\\\[Sign in to view file](/sign-in).",
			"File after external ref: [text][bsext][Sign in to view file](/sign-in).",
			"Issue adjacent (a): [Fix][Sign in to view issue](/sign-in).",
			"Issue adjacent (b): [Fix][Sign in to view issue](/sign-in).",
			"Issue escaped backslash (c): \\\\[Sign in to view issue](/sign-in).",
			"Issue after external ref: [text][bsext][Sign in to view issue](/sign-in).",
			"- [Sign in to view issue](/sign-in)\n- [Sign in to view page](/sign-in)[undef] BS_LIST_KEEP",
			"[bsext]: https://example.com/ext",
		} {
			if !strings.Contains(refEdgeGot, want) {
				t.Errorf("unicode backslash / adjacent ref missing %q:\n%s", want, refEdgeGot)
			}
		}
		refEdgeAgain, err := e.filterTextForVisitor(ctx, q, refEdgeGot, visitorResolver{workspaceID: e.ws.ID})
		e.ok(err)
		if refEdgeAgain != refEdgeGot {
			t.Errorf("unicode backslash / adjacent ref not idempotent:\nfirst:\n%s\nsecond:\n%s", refEdgeGot, refEdgeAgain)
		}

		// Idempotence: filtering a second time produces the exact same output.
		again, err := e.filterTextForVisitor(ctx, q, got, visitorResolver{workspaceID: e.ws.ID})
		e.ok(err)
		if again != got {
			t.Errorf("filterTextForVisitor is not idempotent:\nfirst:\n%s\nsecond:\n%s", got, again)
		}
	})
}

func TestFilterTextForVisitorListItems(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		q := e.DB.Q()

		priv := e.issue("PRIV_LIST_TITLE", IssueInput{})
		// Dedicated issues whose keys appear nowhere else in md so leadingCodeIssueKey
		// must collect them from code spans inside link labels.
		privCodeExt := e.issue("PRIV_CODE_EXT_TITLE", IssueInput{})
		privCodeEmph := e.issue("PRIV_CODE_EMPH_TITLE", IssueInput{})
		privCodeInner := e.issue("PRIV_CODE_INNER_TITLE", IssueInput{})
		privCodeRef := e.issue("PRIV_CODE_REF_TITLE", IssueInput{})
		privCodeRefEmph := e.issue("PRIV_CODE_REF_EMPH_TITLE", IssueInput{})
		pubProj := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{
			Name: ptr("PublicList"), Key: ptr("PLIST"), Visibility: ptr("public"),
		}))(t)
		pub := must(e.CreateIssue(ctx, e.owner, pubProj.ID, IssueInput{Title: ptr("PUB_LIST_TITLE")}))(t)
		slPriv := must(e.CreateShortLink(ctx, e.owner, "/i/"+priv.ID))(t)

		md := strings.Join([]string{
			"- " + priv.Key + " PRIV_PLAIN",
			"- [x] " + priv.Key + " PRIV_CHECK",
			"- [ ] **" + priv.Key + "** PRIV_BOLD",
			"- *" + priv.Key + "* PRIV_ITALIC",
			"- ~~" + priv.Key + "~~ PRIV_STRIKE",
			"- [" + priv.Key + "](/i/" + priv.ID + ") PRIV_LINK",
			"- [x] **[" + priv.Key + "](/i/" + priv.ID + ")** PRIV_LINK_BOLD",
			"- [" + priv.Key + "](https://example.com/x) PRIV_EXT_LINK",
			"- [" + priv.Key + "][ri] PRIV_REF_LINK",
			"- [SL](/s/" + slPriv.Code + ") PRIV_SHORT_LINK",
			"- `" + priv.Key + "` PRIV_CODE_KEY",
			"- [`" + privCodeExt.Key + "`](https://github.com/x/y/pull/1) PRIV_CODE_EXT_BODY",
			"- [x] **[`" + privCodeEmph.Key + "`](https://github.com/x/y/pull/2)** PRIV_CODE_EMPH_BODY",
			"- [*`" + privCodeInner.Key + "`*](https://github.com/x/y/pull/3) PRIV_CODE_INNER_BODY",
			"- [`" + privCodeRef.Key + "`][ext] PRIV_CODE_REF_BODY",
			"- [**`" + privCodeRefEmph.Key + "`**][ext] PRIV_CODE_REF_EMPH_BODY",
			"- " + priv.Key + " PRIV_MULTI_1",
			"  PRIV_MULTI_2",
			"- [" + priv.Key + "](/i/" + priv.ID + ` "a "b" c") PRIV_BAD_LINK`,
			"- " + pub.Key + " PUB_LIST_TITLE",
			"- [x] [" + pub.Key + "](/i/" + pub.ID + ") PUB_LINK_TITLE",
			"- SHA-256 Digest stays",
			"",
			"[ri]: /i/" + priv.ID,
			"[ext]: https://example.com/ext",
		}, "\n")

		got, err := e.filterTextForVisitor(ctx, q, md, visitorResolver{workspaceID: e.ws.ID})
		e.ok(err)

		for _, hidden := range []string{
			priv.Key, priv.ID, slPriv.Code,
			privCodeExt.Key, "PRIV_CODE_EXT_TITLE", "PRIV_CODE_EXT_BODY", "pull/1",
			privCodeEmph.Key, "PRIV_CODE_EMPH_TITLE", "PRIV_CODE_EMPH_BODY", "pull/2",
			privCodeInner.Key, "PRIV_CODE_INNER_TITLE", "PRIV_CODE_INNER_BODY", "pull/3",
			privCodeRef.Key, "PRIV_CODE_REF_TITLE", "PRIV_CODE_REF_BODY",
			privCodeRefEmph.Key, "PRIV_CODE_REF_EMPH_TITLE", "PRIV_CODE_REF_EMPH_BODY",
			"PRIV_LIST_TITLE", "PRIV_PLAIN", "PRIV_CHECK", "PRIV_BOLD", "PRIV_ITALIC", "PRIV_STRIKE",
			"PRIV_LINK", "PRIV_LINK_BOLD", "PRIV_EXT_LINK", "PRIV_REF_LINK", "PRIV_SHORT_LINK",
			"PRIV_CODE_KEY", "PRIV_MULTI_1", "PRIV_MULTI_2", "PRIV_BAD_LINK", "[ri]:",
		} {
			if strings.Contains(got, hidden) {
				t.Errorf("list item leaked %q:\n%s", hidden, got)
			}
		}
		for _, want := range []string{
			"- [" + pub.Key + "](/public/" + pubProj.ID + "?issue=" + pub.Key + ") PUB_LIST_TITLE",
			"- [x] [" + pub.Key + "](/public/" + pubProj.ID + "?issue=" + pub.Key + ") PUB_LINK_TITLE",
			"- SHA-256 Digest stays",
			"- [Sign in to view issue](/sign-in)",
			"- [Sign in to view](/sign-in)",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("list item output missing %q:\n%s", want, got)
			}
		}
		// Idempotent.
		again, err := e.filterTextForVisitor(ctx, q, got, visitorResolver{workspaceID: e.ws.ID})
		e.ok(err)
		if again != got {
			t.Errorf("list item filtering not idempotent:\nfirst:\n%s\nsecond:\n%s", got, again)
		}
	})
}

func TestFilterTextForVisitorFormerKeysAndSubpath(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		q := e.DB.Q()

		pubProj := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{
			Name: ptr("PubOne"), Key: ptr("PONE"), Visibility: ptr("public"),
		}))(t)
		privProj := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{
			Name: ptr("PrivOne"), Key: ptr("PRVO"), Visibility: ptr("private"),
		}))(t)

		// Move an issue from private -> public (former key resolves to current public issue URL).
		movedToPub := must(e.CreateIssue(ctx, e.owner, privProj.ID, IssueInput{Title: ptr("Moved to public")}))(t)
		oldPrivKey := movedToPub.Key
		movedPub := must(e.TransferIssue(ctx, e.owner, movedToPub.ID, TransferInput{ProjectID: pubProj.ID}))(t)

		// Move an issue from public -> private (former key stays redacted).
		movedToPriv := must(e.CreateIssue(ctx, e.owner, pubProj.ID, IssueInput{Title: ptr("MOVED_TO_PRIV_SECRET")}))(t)
		oldPubKey := movedToPriv.Key
		must(e.TransferIssue(ctx, e.owner, movedToPriv.ID, TransferInput{ProjectID: privProj.ID}))(t)

		// Rename a public project OLD -> NEW (former key resolves to new public URL).
		renPub := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{
			Name: ptr("RenamedPub"), Key: ptr("RPUB"), Visibility: ptr("public"),
		}))(t)
		renPubIssue := must(e.CreateIssue(ctx, e.owner, renPub.ID, IssueInput{Title: ptr("Renamed public issue")}))(t)
		oldRenPubKey := renPubIssue.Key
		must(e.UpdateProject(ctx, e.owner, renPub.ID, ProjectInput{Key: ptr("RPUBN")}))(t)

		// Rename a private project OLD -> NEW (former key stays redacted).
		renPriv := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{
			Name: ptr("RenamedPriv"), Key: ptr("RPRV"), Visibility: ptr("private"),
		}))(t)
		renPrivIssue := must(e.CreateIssue(ctx, e.owner, renPriv.ID, IssueInput{Title: ptr("REN_PRIV_SECRET")}))(t)
		oldRenPrivKey := renPrivIssue.Key
		must(e.UpdateProject(ctx, e.owner, renPriv.ID, ProjectInput{Key: ptr("RPRVN")}))(t)

		// Another workspace with the same project key PONE (private) must not leak via slug scoping.
		otherWS := must(e.CreateWorkspace(ctx, e.owner, WorkspaceInput{Name: ptr("OtherWS")}))(t)
		otherPriv := must(e.CreateProject(ctx, e.owner, otherWS.ID, ProjectInput{
			Name: ptr("OtherPriv"), Key: ptr("PONE"), Visibility: ptr("private"),
		}))(t)
		otherPrivIssue := must(e.CreateIssue(ctx, e.owner, otherPriv.ID, IssueInput{Title: ptr("OTHER_WS_SECRET")}))(t)

		md := strings.Join([]string{
			"Moved to pub: [now public](/w/" + e.ws.Slug + "/issue/" + oldPrivKey + ") and [via pub](/public/" + pubProj.ID + "?issue=" + oldPrivKey + ").",
			"Moved to priv: [MOVED_TO_PRIV_SECRET](/w/" + e.ws.Slug + "/issue/" + oldPubKey + ") and [MOVED_TO_PRIV_PUB](/public/" + pubProj.ID + "?issue=" + oldPubKey + ").",
			"Renamed pub: [renamed pub](/w/" + e.ws.Slug + "/issue/" + oldRenPubKey + ") and [via ren pub](/public/" + renPub.ID + "?issue=" + oldRenPubKey + ").",
			"Renamed priv: [REN_PRIV_SECRET](/w/" + e.ws.Slug + "/issue/" + oldRenPrivKey + ").",
			"Other ws same key: [OTHER_WS_SECRET](/w/" + otherWS.Slug + "/issue/" + otherPrivIssue.Key + ").",
			"Scoped pub key: [scoped pub](/w/" + e.ws.Slug + "/issue/" + movedPub.Key + ").",
		}, "\n")

		got, err := e.filterTextForVisitor(ctx, q, md, visitorResolver{workspaceID: e.ws.ID})
		e.ok(err)

		for _, hidden := range []string{"MOVED_TO_PRIV_SECRET", "MOVED_TO_PRIV_PUB", oldPubKey, "REN_PRIV_SECRET", oldRenPrivKey, "OTHER_WS_SECRET", otherWS.Slug} {
			if strings.Contains(got, hidden) {
				t.Errorf("former/scoped key leaked %q:\n%s", hidden, got)
			}
		}
		wantPubMovedURL := "/public/" + pubProj.ID + "?issue=" + movedPub.Key
		wantRenPubURL := "/public/" + renPub.ID + "?issue=RPUBN-1"
		for _, want := range []string{
			"[now public](" + wantPubMovedURL + ")",
			"[via pub](" + wantPubMovedURL + ")",
			"[renamed pub](" + wantRenPubURL + ")",
			"[via ren pub](" + wantRenPubURL + ")",
			"[scoped pub](" + wantPubMovedURL + ")",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("missing %q:\n%s", want, got)
			}
		}

		// BaseURL with a path prefix (/kura).
		origBase := e.Cfg.BaseURL
		e.Cfg.BaseURL = "http://kura.test/kura"
		t.Cleanup(func() { e.Cfg.BaseURL = origBase })

		privPage := must(e.CreatePage(ctx, e.owner, e.space(privProj.ID), NewPageInput{Title: "SUBPATH_PAGE", Body: ptr("secret")}))(t)
		subMD := strings.Join([]string{
			"Full: [SUB_FULL](http://kura.test/kura/p/" + privPage.ID + ")",
			"Bare full: http://kura.test/kura/i/" + movedToPriv.ID + ".",
			"Bare path: /kura/p/" + privPage.ID + ".",
			"Proto: [SUB_PROTO](//kura.test/kura/p/" + privPage.ID + ").",
			"Other path stays: [OTHER_PATH](http://kura.test/other/p/" + privPage.ID + ").",
		}, "\n")
		subGot, err := e.filterTextForVisitor(ctx, q, subMD, visitorResolver{workspaceID: e.ws.ID})
		e.ok(err)
		for _, hidden := range []string{"SUB_FULL", "SUB_PROTO", movedToPriv.ID, "/kura/p/"} {
			if strings.Contains(subGot, hidden) {
				t.Errorf("subpath BaseURL leaked %q:\n%s", hidden, subGot)
			}
		}
		if !strings.Contains(subGot, "[OTHER_PATH](http://kura.test/other/p/"+privPage.ID+")") {
			t.Errorf("subpath BaseURL mistakenly redacted unrelated path:\n%s", subGot)
		}
	})
}

// Mirrors internal/refs TestLinksThatNeverEnd: adversarial inputs up to 500 KB
// must finish in linear time without quadratic rescanning.
func TestFilterTextForVisitorNeverEnds(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		q := e.DB.Q()
		vr := visitorResolver{workspaceID: e.ws.ID}
		const maxCaseTime = 10 * time.Second
		run := func(name, md string) {
			t.Helper()
			start := time.Now()
			if _, err := e.filterTextForVisitor(ctx, q, md, vr); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if d := time.Since(start); d > maxCaseTime {
				t.Fatalf("%s (%d bytes) took %s, limit %s", name, len(md), d, maxCaseTime)
			}
		}
		for _, part := range []string{
			"[", "![", "[a][", "](", "[a](", "<", `<a href="/p/x">`, `[a](b "`, `[a](<b`, `[a](b (`,
		} {
			run("repeat "+part, strings.Repeat(part, 200_000/len(part)))
		}
		nested := strings.Repeat("[", 100_000) + strings.Repeat("]", 100_000)
		run("nested brackets", nested)
		run("nested brackets with def", nested+"\n\n[r]: /p/missing")

		// 500 KB: long redacted definition label (160 KB) + nested brackets paragraph.
		longDef := "[" + strings.Repeat("a", 160_000) + "]: /p/x\n\n"
		rem := (500_000 - len(longDef)) / 2
		run("long redacted def with nested brackets", longDef+strings.Repeat("[", rem)+strings.Repeat("]", rem))

		// 500 KB: long external definition label (160 KB) + nested brackets paragraph.
		longExtDef := "[" + strings.Repeat("b", 160_000) + "]: https://example.com/ext\n\n"
		remExt := (500_000 - len(longExtDef)) / 2
		run("long external def with nested brackets", longExtDef+strings.Repeat("[", remExt)+strings.Repeat("]", remExt))

		// 500 KB: single non-list line of repeated redacted issue links.
		run("repeated redacted issue links", strings.Repeat("[](/i/x)", 500_000/len("[](/i/x)")))
	})
}
