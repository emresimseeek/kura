package confluence_test

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/confluence"
	"github.com/emresimseeek/kura/internal/confluence/confluencetest"
	"github.com/emresimseeek/kura/internal/outbound"
)

type stubResolver struct {
	addrs map[string][]netip.Addr
}

func (r stubResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	return r.addrs[host], nil
}

func testToken(label string) string {
	return "fake-" + label + "-0123456789"
}

func intPtr(v int) *int { return &v }

func TestAddressPolicyAndMetadata(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"username":"alice","displayName":"Alice"}`))
	}))
	defer srv.Close()
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	allowedHP := net.JoinHostPort("127.0.0.1", port)

	// Private literal refused without KURA_IMPORT_PRIVATE_HOSTS.
	_, err := confluence.New(confluence.Options{
		Kind:    confluence.KindServer,
		BaseURL: srv.URL,
		Token:   testToken("srv"),
	})
	if confluence.KindOf(err) != confluence.ErrBlocked || !errors.Is(err, outbound.ErrBlockedAddress) {
		t.Fatalf("private literal without setting: err = %v", err)
	}
	wantMsg := err.Error()
	if !strings.Contains(wantMsg, "KURA_IMPORT_PRIVATE_HOSTS") {
		t.Fatalf("refusal does not name KURA_IMPORT_PRIVATE_HOSTS: %q", wantMsg)
	}

	// Hostname resolving to private IP gets the exact same refusal.
	privateDNS, err := confluence.New(confluence.Options{
		Kind:    confluence.KindServer,
		BaseURL: "https://wiki.example.com",
		Token:   testToken("srv"),
		Policy: outbound.Policy{
			Resolver: stubResolver{addrs: map[string][]netip.Addr{
				"wiki.example.com": {netip.MustParseAddr("10.0.4.7")},
			}},
		},
	})
	if err != nil {
		t.Fatalf("New for public hostname failed: %v", err)
	}
	if _, err := privateDNS.Myself(context.Background()); confluence.KindOf(err) != confluence.ErrBlocked || err.Error() != wantMsg {
		t.Fatalf("private DNS refusal = %v, want %q", err, wantMsg)
	}

	// Metadata addresses remain refused even when explicitly listed.
	for _, metaIP := range []string{"169.254.169.254", "168.63.129.16", "100.100.100.200", "fe80::1", "fd00:ec2::254"} {
		hp := net.JoinHostPort(metaIP, "80")
		_, err := confluence.New(confluence.Options{
			Kind:    confluence.KindServer,
			BaseURL: "http://" + hp,
			Token:   testToken("srv"),
			Policy:  outbound.Policy{AllowedPrivateHosts: []string{hp}},
		})
		if confluence.KindOf(err) != confluence.ErrBlocked || err.Error() != wantMsg {
			t.Errorf("metadata literal %s: err = %v, want %q", metaIP, err, wantMsg)
		}

		c, err := confluence.New(confluence.Options{
			Kind:    confluence.KindServer,
			BaseURL: "http://meta.internal:80",
			Token:   testToken("srv"),
			Policy: outbound.Policy{
				AllowedPrivateHosts: []string{"meta.internal:80"},
				Resolver: stubResolver{addrs: map[string][]netip.Addr{
					"meta.internal": {netip.MustParseAddr(metaIP)},
				}},
			},
		})
		if err != nil {
			t.Fatalf("New for meta.internal failed: %v", err)
		}
		if _, err := c.Myself(context.Background()); confluence.KindOf(err) != confluence.ErrBlocked || err.Error() != wantMsg {
			t.Errorf("metadata DNS %s: err = %v, want %q", metaIP, err, wantMsg)
		}
	}

	// Allowed exact host:port reaches the server over plain http.
	okClient, err := confluence.New(confluence.Options{
		Kind:    confluence.KindServer,
		BaseURL: srv.URL,
		Token:   testToken("srv"),
		Policy:  outbound.Policy{AllowedPrivateHosts: []string{allowedHP}},
	})
	if err != nil {
		t.Fatalf("New for allowed host failed: %v", err)
	}
	me, err := okClient.Myself(context.Background())
	if err != nil || me.DisplayName != "Alice" {
		t.Fatalf("Myself on allowed host = %+v, %v", me, err)
	}

	// Cloud base URL normalizes /wiki and validates Atlassian gateway paths.
	gw, err := confluence.New(confluence.Options{
		Kind:    confluence.KindCloud,
		BaseURL: "https://api.atlassian.com/ex/confluence/cloud-123",
		Email:   "importer@example.com",
		Token:   testToken("cloud"),
	})
	if err != nil {
		t.Fatalf("valid Cloud gateway URL failed: %v", err)
	}
	if gw.BaseURL() != "https://api.atlassian.com/ex/confluence/cloud-123/wiki" {
		t.Fatalf("gateway BaseURL = %q", gw.BaseURL())
	}
	for _, bad := range []string{
		"https://api.atlassian.com/ex/jira/cloud-123",
		"https://api.atlassian.com/ex/confluence/",
		"https://api.atlassian.com/ex/confluence/a/b",
	} {
		if _, err := confluence.New(confluence.Options{
			Kind:    confluence.KindCloud,
			BaseURL: bad,
			Email:   "importer@example.com",
			Token:   testToken("cloud"),
		}); confluence.KindOf(err) != confluence.ErrBadResponse {
			t.Errorf("bad gateway URL %q: err = %v", bad, err)
		}
	}
}

func TestRedirectToOtherHostNeverGetsToken(t *testing.T) {
	for _, kind := range []confluence.Kind{confluence.KindCloud, confluence.KindServer} {
		t.Run(string(kind), func(t *testing.T) {
			var otherHits atomic.Int64
			other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				otherHits.Add(1)
				if r.Header.Get("Authorization") != "" {
					t.Errorf("other host received Authorization header")
				}
				w.WriteHeader(http.StatusOK)
			}))
			defer other.Close()

			fake := confluencetest.New(kind)
			fake.AddSpace(&confluencetest.FakeSpace{ID: "1", Key: "DOCS", Name: "Docs"})
			fake.AddPage(&confluencetest.FakePage{
				ID:       "10",
				SpaceID:  "1",
				SpaceKey: "DOCS",
				Title:    "Spec",
				Attachments: []confluencetest.FakeAttachment{
					{Meta: confluence.Attachment{ID: "att1", PageID: "10", Title: "doc.pdf", Size: 5}, Data: []byte("hello")},
				},
			})

			c, err := fake.Client()
			if err != nil {
				t.Fatal(err)
			}

			// Redirect on JSON read.
			fake.QueueFault(confluencetest.Fault{
				Status:   http.StatusFound,
				Location: other.URL + "/steal",
			})
			_, err = c.Page(context.Background(), "10", false)
			if confluence.KindOf(err) != confluence.ErrRedirect {
				t.Fatalf("JSON redirect: got %v, want ErrRedirect", err)
			}

			// Redirect on attachment download.
			fake.QueueFault(confluencetest.Fault{
				Status:   http.StatusFound,
				Location: other.URL + "/file",
			})
			var buf bytes.Buffer
			_, err = c.DownloadAttachment(context.Background(), confluence.Attachment{
				ID:           "att1",
				PageID:       "10",
				Title:        "doc.pdf",
				Size:         5,
				DownloadLink: "/download/attachments/10/doc.pdf?version=1",
			}, 1024, &buf)
			if confluence.KindOf(err) != confluence.ErrRedirect {
				t.Fatalf("download redirect: got %v, want ErrRedirect", err)
			}
			if otherHits.Load() != 0 {
				t.Fatalf("redirect target received %d requests, want 0", otherHits.Load())
			}
		})
	}
}

func TestCloudAndServerPagingTreeRestrictionsAndContent(t *testing.T) {
	t.Run("cloud", func(t *testing.T) {
		fake := confluencetest.New(confluence.KindCloud)
		fake.SetPageSize(2)
		fake.AddUser(confluence.User{AccountID: "u1", DisplayName: "Ada Lovelace", Email: "ada@example.com"})
		fake.AddUser(confluence.User{AccountID: "u2", DisplayName: "Grace Hopper", Email: "grace@example.com"})
		fake.AddSpace(&confluencetest.FakeSpace{ID: "100", Key: "DOCS", Name: "Docs", Description: "Team wiki", HomepageID: "1"})
		fake.AddSpace(&confluencetest.FakeSpace{ID: "101", Key: "OPS", Name: "Ops"})
		fake.AddSpace(&confluencetest.FakeSpace{ID: "102", Key: "PRIV", Name: "Private", Unreadable: true})
		fake.AddSpace(&confluencetest.FakeSpace{ID: "103", Key: "NOREAD", Name: "NoRead", CloudOperations: []string{"export"}})

		fake.AddContainer(&confluencetest.FakeContainer{ID: "f-secret", Type: "folder", State: confluence.RestrictionView})
		fake.AddContainer(&confluencetest.FakeContainer{ID: "f-child", Type: "folder", ParentID: "f-secret", ParentType: "folder", State: confluence.RestrictionOpen})

		fake.AddPage(&confluencetest.FakePage{
			ID: "1", SpaceID: "100", SpaceKey: "DOCS", Title: "Home", Position: intPtr(2),
			Author: confluence.User{AccountID: "u1"}, VersionAuthor: confluence.User{AccountID: "u2"},
			CreatedAt: "2026-01-01T10:00:00Z", UpdatedAt: "2026-01-02T12:00:00Z", VersionNumber: 3,
			BodyStorage: "<p>Welcome</p>",
			Labels: []confluence.Label{
				{ID: "l1", Prefix: "global", Name: "intro"},
				{ID: "l2", Prefix: "global", Name: "home"},
				{ID: "l3", Prefix: "global", Name: "guide"},
			},
			Attachments: []confluencetest.FakeAttachment{
				{Meta: confluence.Attachment{ID: "a1", Title: "one.txt", MediaType: "text/plain", Size: 5}, Data: []byte("hello")},
				{Meta: confluence.Attachment{ID: "a2", Title: "two.txt", MediaType: "text/plain", Size: 5}, Data: []byte("world")},
				{Meta: confluence.Attachment{ID: "a3", Title: "three.txt", MediaType: "text/plain", Size: 5}, Data: []byte("three")},
			},
		})
		fake.AddPage(&confluencetest.FakePage{
			ID: "2", SpaceID: "100", SpaceKey: "DOCS", Title: "Alpha", Position: intPtr(1),
			RestrictionState: confluence.RestrictionEdit, // Edit-only restriction stays!
		})
		fake.AddPage(&confluencetest.FakePage{
			ID: "3", SpaceID: "100", SpaceKey: "DOCS", Title: "Secret", ParentID: "1", ParentType: "page", Position: intPtr(1),
			RestrictionState: confluence.RestrictionView,
		})
		fake.AddPage(&confluencetest.FakePage{
			ID: "4", SpaceID: "100", SpaceKey: "DOCS", Title: "ChildOfSecret", ParentID: "3", ParentType: "page", Position: intPtr(1),
			RestrictionState: confluence.RestrictionOpen,
		})
		fake.AddPage(&confluencetest.FakePage{
			ID: "5", SpaceID: "100", SpaceKey: "DOCS", Title: "InSecretFolder", ParentID: "f-child", ParentType: "folder", Position: intPtr(3),
			RestrictionState: confluence.RestrictionOpen,
		})
		fake.AddPage(&confluencetest.FakePage{
			ID: "6", SpaceID: "100", SpaceKey: "DOCS", Title: "NoRestrictInfo", ParentID: "1", ParentType: "page",
			RestrictionFail: http.StatusNotFound,
		})
		fake.AddPage(&confluencetest.FakePage{
			ID: "7", SpaceID: "100", SpaceKey: "DOCS", Title: "OpenChild", ParentID: "1", ParentType: "page", Position: intPtr(2),
			BodyStorage: "<p>Child body</p>",
		})
		fake.AddPage(&confluencetest.FakePage{
			ID: "8", SpaceID: "100", SpaceKey: "DOCS", Title: "HiddenPage", Unreadable: true,
		})

		c, err := fake.Client()
		if err != nil {
			t.Fatal(err)
		}
		ctx := context.Background()

		// Unreadable space and space lacking read op are named as unreadable.
		if _, skip, err := c.CheckSpaceAccess(ctx, "PRIV"); err != nil || skip == nil || skip.Reason != confluence.SkipUnreadable {
			t.Fatalf("PRIV CheckSpaceAccess = %+v, %v", skip, err)
		}
		if _, skip, err := c.CheckSpaceAccess(ctx, "NOREAD"); err != nil || skip == nil || skip.Reason != confluence.SkipUnreadable {
			t.Fatalf("NOREAD CheckSpaceAccess = %+v, %v", skip, err)
		}
		space, skip, err := c.CheckSpaceAccess(ctx, "DOCS")
		if err != nil || skip != nil || space.ID != "100" {
			t.Fatalf("DOCS CheckSpaceAccess = %+v, %+v, %v", space, skip, err)
		}

		// Spaces paging (page size 2 across 3 visible spaces).
		var spaceKeys []string
		var cur confluence.Cursor
		for {
			sp, err := c.ListSpacesPage(ctx, confluence.SpaceRequest{PageSize: 2, Cursor: cur})
			if err != nil {
				t.Fatal(err)
			}
			for _, s := range sp.Spaces {
				spaceKeys = append(spaceKeys, s.Key)
			}
			if sp.IsLast {
				break
			}
			cur = sp.Next
		}
		if !slices.Equal(spaceKeys, []string{"DOCS", "OPS", "NOREAD"}) {
			t.Fatalf("spaceKeys = %v", spaceKeys)
		}

		// Dry-run count without reading page bodies.
		fake.ResetCalls()
		cnt, err := c.CountPages(ctx, "DOCS")
		if err != nil || !cnt.HasTotal || !cnt.Exact || cnt.Total != 7 {
			t.Fatalf("CountPages = %+v, %v", cnt, err)
		}
		for _, call := range fake.Calls() {
			if strings.Contains(call.RawQuery, "body-format") {
				t.Fatalf("CountPages fetched body: %+v", call)
			}
		}

		// When v1 CQL search is unavailable on Cloud, HasTotal is false.
		fake.SetDisableCQLSearch(true)
		cnt, err = c.CountPages(ctx, "DOCS")
		if err != nil || cnt.HasTotal {
			t.Fatalf("disabled CountPages = %+v, %v", cnt, err)
		}
		fake.SetDisableCQLSearch(false)

		// Unreadable page returns ErrNotFound.
		if _, err := c.Page(ctx, "8", true); confluence.KindOf(err) != confluence.ErrNotFound {
			t.Fatalf("unreadable page err = %v, want ErrNotFound", err)
		}

		// Page tree: ordered, edit-restricted kept, view-restricted (direct, inherited from page, inherited from folder) and unknown skipped.
		tree, err := c.PageTree(ctx, space, confluence.PageTreeOptions{IncludeBody: false, PageSize: 2})
		if err != nil {
			t.Fatal(err)
		}
		if !tree.OlderVersionsSkipped {
			t.Fatalf("expected OlderVersionsSkipped = true")
		}
		var gotOrder []string
		for _, p := range tree.Pages {
			gotOrder = append(gotOrder, string(p.ID))
		}
		if !slices.Equal(gotOrder, []string{"2", "1", "7"}) {
			t.Fatalf("tree order = %v, want [2 1 7]", gotOrder)
		}
		skipReasons := map[string]confluence.SkippedReason{}
		for _, sk := range tree.Skipped {
			skipReasons[string(sk.ID)] = sk.Reason
		}
		if skipReasons["3"] != confluence.SkipViewRestricted ||
			skipReasons["4"] != confluence.SkipViewRestricted ||
			skipReasons["5"] != confluence.SkipViewRestricted ||
			skipReasons["6"] != confluence.SkipRestrictionUnknown {
			t.Fatalf("unexpected skipped reasons: %+v", tree.Skipped)
		}

		// Single page storage body, author IDs, dates, labels, attachments, and bulk user lookup.
		pg, err := c.Page(ctx, "1", true)
		if err != nil || pg.BodyStorage != "<p>Welcome</p>" || pg.AuthorID != "u1" || pg.Version.AuthorID != "u2" || pg.Version.Number != 3 {
			t.Fatalf("Page(1) = %+v, %v", pg, err)
		}
		users, err := c.UsersBulk(ctx, []string{"u1", "u2", "u1"})
		if err != nil || users["u1"].DisplayName != "Ada Lovelace" || users["u2"].Email != "grace@example.com" {
			t.Fatalf("UsersBulk = %+v, %v", users, err)
		}
		labels, err := c.AllPageLabels(ctx, "1")
		if err != nil || len(labels) != 3 {
			t.Fatalf("AllPageLabels = %+v, %v", labels, err)
		}
		atts, err := c.AllPageAttachments(ctx, "1")
		if err != nil || len(atts) != 3 {
			t.Fatalf("AllPageAttachments = %+v, %v", atts, err)
		}
		var buf bytes.Buffer
		n, err := c.DownloadAttachment(ctx, atts[0], 10, &buf)
		if err != nil || n != 5 || buf.String() != "hello" {
			t.Fatalf("DownloadAttachment = %d, %q, %v", n, buf.String(), err)
		}

		// Direct child pages listing preserves childPosition across pages.
		var kids []confluence.ChildPage
		var childCur confluence.Cursor
		for {
			kp, err := c.ListChildPagesPage(ctx, "1", confluence.PageCursorRequest{PageSize: 10, Cursor: childCur})
			if err != nil {
				t.Fatalf("ListChildPagesPage failed: %v", err)
			}
			kids = append(kids, kp.Children...)
			if kp.IsLast {
				break
			}
			childCur = kp.Next
		}
		if len(kids) != 3 || kids[0].Position == nil || *kids[0].Position != 1 {
			t.Fatalf("ListChildPagesPage = %+v", kids)
		}
	})

	t.Run("server", func(t *testing.T) {
		fake := confluencetest.New(confluence.KindServer)
		fake.SetBasePath("/confluence")
		fake.SetBaseURL("https://confluence.example.internal/confluence")
		fake.SetPageSize(2)
		fake.AddSpace(&confluencetest.FakeSpace{ID: "10", Key: "ENG", Name: "Engineering", HomepageID: "20"})
		fake.AddPage(&confluencetest.FakePage{
			ID: "20", SpaceID: "10", SpaceKey: "ENG", Title: "Home", Position: intPtr(1),
			Author:        confluence.User{Username: "ada", UserKey: "k-ada", DisplayName: "Ada", Email: "ada@example.internal"},
			VersionAuthor: confluence.User{Username: "grace", UserKey: "k-grace", DisplayName: "Grace"},
			CreatedAt:     "2026-02-01T08:00:00Z", UpdatedAt: "2026-02-02T09:00:00Z", VersionNumber: 2,
			BodyStorage: "<p>Home body</p>",
			Labels: []confluence.Label{
				{ID: "l1", Prefix: "global", Name: "eng"},
				{ID: "l2", Prefix: "global", Name: "docs"},
				{ID: "l3", Prefix: "global", Name: "v1"},
			},
			Attachments: []confluencetest.FakeAttachment{
				{Meta: confluence.Attachment{ID: "a1", Title: "spec.txt", MediaType: "text/plain", Size: 4}, Data: []byte("spec")},
			},
		})
		fake.AddPage(&confluencetest.FakePage{
			ID: "21", SpaceID: "10", SpaceKey: "ENG", Title: "Beta", ParentID: "20", Ancestors: []string{"20"}, Position: nil, // "none"
		})
		fake.AddPage(&confluencetest.FakePage{
			ID: "22", SpaceID: "10", SpaceKey: "ENG", Title: "Alpha", ParentID: "20", Ancestors: []string{"20"}, Position: intPtr(1),
			ServerEditUsers: []string{"ada"}, // Edit-only restriction stays!
		})
		fake.AddPage(&confluencetest.FakePage{
			ID: "23", SpaceID: "10", SpaceKey: "ENG", Title: "Restricted", ParentID: "20", Ancestors: []string{"20"}, Position: intPtr(2),
			ServerReadGroups: []string{"sec-team"},
		})
		fake.AddPage(&confluencetest.FakePage{
			ID: "24", SpaceID: "10", SpaceKey: "ENG", Title: "Inherited", ParentID: "23", Ancestors: []string{"20", "23"}, Position: intPtr(1),
			ServerReadGroups: []string{"sec-team"}, ServerRestrictionSource: "23",
		})

		c, err := fake.Client()
		if err != nil {
			t.Fatal(err)
		}
		ctx := context.Background()

		sp, skip, err := c.CheckSpaceAccess(ctx, "ENG")
		if err != nil || skip != nil || sp.HomepageID != "20" {
			t.Fatalf("ENG CheckSpaceAccess = %+v, %+v, %v", sp, skip, err)
		}
		cnt, err := c.CountPages(ctx, "ENG")
		if err != nil || !cnt.HasTotal || cnt.Total != 5 {
			t.Fatalf("CountPages = %+v, %v", cnt, err)
		}

		// Test relevantViewRestrictions results format and wrapped format.
		for _, format := range []string{"results", "wrapped"} {
			fake.SetServerRestrictionFormat(format)
			tree, err := c.PageTree(ctx, sp, confluence.PageTreeOptions{PageSize: 2})
			if err != nil {
				t.Fatalf("format %s PageTree error: %v", format, err)
			}
			var ids []string
			for _, p := range tree.Pages {
				ids = append(ids, string(p.ID))
			}
			// Positioned child 22 comes before unset ("none") child 21.
			if !slices.Equal(ids, []string{"20", "22", "21"}) {
				t.Fatalf("format %s order = %v, want [20 22 21]", format, ids)
			}
			if len(tree.Skipped) != 2 {
				t.Fatalf("format %s skipped = %+v, want 2", format, tree.Skipped)
			}
		}

		// Fallback to byOperation/read with tree propagation when relevantViewRestrictions returns 404.
		fake.SetServerRestrictionFormat("")
		fake.SetNoRelevantViewRestrictions(true)
		tree, err := c.PageTree(ctx, sp, confluence.PageTreeOptions{PageSize: 2})
		if err != nil {
			t.Fatalf("fallback PageTree error: %v", err)
		}
		if len(tree.Pages) != 3 || len(tree.Skipped) != 2 {
			t.Fatalf("fallback tree pages=%d skipped=%+v", len(tree.Pages), tree.Skipped)
		}

		pg, err := c.Page(ctx, "20", true)
		if err != nil || pg.BodyStorage != "<p>Home body</p>" || pg.Author == nil || pg.Author.DisplayName != "Ada" || pg.Version.Author == nil || pg.Version.Author.DisplayName != "Grace" {
			t.Fatalf("Server Page(20) = %+v, %v", pg, err)
		}
		labels, err := c.AllPageLabels(ctx, "20")
		if err != nil || len(labels) != 3 {
			t.Fatalf("Server labels = %+v, %v", labels, err)
		}
		atts, err := c.AllPageAttachments(ctx, "20")
		if err != nil || len(atts) != 1 {
			t.Fatalf("Server attachments = %+v, %v", atts, err)
		}
		var buf bytes.Buffer
		if n, err := c.DownloadAttachment(ctx, atts[0], 10, &buf); err != nil || n != 4 || buf.String() != "spec" {
			t.Fatalf("Server DownloadAttachment = %d, %q, %v", n, buf.String(), err)
		}

		// Context-prefixed download link also works; wrong prefix is blocked.
		ctxAtt := atts[0]
		ctxAtt.DownloadLink = "/confluence/download/attachments/20/spec.txt?version=1"
		buf.Reset()
		if n, err := c.DownloadAttachment(ctx, ctxAtt, 10, &buf); err != nil || n != 4 {
			t.Fatalf("context-prefixed download = %d, %v", n, err)
		}
	})
}

func TestLimitsAndTokenSecrecy(t *testing.T) {
	fake := confluencetest.New(confluence.KindCloud)
	tok := fake.Token()
	fake.AddSpace(&confluencetest.FakeSpace{ID: "1", Key: "DOCS", Name: "Docs"})
	fake.AddPage(&confluencetest.FakePage{
		ID: "10", SpaceID: "1", SpaceKey: "DOCS", Title: "Big",
		BodyStorage: strings.Repeat("x", 2048),
		Attachments: []confluencetest.FakeAttachment{
			{Meta: confluence.Attachment{ID: "a1", Title: "huge.bin", Size: 500}, Data: bytes.Repeat([]byte("a"), 500)},
			{Meta: confluence.Attachment{ID: "a2", Title: "lying.bin", Size: 10}, Data: bytes.Repeat([]byte("b"), 200)},
		},
	})

	c, err := fake.Client(func(o *confluence.Options) {
		o.MaxAnswerBytes = 256
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// Oversized JSON response returns ErrTooLarge.
	if _, err := c.Page(ctx, "10", true); confluence.KindOf(err) != confluence.ErrTooLarge {
		t.Fatalf("oversized JSON err = %v, want ErrTooLarge", err)
	}

	// Declared oversized file rejected upfront with zero HTTP calls.
	fake.ResetCalls()
	var buf bytes.Buffer
	_, err = c.DownloadAttachment(ctx, confluence.Attachment{
		ID: "a1", PageID: "10", Title: "huge.bin", Size: 500,
		DownloadLink: "/download/attachments/10/huge.bin",
	}, 100, &buf)
	if confluence.KindOf(err) != confluence.ErrTooLarge || len(fake.Calls()) != 0 {
		t.Fatalf("declared oversized: err=%v calls=%d", err, len(fake.Calls()))
	}

	// File lying about its size is aborted while streaming.
	_, err = c.DownloadAttachment(ctx, confluence.Attachment{
		ID: "a2", PageID: "10", Title: "lying.bin", Size: 10,
		DownloadLink: "/download/attachments/10/lying.bin",
	}, 100, &buf)
	if confluence.KindOf(err) != confluence.ErrTooLarge {
		t.Fatalf("streaming oversized: err=%v, want ErrTooLarge", err)
	}

	// File matching exact maxBytes succeeds.
	buf.Reset()
	if n, err := c.DownloadAttachment(ctx, confluence.Attachment{
		ID: "a1", PageID: "10", Title: "huge.bin", Size: 500,
		DownloadLink: "/download/attachments/10/huge.bin",
	}, 500, &buf); err != nil || n != 500 {
		t.Fatalf("exact maxBytes download: n=%d err=%v", n, err)
	}

	// Cross-origin, scheme-relative, dot-segment, and wrong-prefix download URLs are blocked.
	for _, bad := range []string{
		"https://evil.example.com/wiki/download/attachments/10/a.txt",
		"//evil.example.com/wiki/download/attachments/10/a.txt",
		"https://team.example.atlassian.net/other/file.txt",
		"/download/../secret",
	} {
		fake.ResetCalls()
		_, err = c.DownloadAttachment(ctx, confluence.Attachment{
			ID: "a1", PageID: "10", Title: "bad.txt", Size: 1, DownloadLink: bad,
		}, 100, &buf)
		if confluence.KindOf(err) != confluence.ErrBlocked || len(fake.Calls()) != 0 {
			t.Errorf("bad download link %q: err=%v calls=%d", bad, err, len(fake.Calls()))
		}
	}

	c2, err := fake.Client()
	if err != nil {
		t.Fatal(err)
	}

	// Cross-origin pagination link is refused on Cloud.
	fake.SetOverrideNextLink("https://evil.example.com/wiki/api/v2/spaces?cursor=x")
	if _, err := c2.ListSpacesPage(ctx, confluence.SpaceRequest{}); confluence.KindOf(err) != confluence.ErrBlocked {
		t.Fatalf("cross-origin pagination link: err=%v, want ErrBlocked", err)
	}
	fake.SetOverrideNextLink("")

	// Repeated cursor stops collection instead of looping forever.
	fake.AddSpace(&confluencetest.FakeSpace{ID: "2", Key: "B", Name: "B"})
	fake.AddSpace(&confluencetest.FakeSpace{ID: "3", Key: "C", Name: "C"})
	fake.AddPage(&confluencetest.FakePage{ID: "11", SpaceID: "1", SpaceKey: "DOCS", Title: "P2"})
	fake.AddPage(&confluencetest.FakePage{ID: "12", SpaceID: "1", SpaceKey: "DOCS", Title: "P3"})
	fake.SetPageSize(1)
	fake.SetRepeatCursor(true)
	tree, err := c2.PageTree(ctx, confluence.Space{ID: "1", Key: "DOCS"}, confluence.PageTreeOptions{PageSize: 1})
	if err != nil || len(tree.Pages) != 2 {
		t.Fatalf("repeated cursor PageTree: pages=%d err=%v", len(tree.Pages), err)
	}
	fake.SetRepeatCursor(false)

	// 429 inline wait via Retry-After seconds.
	fake.ResetCalls()
	fake.QueueFault(confluencetest.Fault{Status: http.StatusTooManyRequests, RetryAfter: "3"})
	if _, err := c2.Myself(ctx); err != nil {
		t.Fatalf("inline Retry-After failed: %v", err)
	}
	if !slices.Equal(fake.Sleeps(), []time.Duration{3 * time.Second}) {
		t.Fatalf("sleeps = %v, want [3s]", fake.Sleeps())
	}

	// X-RateLimit-NearLimit: true pauses 1s before the next request.
	fake.ResetCalls()
	fake.SetNearLimit(true)
	if _, err := c2.Myself(ctx); err != nil {
		t.Fatalf("first near-limit call failed: %v", err)
	}
	fake.SetNearLimit(false)
	if _, err := c2.Myself(ctx); err != nil {
		t.Fatalf("second near-limit call failed: %v", err)
	}
	if !slices.Equal(fake.Sleeps(), []time.Duration{time.Second}) {
		t.Fatalf("near-limit sleeps = %v, want [1s]", fake.Sleeps())
	}

	// Retry-After as HTTP-date beyond 60s returns ErrWait with WaitUntil.
	fake.ResetCalls()
	future := fake.Now().Add(2 * time.Minute).UTC().Format(http.TimeFormat)
	fake.QueueFault(confluencetest.Fault{Status: http.StatusServiceUnavailable, RetryAfter: future})
	_, err = c2.Myself(ctx)
	if confluence.KindOf(err) != confluence.ErrWait || confluence.WaitUntilOf(err).Sub(fake.Now()) < 119*time.Second {
		t.Fatalf("HTTP-date ErrWait: err=%v waitUntil=%v", err, confluence.WaitUntilOf(err))
	}

	// Missing Retry-After: 4 retries (2s, 4s, 8s, 16s) then ErrWait (5m).
	fake.ResetCalls()
	for range 5 {
		fake.QueueFault(confluencetest.Fault{Status: http.StatusTooManyRequests})
	}
	_, err = c2.Myself(ctx)
	if confluence.KindOf(err) != confluence.ErrWait || confluence.WaitUntilOf(err).Sub(fake.Now()) != confluence.FallbackWait {
		t.Fatalf("backoff ErrWait: err=%v", err)
	}
	wantSleeps := []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second}
	if !slices.Equal(fake.Sleeps(), wantSleeps) {
		t.Fatalf("backoff sleeps = %v, want %v", fake.Sleeps(), wantSleeps)
	}

	// 401 and 403 stop immediately without retrying and never expose the token.
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		fake.ResetCalls()
		fake.QueueFault(confluencetest.Fault{Status: status, Body: "bad token " + tok + " secret"})
		_, err = c2.Myself(ctx)
		if confluence.KindOf(err) != confluence.ErrAuth || len(fake.Calls()) != 1 {
			t.Fatalf("status %d: err=%v calls=%d", status, err, len(fake.Calls()))
		}
		if strings.Contains(err.Error(), tok) || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "importer@example.com") {
			t.Fatalf("error leaked secret: %q", err.Error())
		}
	}

	// Server forbids POST calls completely (read-only) and refuses cross-origin next links.
	srvFake := confluencetest.New(confluence.KindServer)
	srvFake.AddSpace(&confluencetest.FakeSpace{ID: "1", Key: "ENG", Name: "Eng"})
	srvFake.AddPage(&confluencetest.FakePage{ID: "10", SpaceID: "1", SpaceKey: "ENG", Title: "A"})
	srvClient, err := srvFake.Client()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srvClient.UsersBulk(ctx, []string{"u1"}); confluence.KindOf(err) != confluence.ErrBadResponse {
		t.Fatalf("server UsersBulk: err=%v, want ErrBadResponse", err)
	}
	if len(srvFake.Calls()) != 0 {
		t.Fatalf("server UsersBulk made %d calls", len(srvFake.Calls()))
	}
	srvFake.SetOverrideNextLink("https://evil.example.com/rest/api/content?start=1")
	if _, err := srvClient.ListPagesPage(ctx, confluence.PageListRequest{SpaceKey: "ENG"}); confluence.KindOf(err) != confluence.ErrBlocked {
		t.Fatalf("server cross-origin next link: err=%v, want ErrBlocked", err)
	}
	srvFake.SetOverrideNextLink("")

	// MaxPages bound enforced.
	cMaxPages, err := fake.Client(func(o *confluence.Options) {
		o.MaxPages = 2
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cMaxPages.PageTree(ctx, confluence.Space{ID: "1", Key: "DOCS"}, confluence.PageTreeOptions{PageSize: 1}); confluence.KindOf(err) != confluence.ErrTooLarge {
		t.Fatalf("MaxPages err = %v, want ErrTooLarge", err)
	}

	// Broken JSON response never leaks body text or token.
	fake.QueueFault(confluencetest.Fault{Status: http.StatusOK, Body: "not-json-" + tok})
	_, err = c2.Myself(ctx)
	if confluence.KindOf(err) != confluence.ErrBadResponse || strings.Contains(err.Error(), tok) {
		t.Fatalf("broken JSON err = %v", err)
	}

	// Dropped connection returns ErrUnreachable.
	fake.QueueFault(confluencetest.Fault{CloseConn: true})
	if _, err := c2.Myself(ctx); confluence.KindOf(err) != confluence.ErrUnreachable {
		t.Fatalf("dropped conn err = %v, want ErrUnreachable", err)
	}

	// UsersBulk chunks requests to MaxUserBulk (100).
	bulkIDs := make([]string, 0, 105)
	for i := range 105 {
		id := "bulk-" + string(rune('a'+(i%26))) + "-" + string(rune('0'+(i/26)))
		bulkIDs = append(bulkIDs, id)
		fake.AddUser(confluence.User{AccountID: id, DisplayName: "User " + id})
	}
	fake.ResetCalls()
	resolved, err := c2.UsersBulk(ctx, bulkIDs)
	if err != nil || len(resolved) != 105 || len(fake.Calls()) != 2 {
		t.Fatalf("UsersBulk chunking: len=%d calls=%d err=%v", len(resolved), len(fake.Calls()), err)
	}
}
