package confluence_test

import (
	"bytes"
	"context"
	"errors"
	"io"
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
			wantDL := confluence.ErrRedirect
			if kind == confluence.KindCloud {
				// Cloud allows one redirect only to public https; http://127.0.0.1 is refused before dialing.
				wantDL = confluence.ErrBlocked
			}
			if confluence.KindOf(err) != wantDL {
				t.Fatalf("download redirect: got %v, want %v", err, wantDL)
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

		// Dry-run count uses /wiki/rest/api/search on Cloud without reading page bodies.
		fake.ResetCalls()
		cnt, err := c.CountPages(ctx, "DOCS")
		if err != nil || !cnt.HasTotal || !cnt.Exact || cnt.Total != 7 {
			t.Fatalf("CountPages = %+v, %v", cnt, err)
		}
		sawCloudSearch := false
		for _, call := range fake.Calls() {
			if strings.Contains(call.RawQuery, "body-format") {
				t.Fatalf("CountPages fetched body: %+v", call)
			}
			if call.Path == "/wiki/rest/api/search" {
				sawCloudSearch = true
			}
		}
		if !sawCloudSearch {
			t.Fatalf("expected Cloud CountPages to call /wiki/rest/api/search, calls=%+v", fake.Calls())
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
		tree, err := c.PageTree(ctx, space, confluence.PageTreeOptions{PageSize: 2})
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

	// Repeated cursor returns ErrBadResponse instead of silently returning partial data.
	fake.AddSpace(&confluencetest.FakeSpace{ID: "2", Key: "B", Name: "B"})
	fake.AddSpace(&confluencetest.FakeSpace{ID: "3", Key: "C", Name: "C"})
	fake.AddPage(&confluencetest.FakePage{ID: "11", SpaceID: "1", SpaceKey: "DOCS", Title: "P2"})
	fake.AddPage(&confluencetest.FakePage{ID: "12", SpaceID: "1", SpaceKey: "DOCS", Title: "P3"})
	fake.SetPageSize(1)
	fake.SetRepeatCursor(true)
	if _, err := c2.PageTree(ctx, confluence.Space{ID: "1", Key: "DOCS"}, confluence.PageTreeOptions{PageSize: 1}); confluence.KindOf(err) != confluence.ErrBadResponse {
		t.Fatalf("repeated cursor PageTree: err=%v, want ErrBadResponse", err)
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

type rtFunc func(*http.Request) (*http.Response, error)

func (fn rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func jsonResp(req *http.Request, status int, body string) *http.Response {
	rec := httptest.NewRecorder()
	rec.Header().Set("Content-Type", "application/json")
	rec.WriteHeader(status)
	_, _ = io.WriteString(rec, body)
	res := rec.Result()
	res.Request = req
	return res
}

func TestCloudInheritedContainerAndUnknownParentChains(t *testing.T) {
	ctx := context.Background()
	fake := confluencetest.New(confluence.KindCloud)
	fake.SetPageSize(10)
	sp := &confluencetest.FakeSpace{ID: "1", Key: "DOCS", Name: "Docs"}
	fake.AddSpace(sp)

	// 1. Page A (VIEW_RESTRICTED) > page B (OPEN) > container (OPEN) > page D (OPEN) for all 4 container types.
	fake.AddPage(&confluencetest.FakePage{ID: "pA", SpaceID: "1", SpaceKey: "DOCS", Title: "A", RestrictionState: confluence.RestrictionView})
	fake.AddPage(&confluencetest.FakePage{ID: "pB", SpaceID: "1", SpaceKey: "DOCS", Title: "B", ParentID: "pA", ParentType: "page"})
	for _, ct := range []string{"folder", "whiteboard", "database", "embed"} {
		cid := "c-" + ct
		pid := "d-" + ct
		fake.AddContainer(&confluencetest.FakeContainer{ID: cid, Type: ct, Title: ct, ParentID: "pB", ParentType: "page", State: confluence.RestrictionOpen})
		fake.AddPage(&confluencetest.FakePage{ID: pid, SpaceID: "1", SpaceKey: "DOCS", Title: "Under " + ct, ParentID: cid, ParentType: ct})
	}

	// 2. Folder (VIEW_RESTRICTED) > page B2 (OPEN) > folder F2 (OPEN) > page D2 (OPEN).
	fake.AddContainer(&confluencetest.FakeContainer{ID: "f-top-sec", Type: "folder", Title: "TopSec", State: confluence.RestrictionView})
	fake.AddPage(&confluencetest.FakePage{ID: "pB2", SpaceID: "1", SpaceKey: "DOCS", Title: "B2", ParentID: "f-top-sec", ParentType: "folder"})
	fake.AddContainer(&confluencetest.FakeContainer{ID: "f-mid", Type: "folder", Title: "Mid", ParentID: "pB2", ParentType: "page", State: confluence.RestrictionOpen})
	fake.AddPage(&confluencetest.FakePage{ID: "pD2", SpaceID: "1", SpaceKey: "DOCS", Title: "D2", ParentID: "f-mid", ParentType: "folder"})

	// 3. Page U (restriction 404 -> unknown) > page BU (OPEN) > folder FU (OPEN) > page DU (OPEN).
	fake.AddPage(&confluencetest.FakePage{ID: "pU", SpaceID: "1", SpaceKey: "DOCS", Title: "U", RestrictionFail: http.StatusNotFound})
	fake.AddPage(&confluencetest.FakePage{ID: "pBU", SpaceID: "1", SpaceKey: "DOCS", Title: "BU", ParentID: "pU", ParentType: "page"})
	fake.AddContainer(&confluencetest.FakeContainer{ID: "fU", Type: "folder", Title: "FU", ParentID: "pBU", ParentType: "page", State: confluence.RestrictionOpen})
	fake.AddPage(&confluencetest.FakePage{ID: "pDU", SpaceID: "1", SpaceKey: "DOCS", Title: "DU", ParentID: "fU", ParentType: "folder"})

	// 4. Missing parents (status archived, not returned by status=current listing).
	fake.AddPage(&confluencetest.FakePage{ID: "arch-open", SpaceID: "1", SpaceKey: "DOCS", Status: "archived", Title: "ArchOpen"})
	fake.AddPage(&confluencetest.FakePage{ID: "child-arch-open", SpaceID: "1", SpaceKey: "DOCS", Title: "ChildOfArchOpen", ParentID: "arch-open", ParentType: "page"})
	fake.AddPage(&confluencetest.FakePage{ID: "arch-sec", SpaceID: "1", SpaceKey: "DOCS", Status: "archived", Title: "ArchSec", RestrictionState: confluence.RestrictionView})
	fake.AddPage(&confluencetest.FakePage{ID: "child-arch-sec", SpaceID: "1", SpaceKey: "DOCS", Title: "ChildOfArchSec", ParentID: "arch-sec", ParentType: "page"})
	fake.AddPage(&confluencetest.FakePage{ID: "child-arch-404", SpaceID: "1", SpaceKey: "DOCS", Title: "ChildOfMissing", ParentID: "no-such-page", ParentType: "page"})

	// 5. Unknown parentType on both a page and the parent of a container.
	fake.AddPage(&confluencetest.FakePage{ID: "p-unk-type", SpaceID: "1", SpaceKey: "DOCS", Title: "UnkType", ParentID: "x1", ParentType: "custom_widget"})
	fake.AddContainer(&confluencetest.FakeContainer{ID: "f-unk-parent", Type: "folder", Title: "UnkParent", ParentID: "x2", ParentType: "custom_widget", State: confluence.RestrictionOpen})
	fake.AddPage(&confluencetest.FakePage{ID: "p-in-unk-container", SpaceID: "1", SpaceKey: "DOCS", Title: "InUnkContainer", ParentID: "f-unk-parent", ParentType: "folder"})

	// 6. Ordered container tree: page > folder > two pages, and a folder at the root.
	fake.AddContainer(&confluencetest.FakeContainer{ID: "f-root", Type: "folder", Title: "Root Folder", Position: intPtr(1), State: confluence.RestrictionOpen})
	fake.AddPage(&confluencetest.FakePage{ID: "p-in-root-f", SpaceID: "1", SpaceKey: "DOCS", Title: "InRootFolder", ParentID: "f-root", ParentType: "folder", Position: intPtr(1)})
	fake.AddPage(&confluencetest.FakePage{ID: "p-tree", SpaceID: "1", SpaceKey: "DOCS", Title: "Tree Page", Position: intPtr(2)})
	fake.AddContainer(&confluencetest.FakeContainer{ID: "f-sub", Type: "folder", Title: "Guides", ParentID: "p-tree", ParentType: "page", Position: intPtr(1), State: confluence.RestrictionOpen})
	fake.AddPage(&confluencetest.FakePage{ID: "p-sub-2", SpaceID: "1", SpaceKey: "DOCS", Title: "Second", ParentID: "f-sub", ParentType: "folder", Position: intPtr(2)})
	fake.AddPage(&confluencetest.FakePage{ID: "p-sub-1", SpaceID: "1", SpaceKey: "DOCS", Title: "First", ParentID: "f-sub", ParentType: "folder", Position: intPtr(1)})

	c, err := fake.Client()
	if err != nil {
		t.Fatal(err)
	}
	tree, err := c.PageTree(ctx, confluence.Space{ID: "1", Key: "DOCS"}, confluence.PageTreeOptions{PageSize: 10})
	if err != nil {
		t.Fatalf("PageTree failed: %v", err)
	}

	skipByID := map[string]confluence.SkippedReason{}
	for _, sk := range tree.Skipped {
		skipByID[string(sk.ID)] = sk.Reason
	}
	for _, wantView := range []string{"pA", "pB", "c-folder", "d-folder", "c-whiteboard", "d-whiteboard", "c-database", "d-database", "c-embed", "d-embed", "f-top-sec", "pB2", "f-mid", "pD2", "child-arch-sec"} {
		if skipByID[wantView] != confluence.SkipViewRestricted {
			t.Errorf("%s reason = %q, want %q", wantView, skipByID[wantView], confluence.SkipViewRestricted)
		}
	}
	for _, wantUnk := range []string{"pU", "pBU", "fU", "pDU", "child-arch-404", "p-unk-type", "f-unk-parent", "p-in-unk-container"} {
		if skipByID[wantUnk] != confluence.SkipRestrictionUnknown {
			t.Errorf("%s reason = %q, want %q", wantUnk, skipByID[wantUnk], confluence.SkipRestrictionUnknown)
		}
	}

	var gotPageIDs []string
	for _, p := range tree.Pages {
		gotPageIDs = append(gotPageIDs, string(p.ID))
	}
	wantPages := []string{"p-in-root-f", "p-tree", "p-sub-1", "p-sub-2", "child-arch-open"}
	if !slices.Equal(gotPageIDs, wantPages) {
		t.Fatalf("tree.Pages = %v, want %v", gotPageIDs, wantPages)
	}

	// Verify container nodes keep Kind, Title, Parent, and Position in Roots.
	if len(tree.Roots) != 3 {
		t.Fatalf("len(tree.Roots) = %d, want 3", len(tree.Roots))
	}
	rootF := tree.Roots[0]
	if rootF.Kind != "folder" || rootF.Page.ID != "f-root" || rootF.Page.Title != "Root Folder" || rootF.Page.ParentID != "" || rootF.Page.Position == nil || *rootF.Page.Position != 1 {
		t.Fatalf("unexpected root folder node: %+v", rootF)
	}
	if len(rootF.Children) != 1 || rootF.Children[0].Page.ID != "p-in-root-f" {
		t.Fatalf("unexpected root folder children: %+v", rootF.Children)
	}
	pTree := tree.Roots[1]
	if pTree.Kind != "page" || pTree.Page.ID != "p-tree" || len(pTree.Children) != 1 {
		t.Fatalf("unexpected p-tree node: %+v", pTree)
	}
	subF := pTree.Children[0]
	if subF.Kind != "folder" || subF.Page.ID != "f-sub" || subF.Page.Title != "Guides" || subF.Page.ParentID != "p-tree" || subF.Page.ParentType != "page" || subF.Page.Position == nil || *subF.Page.Position != 1 {
		t.Fatalf("unexpected sub folder node: %+v", subF)
	}
	if len(subF.Children) != 2 || subF.Children[0].Page.ID != "p-sub-1" || subF.Children[1].Page.ID != "p-sub-2" {
		t.Fatalf("unexpected sub folder children: %+v", subF.Children)
	}

	// Explicit empty parentType with non-empty parentId also skips fail-closed.
	hc := &http.Client{Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/wiki/api/v2/spaces/1/pages":
			return jsonResp(r, http.StatusOK, `{"results":[{"id":"p1","spaceId":"1","title":"EmptyPT","status":"current","parentId":"x","parentType":""}]}`), nil
		case "/wiki/api/v2/pages/p1/restriction-state":
			return jsonResp(r, http.StatusOK, `{"state":"OPEN"}`), nil
		default:
			return jsonResp(r, http.StatusNotFound, `{}`), nil
		}
	})}
	cEmpty, err := confluence.New(confluence.Options{
		Kind:    confluence.KindCloud,
		BaseURL: "https://team.example.atlassian.net",
		Email:   "importer@example.com",
		Token:   testToken("cloud"),
		Policy:  outbound.Policy{AllowPrivate: true},
		HTTP:    hc,
	})
	if err != nil {
		t.Fatal(err)
	}
	emptyTree, err := cEmpty.PageTree(ctx, confluence.Space{ID: "1", Key: "DOCS"}, confluence.PageTreeOptions{})
	if err != nil || len(emptyTree.Pages) != 0 || len(emptyTree.Skipped) != 1 || emptyTree.Skipped[0].Reason != confluence.SkipRestrictionUnknown {
		t.Fatalf("empty parentType PageTree = pages:%d skipped:%+v err:%v", len(emptyTree.Pages), emptyTree.Skipped, err)
	}
}

func TestServerUnexpectedRestrictionShapes(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name      string
		body      string
		wantErr   bool
		wantState confluence.RestrictionState
	}{
		{"empty_object", `{}`, true, ""},
		{"null_body", `null`, true, ""},
		{"null_results", `{"results":null}`, true, ""},
		{"unknown_op_in_results", `{"results":[{"operation":"delete"}]}`, true, ""},
		{"update_only_in_results", `{"results":[{"operation":"update","restrictions":{"user":{"results":[],"size":0},"group":{"results":[],"size":0}}}]}`, true, ""},
		{"expandable_only_read", `{"results":[{"operation":"read","restrictions":{"_expandable":{"user":"/u","group":"/g"}}}]}`, true, ""},
		{"results_missing_group", `{"results":[{"operation":"read","restrictions":{"user":{"results":[],"size":0}}}]}`, true, ""},
		{"results_missing_results_arr", `{"results":[{"operation":"read","restrictions":{"user":{"size":0},"group":{"size":0}}}]}`, true, ""},
		{"wrapped_missing_group", `{"restrictions":{"read":{"operation":"read","restrictions":{"user":{"results":[],"size":0}}}}}`, true, ""},
		{"flat_missing_group", `{"operation":"read","restrictions":{"user":{"results":[],"size":0}}}`, true, ""},
		{"flat_missing_restrictions", `{"operation":"read"}`, true, ""},
		{"flat_update_only", `{"operation":"update"}`, true, ""},
		{"empty_results_open", `{"results":[]}`, false, confluence.RestrictionOpen},
		{"results_explicit_empty_read", `{"results":[{"operation":"read","restrictions":{"user":{"results":[],"size":0},"group":{"results":[],"size":0}}}]}`, false, confluence.RestrictionOpen},
		{"wrapped_explicit_empty_read", `{"restrictions":{"read":{"operation":"read","restrictions":{"user":{"results":[],"size":0},"group":{"results":[],"size":0}}}}}`, false, confluence.RestrictionOpen},
		{"flat_explicit_empty_read", `{"operation":"read","restrictions":{"user":{"results":[],"size":0},"group":{"results":[],"size":0}}}`, false, confluence.RestrictionOpen},
		{"results_empty_then_restricted", `{"results":[{"operation":"read","restrictions":{"user":{"results":[],"size":0},"group":{"results":[],"size":0}}},{"operation":"read","restrictions":{"user":{"results":[{"username":"ada"}],"size":1},"group":{"results":[],"size":0}},"content":{"id":"99"}}]}`, false, confluence.RestrictionView},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hc := &http.Client{Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
				return jsonResp(r, http.StatusOK, tc.body), nil
			})}
			c, err := confluence.New(confluence.Options{
				Kind:    confluence.KindServer,
				BaseURL: "https://confluence.example.internal",
				Token:   testToken("srv"),
				Policy:  outbound.Policy{AllowPrivate: true},
				HTTP:    hc,
			})
			if err != nil {
				t.Fatal(err)
			}
			info, err := c.PageRestriction(ctx, "10")
			if tc.wantErr {
				if confluence.KindOf(err) != confluence.ErrBadResponse {
					t.Fatalf("got info=%+v err=%v, want ErrBadResponse", info, err)
				}
				return
			}
			if err != nil || !info.Known || info.State != tc.wantState {
				t.Fatalf("got info=%+v err=%v, want state=%s known=true", info, err, tc.wantState)
			}
		})
	}

	// In fallback mode (byOperation/read), missing ancestors from AncestorIDs are checked fail-closed.
	fake := confluencetest.New(confluence.KindServer)
	fake.SetNoRelevantViewRestrictions(true)
	fake.AddSpace(&confluencetest.FakeSpace{ID: "1", Key: "ENG", Name: "Eng"})
	fake.AddPage(&confluencetest.FakePage{ID: "parent-arch", SpaceID: "1", SpaceKey: "ENG", Status: "archived", Title: "ArchParent", ServerReadGroups: []string{"sec"}})
	fake.AddPage(&confluencetest.FakePage{ID: "child", SpaceID: "1", SpaceKey: "ENG", Status: "current", Title: "Child", ParentID: "parent-arch", Ancestors: []string{"parent-arch"}})
	c, err := fake.Client()
	if err != nil {
		t.Fatal(err)
	}
	tree, err := c.PageTree(ctx, confluence.Space{ID: "1", Key: "ENG"}, confluence.PageTreeOptions{})
	if err != nil || len(tree.Pages) != 0 || len(tree.Skipped) != 1 || tree.Skipped[0].Reason != confluence.SkipViewRestricted {
		t.Fatalf("fallback missing ancestor PageTree = pages:%d skipped:%+v err:%v", len(tree.Pages), tree.Skipped, err)
	}
}

func TestCloudGatewayPaginationLinks(t *testing.T) {
	ctx := context.Background()
	for _, mode := range []string{"wiki_header", "wiki_body"} {
		t.Run(mode, func(t *testing.T) {
			fake := confluencetest.New(confluence.KindCloud)
			fake.SetBaseURL("https://api.atlassian.com/ex/confluence/cloud-123/wiki")
			fake.SetPageSize(1)
			fake.SetUsersBulkPageSize(1)
			fake.SetNextLinkMode(mode)

			fake.AddUser(confluence.User{AccountID: "u1", DisplayName: "U1"})
			fake.AddUser(confluence.User{AccountID: "u2", DisplayName: "U2"})
			fake.AddSpace(&confluencetest.FakeSpace{ID: "1", Key: "S1", Name: "S1"})
			fake.AddSpace(&confluencetest.FakeSpace{ID: "2", Key: "S2", Name: "S2"})
			fake.AddPage(&confluencetest.FakePage{
				ID: "10", SpaceID: "1", SpaceKey: "S1", Title: "Root",
				Labels: []confluence.Label{{ID: "l1", Name: "a"}, {ID: "l2", Name: "b"}},
				Attachments: []confluencetest.FakeAttachment{
					{Meta: confluence.Attachment{ID: "a1", Title: "1.txt", Size: 1}, Data: []byte("1")},
					{Meta: confluence.Attachment{ID: "a2", Title: "2.txt", Size: 1}, Data: []byte("2")},
				},
			})
			fake.AddPage(&confluencetest.FakePage{ID: "11", SpaceID: "1", SpaceKey: "S1", Title: "C1", ParentID: "10", ParentType: "page"})
			fake.AddPage(&confluencetest.FakePage{ID: "12", SpaceID: "1", SpaceKey: "S1", Title: "C2", ParentID: "10", ParentType: "page"})

			c, err := fake.Client()
			if err != nil {
				t.Fatal(err)
			}

			// 1. Spaces
			var spaces int
			var cur confluence.Cursor
			for {
				pg, err := c.ListSpacesPage(ctx, confluence.SpaceRequest{PageSize: 1, Cursor: cur})
				if err != nil {
					t.Fatalf("spaces: %v", err)
				}
				spaces += len(pg.Spaces)
				if pg.IsLast {
					break
				}
				cur = pg.Next
			}
			if spaces != 2 {
				t.Fatalf("spaces = %d, want 2", spaces)
			}

			// 2. Pages
			var pages int
			cur = confluence.Cursor{}
			for {
				pg, err := c.ListPagesPage(ctx, confluence.PageListRequest{SpaceID: "1", PageSize: 1, Cursor: cur})
				if err != nil {
					t.Fatalf("pages: %v", err)
				}
				pages += len(pg.Pages)
				if pg.IsLast {
					break
				}
				cur = pg.Next
			}
			if pages != 3 {
				t.Fatalf("pages = %d, want 3", pages)
			}

			// 3. Children
			var kids int
			cur = confluence.Cursor{}
			for {
				pg, err := c.ListChildPagesPage(ctx, "10", confluence.PageCursorRequest{PageSize: 1, Cursor: cur})
				if err != nil {
					t.Fatalf("children: %v", err)
				}
				kids += len(pg.Children)
				if pg.IsLast {
					break
				}
				cur = pg.Next
			}
			if kids != 2 {
				t.Fatalf("children = %d, want 2", kids)
			}

			// 4. Labels
			labels, err := c.AllPageLabels(ctx, "10")
			if err != nil || len(labels) != 2 {
				t.Fatalf("labels = %+v, %v", labels, err)
			}

			// 5. Attachments
			atts, err := c.AllPageAttachments(ctx, "10")
			if err != nil || len(atts) != 2 {
				t.Fatalf("attachments = %+v, %v", atts, err)
			}

			// 6. UsersBulk
			users, err := c.UsersBulk(ctx, []string{"u1", "u2"})
			if err != nil || len(users) != 2 {
				t.Fatalf("users = %+v, %v", users, err)
			}
		})
	}
}

func TestCloudAttachmentSingleRedirect(t *testing.T) {
	ctx := context.Background()
	fake := confluencetest.New(confluence.KindCloud)
	fake.AddSpace(&confluencetest.FakeSpace{ID: "1", Key: "DOCS", Name: "Docs"})
	fake.AddPage(&confluencetest.FakePage{
		ID: "10", SpaceID: "1", SpaceKey: "DOCS", Title: "Spec",
		Attachments: []confluencetest.FakeAttachment{
			{Meta: confluence.Attachment{ID: "a1", PageID: "10", Title: "file.txt", Size: 11}, Data: []byte("cloud-bytes")},
		},
	})
	const sig = "sig-secret-999"
	const cdnURL = "https://cdn.example.net/blob?sig=" + sig
	fake.SetCloudRedirectTarget(cdnURL)

	var cdnHits atomic.Int64
	var cdnMode atomic.Int32 // 0=ok, 1=second_redirect, 2=oversized, 3=drop, 4=retry429
	cdnClient := &http.Client{Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
		cdnHits.Add(1)
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("Referer") != "" {
			t.Errorf("CDN received forbidden header: auth=%q cookie=%q referer=%q", r.Header.Get("Authorization"), r.Header.Get("Cookie"), r.Header.Get("Referer"))
		}
		switch cdnMode.Load() {
		case 1:
			rec := httptest.NewRecorder()
			rec.Header().Set("Location", "https://cdn2.example.net/other?sig=second-sig")
			rec.WriteHeader(http.StatusFound)
			res := rec.Result()
			res.Request = r
			return res, nil
		case 2:
			rec := httptest.NewRecorder()
			rec.WriteHeader(http.StatusOK)
			_, _ = rec.Write(bytes.Repeat([]byte("z"), 200))
			res := rec.Result()
			res.Request = r
			return res, nil
		case 3:
			return nil, errors.New("boom " + cdnURL)
		case 4:
			cdnMode.Store(0)
			rec := httptest.NewRecorder()
			rec.Header().Set("Retry-After", "1")
			rec.WriteHeader(http.StatusTooManyRequests)
			res := rec.Result()
			res.Request = r
			return res, nil
		default:
			rec := httptest.NewRecorder()
			rec.WriteHeader(http.StatusOK)
			_, _ = rec.Write([]byte("cloud-bytes"))
			res := rec.Result()
			res.Request = r
			return res, nil
		}
	})}

	c, err := fake.Client(func(o *confluence.Options) {
		o.RedirectHTTP = cdnClient
	})
	if err != nil {
		t.Fatal(err)
	}
	att := confluence.Attachment{ID: "a1", PageID: "10", Title: "file.txt", Size: 11}

	// Valid single 302 succeeds via fallback /child/attachment/{id}/download URL with no auth headers sent to CDN.
	var buf bytes.Buffer
	n, err := c.DownloadAttachment(ctx, att, 100, &buf)
	if err != nil || n != 11 || buf.String() != "cloud-bytes" {
		t.Fatalf("302 download = %d %q %v", n, buf.String(), err)
	}

	// 429 Retry-After on CDN target waits and succeeds.
	fake.ResetCalls()
	cdnMode.Store(4)
	buf.Reset()
	if n, err := c.DownloadAttachment(ctx, att, 100, &buf); err != nil || n != 11 {
		t.Fatalf("CDN 429 download = %d %v", n, err)
	}
	if !slices.Equal(fake.Sleeps(), []time.Duration{time.Second}) {
		t.Fatalf("CDN retry sleeps = %v, want [1s]", fake.Sleeps())
	}

	// Oversized response from CDN target stops at maxBytes.
	cdnMode.Store(2)
	buf.Reset()
	if _, err := c.DownloadAttachment(ctx, att, 100, &buf); confluence.KindOf(err) != confluence.ErrTooLarge {
		t.Fatalf("CDN oversized err = %v, want ErrTooLarge", err)
	}

	// Second redirect from CDN is refused and leaks no URL or signature.
	cdnMode.Store(1)
	buf.Reset()
	_, err = c.DownloadAttachment(ctx, att, 100, &buf)
	if confluence.KindOf(err) != confluence.ErrRedirect || strings.Contains(err.Error(), "cdn") || strings.Contains(err.Error(), sig) || strings.Contains(err.Error(), "second-sig") {
		t.Fatalf("second redirect err = %v", err)
	}

	// Transport error on CDN never leaks signed target URL.
	cdnMode.Store(3)
	buf.Reset()
	_, err = c.DownloadAttachment(ctx, att, 100, &buf)
	if confluence.KindOf(err) != confluence.ErrUnreachable || strings.Contains(err.Error(), "cdn") || strings.Contains(err.Error(), sig) {
		t.Fatalf("CDN error leaked URL: %v", err)
	}

	// Plain http redirect target is refused before reaching RedirectHTTP.
	before := cdnHits.Load()
	fake.SetCloudRedirectTarget("http://cdn.example.net/blob?sig=" + sig)
	_, err = c.DownloadAttachment(ctx, att, 100, &buf)
	if confluence.KindOf(err) != confluence.ErrBlocked || strings.Contains(err.Error(), "cdn") || strings.Contains(err.Error(), sig) || cdnHits.Load() != before {
		t.Fatalf("http redirect target: err=%v hits=%d", err, cdnHits.Load()-before)
	}

	// Private and metadata targets are refused even when listed in AllowedPrivateHosts (real strict dialer).
	cStrict, err := fake.Client(func(o *confluence.Options) {
		o.RedirectHTTP = nil
		o.Policy = outbound.Policy{
			AllowedPrivateHosts: []string{"10.0.4.7:443", "priv-cdn.internal:443", "meta-cdn.internal:443"},
			Resolver: stubResolver{addrs: map[string][]netip.Addr{
				"priv-cdn.internal": {netip.MustParseAddr("10.0.4.7")},
				"meta-cdn.internal": {netip.MustParseAddr("169.254.169.254")},
			}},
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		"https://10.0.4.7/blob?sig=" + sig,
		"https://169.254.169.254/latest/meta-data?sig=" + sig,
		"https://priv-cdn.internal/blob?sig=" + sig,
		"https://meta-cdn.internal/blob?sig=" + sig,
	} {
		fake.SetCloudRedirectTarget(bad)
		_, err := cStrict.DownloadAttachment(ctx, att, 100, &buf)
		if confluence.KindOf(err) != confluence.ErrBlocked || strings.Contains(err.Error(), sig) || strings.Contains(err.Error(), "10.0.4.7") || strings.Contains(err.Error(), "169.254.169.254") {
			t.Errorf("strict target %q: err = %v, want ErrBlocked without URL", bad, err)
		}
	}
}

func TestServerEmptyMiddlePageAndBrokenPaging(t *testing.T) {
	ctx := context.Background()

	// Empty page with a _links.next link in the middle for all five self-hosted list endpoints.
	listCases := []struct {
		name string
		path string
		run  func(c *confluence.Client) (int, error)
	}{
		{
			name: "spaces",
			path: "/rest/api/space",
			run: func(c *confluence.Client) (int, error) {
				var n int
				var cur confluence.Cursor
				for {
					pg, err := c.ListSpacesPage(ctx, confluence.SpaceRequest{Cursor: cur})
					if err != nil {
						return n, err
					}
					n += len(pg.Spaces)
					if pg.IsLast {
						return n, nil
					}
					cur = pg.Next
				}
			},
		},
		{
			name: "pages",
			path: "/rest/api/content",
			run: func(c *confluence.Client) (int, error) {
				var n int
				var cur confluence.Cursor
				for {
					pg, err := c.ListPagesPage(ctx, confluence.PageListRequest{SpaceKey: "ENG", Cursor: cur})
					if err != nil {
						return n, err
					}
					n += len(pg.Pages)
					if pg.IsLast {
						return n, nil
					}
					cur = pg.Next
				}
			},
		},
		{
			name: "children",
			path: "/rest/api/content/10/child/page",
			run: func(c *confluence.Client) (int, error) {
				var n int
				var cur confluence.Cursor
				for {
					pg, err := c.ListChildPagesPage(ctx, "10", confluence.PageCursorRequest{Cursor: cur})
					if err != nil {
						return n, err
					}
					n += len(pg.Children)
					if pg.IsLast {
						return n, nil
					}
					cur = pg.Next
				}
			},
		},
		{
			name: "labels",
			path: "/rest/api/content/10/label",
			run: func(c *confluence.Client) (int, error) {
				lbs, err := c.AllPageLabels(ctx, "10")
				return len(lbs), err
			},
		},
		{
			name: "attachments",
			path: "/rest/api/content/10/child/attachment",
			run: func(c *confluence.Client) (int, error) {
				atts, err := c.AllPageAttachments(ctx, "10")
				return len(atts), err
			},
		},
	}

	for _, tc := range listCases {
		t.Run("empty_middle_"+tc.name, func(t *testing.T) {
			hc := &http.Client{Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
				switch r.URL.Query().Get("start") {
				case "0":
					return jsonResp(r, http.StatusOK, `{"results":[{"id":"1","key":"K1","title":"One","name":"one"}],"_links":{"next":"`+tc.path+`?start=5"}}`), nil
				case "5":
					return jsonResp(r, http.StatusOK, `{"results":[],"_links":{"next":"`+tc.path+`?start=10"}}`), nil
				case "10":
					return jsonResp(r, http.StatusOK, `{"results":[{"id":"2","key":"K2","title":"Two","name":"two"}],"_links":{}}`), nil
				default:
					return jsonResp(r, http.StatusBadRequest, `{}`), nil
				}
			})}
			c, err := confluence.New(confluence.Options{
				Kind:    confluence.KindServer,
				BaseURL: "https://confluence.example.internal",
				Token:   testToken("srv"),
				Policy:  outbound.Policy{AllowPrivate: true},
				HTTP:    hc,
			})
			if err != nil {
				t.Fatal(err)
			}
			got, err := tc.run(c)
			if err != nil || got != 2 {
				t.Fatalf("%s: got=%d err=%v, want 2 nil", tc.name, got, err)
			}
		})
	}

	// Broken server next links (no start, non-advancing start) return ErrBadResponse.
	for _, next := range []string{"/rest/api/content?limit=2", "/rest/api/content?start=0", "/rest/api/content?start=5"} {
		hc := &http.Client{Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
			return jsonResp(r, http.StatusOK, `{"results":[{"id":"1","title":"One"}],"_links":{"next":"`+next+`"}}`), nil
		})}
		c, err := confluence.New(confluence.Options{
			Kind:    confluence.KindServer,
			BaseURL: "https://confluence.example.internal",
			Token:   testToken("srv"),
			Policy:  outbound.Policy{AllowPrivate: true},
			HTTP:    hc,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.ListPagesPage(ctx, confluence.PageListRequest{SpaceKey: "ENG", Cursor: confluence.Cursor{Start: 5}}); confluence.KindOf(err) != confluence.ErrBadResponse {
			t.Errorf("server next %q: err=%v, want ErrBadResponse", next, err)
		}
	}

	// Cloud next link without cursor and repeated cursor on labels/attachments/users return ErrBadResponse.
	fake := confluencetest.New(confluence.KindCloud)
	fake.SetPageSize(1)
	fake.SetUsersBulkPageSize(1)
	fake.AddUser(confluence.User{AccountID: "u1", DisplayName: "U1"})
	fake.AddUser(confluence.User{AccountID: "u2", DisplayName: "U2"})
	fake.AddUser(confluence.User{AccountID: "u3", DisplayName: "U3"})
	fake.AddSpace(&confluencetest.FakeSpace{ID: "1", Key: "DOCS", Name: "Docs"})
	fake.AddPage(&confluencetest.FakePage{
		ID: "10", SpaceID: "1", SpaceKey: "DOCS", Title: "P1",
		Labels: []confluence.Label{{ID: "l1", Name: "a"}, {ID: "l2", Name: "b"}, {ID: "l3", Name: "c"}},
		Attachments: []confluencetest.FakeAttachment{
			{Meta: confluence.Attachment{ID: "a1", Title: "1.txt", Size: 1}, Data: []byte("1")},
			{Meta: confluence.Attachment{ID: "a2", Title: "2.txt", Size: 1}, Data: []byte("2")},
			{Meta: confluence.Attachment{ID: "a3", Title: "3.txt", Size: 1}, Data: []byte("3")},
		},
	})
	fake.AddPage(&confluencetest.FakePage{ID: "11", SpaceID: "1", SpaceKey: "DOCS", Title: "P2"})
	c, err := fake.Client()
	if err != nil {
		t.Fatal(err)
	}
	fake.SetNextLinkMode("no_cursor")
	if _, err := c.ListPagesPage(ctx, confluence.PageListRequest{SpaceID: "1", PageSize: 1}); confluence.KindOf(err) != confluence.ErrBadResponse {
		t.Fatalf("missing cursor err = %v, want ErrBadResponse", err)
	}
	fake.SetNextLinkMode("")
	fake.SetRepeatCursor(true)
	if _, err := c.AllPageLabels(ctx, "10"); confluence.KindOf(err) != confluence.ErrBadResponse {
		t.Fatalf("repeated label cursor err = %v, want ErrBadResponse", err)
	}
	if _, err := c.AllPageAttachments(ctx, "10"); confluence.KindOf(err) != confluence.ErrBadResponse {
		t.Fatalf("repeated attachment cursor err = %v, want ErrBadResponse", err)
	}
	if _, err := c.UsersBulk(ctx, []string{"u1", "u2", "u3"}); confluence.KindOf(err) != confluence.ErrBadResponse {
		t.Fatalf("repeated users-bulk cursor err = %v, want ErrBadResponse", err)
	}
}

func TestListPagesHalvingAndOversizedPage(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []confluence.Kind{confluence.KindCloud, confluence.KindServer} {
		t.Run(string(kind), func(t *testing.T) {
			fake := confluencetest.New(kind)
			fake.SetPageSize(4)
			fake.AddSpace(&confluencetest.FakeSpace{ID: "1", Key: "DOCS", Name: "Docs"})
			fake.AddPage(&confluencetest.FakePage{ID: "1", SpaceID: "1", SpaceKey: "DOCS", Title: "Normal1", BodyStorage: strings.Repeat("a", 80)})
			fake.AddPage(&confluencetest.FakePage{ID: "2", SpaceID: "1", SpaceKey: "DOCS", Title: "Normal2", BodyStorage: strings.Repeat("b", 80)})
			fake.AddPage(&confluencetest.FakePage{ID: "3", SpaceID: "1", SpaceKey: "DOCS", Title: "TooBig", BodyStorage: strings.Repeat("X", 2000)})
			fake.AddPage(&confluencetest.FakePage{ID: "4", SpaceID: "1", SpaceKey: "DOCS", Title: "Normal4", BodyStorage: strings.Repeat("d", 80)})

			c, err := fake.Client(func(o *confluence.Options) {
				o.MaxAnswerBytes = 900
			})
			if err != nil {
				t.Fatal(err)
			}

			// First call with PageSize=4 halves down until pages fit.
			var seen []string
			var skippedID string
			var sawHalved bool
			var cur confluence.Cursor
			for {
				pg, err := c.ListPagesPage(ctx, confluence.PageListRequest{
					SpaceID:     "1",
					SpaceKey:    "DOCS",
					IncludeBody: true,
					PageSize:    4,
					Cursor:      cur,
				})
				if pg.HalvedTo > 0 {
					sawHalved = true
				}
				if err != nil {
					if confluence.KindOf(err) != confluence.ErrTooLarge || len(pg.Pages) != 1 || pg.HalvedTo != 1 {
						t.Fatalf("unexpected error: pg=%+v err=%v", pg, err)
					}
					skippedID = string(pg.Pages[0].ID)
					if pg.IsLast {
						break
					}
					cur = pg.Next
					continue
				}
				for _, p := range pg.Pages {
					seen = append(seen, string(p.ID))
				}
				if pg.IsLast {
					break
				}
				cur = pg.Next
			}
			if !sawHalved || skippedID != "3" || !slices.Equal(seen, []string{"1", "2", "4"}) {
				t.Fatalf("halved=%v skipped=%q seen=%v", sawHalved, skippedID, seen)
			}
		})
	}
}

func TestSpaceKeyLookupAndMissingCountTotal(t *testing.T) {
	ctx := context.Background()
	fake := confluencetest.New(confluence.KindCloud)
	fake.AddSpace(&confluencetest.FakeSpace{ID: "2024", Key: "OTHER", Name: "Other"})
	fake.AddSpace(&confluencetest.FakeSpace{ID: "9999", Key: "2024", Name: "Year 2024"})
	fake.AddPage(&confluencetest.FakePage{ID: "1", SpaceID: "9999", SpaceKey: "2024", Title: "Home"})

	c, err := fake.Client()
	if err != nil {
		t.Fatal(err)
	}

	// Digit-only key resolves to the space with that key, not the space with that numeric ID.
	spKey, err := c.Space(ctx, "2024")
	if err != nil || spKey.ID != "9999" || spKey.Key != "2024" {
		t.Fatalf("Space(2024) = %+v, %v", spKey, err)
	}
	spID, err := c.SpaceByID(ctx, "2024")
	if err != nil || spID.ID != "2024" || spID.Key != "OTHER" {
		t.Fatalf("SpaceByID(2024) = %+v, %v", spID, err)
	}
	_, skip, err := c.CheckSpaceAccess(ctx, "2025")
	if err != nil || skip == nil || skip.Key != "2025" || skip.ID != "" {
		t.Fatalf("CheckSpaceAccess(2025) = %+v, %v", skip, err)
	}

	// Mismatched key returned in results yields ErrNotFound instead of Results[0].
	hc := &http.Client{Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
		return jsonResp(r, http.StatusOK, `{"results":[{"id":"1","key":"WRONG","name":"Wrong"}]}`), nil
	})}
	cBad, err := confluence.New(confluence.Options{
		Kind:    confluence.KindCloud,
		BaseURL: "https://team.example.atlassian.net",
		Email:   "importer@example.com",
		Token:   testToken("cloud"),
		Policy:  outbound.Policy{AllowPrivate: true},
		HTTP:    hc,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cBad.Space(ctx, "RIGHT"); confluence.KindOf(err) != confluence.ErrNotFound {
		t.Fatalf("mismatched Space(RIGHT) err = %v, want ErrNotFound", err)
	}

	// Missing total field in search response returns HasTotal=false (not 0) on both Cloud and Server.
	fake.SetOmitSearchTotal(true)
	cnt, err := c.CountPages(ctx, "2024")
	if err != nil || cnt.HasTotal {
		t.Fatalf("Cloud omitted total CountPages = %+v, %v", cnt, err)
	}
	srvFake := confluencetest.New(confluence.KindServer)
	srvFake.SetOmitSearchTotal(true)
	srvFake.AddSpace(&confluencetest.FakeSpace{ID: "1", Key: "ENG", Name: "Eng"})
	srvFake.AddPage(&confluencetest.FakePage{ID: "1", SpaceID: "1", SpaceKey: "ENG", Title: "Home"})
	sc, err := srvFake.Client()
	if err != nil {
		t.Fatal(err)
	}
	cnt, err = sc.CountPages(ctx, "ENG")
	if err != nil || cnt.HasTotal {
		t.Fatalf("Server omitted total CountPages = %+v, %v", cnt, err)
	}
}
