package jira_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/jira"
	"github.com/emresimseeek/kura/internal/jira/jiratest"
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

func TestAddressPolicyAndMetadata(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"baseUrl":"http://localhost","version":"10.0.0","deploymentType":"Server"}`))
	}))
	defer srv.Close()
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	allowedHP := net.JoinHostPort("127.0.0.1", port)

	// Private literal refused without KURA_IMPORT_PRIVATE_HOSTS.
	_, err := jira.New(jira.Options{
		Kind:    jira.KindServer,
		BaseURL: srv.URL,
		Token:   testToken("srv"),
	})
	if jira.KindOf(err) != jira.ErrBlocked || !errors.Is(err, outbound.ErrBlockedAddress) {
		t.Fatalf("private literal without setting: err = %v", err)
	}
	wantMsg := err.Error()
	if !strings.Contains(wantMsg, "KURA_IMPORT_PRIVATE_HOSTS") {
		t.Fatalf("refusal does not name KURA_IMPORT_PRIVATE_HOSTS: %q", wantMsg)
	}

	// Hostname resolving to a private address is refused without the setting,
	// with the exact same refusal message.
	privateDNSClient, err := jira.New(jira.Options{
		Kind:    jira.KindServer,
		BaseURL: "https://private.example.com",
		Token:   testToken("srv"),
		Policy: outbound.Policy{
			Resolver: stubResolver{addrs: map[string][]netip.Addr{
				"private.example.com": {netip.MustParseAddr("10.0.4.7")},
			}},
		},
	})
	if err != nil {
		t.Fatalf("New for public hostname failed: %v", err)
	}
	_, err = privateDNSClient.ServerInfo(context.Background())
	if jira.KindOf(err) != jira.ErrBlocked || err.Error() != wantMsg {
		t.Fatalf("private DNS refusal = %v, want %q", err, wantMsg)
	}

	// Metadata addresses are refused even when listed in AllowedPrivateHosts,
	// both as literals and via DNS.
	for _, metaIP := range []string{"169.254.169.254", "168.63.129.16", "100.100.100.200", "fe80::1", "fd00:ec2::254"} {
		hp := net.JoinHostPort(metaIP, "80")
		_, err := jira.New(jira.Options{
			Kind:    jira.KindServer,
			BaseURL: "http://" + hp,
			Token:   testToken("srv"),
			Policy:  outbound.Policy{AllowedPrivateHosts: []string{hp}},
		})
		if jira.KindOf(err) != jira.ErrBlocked || err.Error() != wantMsg {
			t.Errorf("metadata literal %s: err = %v, want %q", metaIP, err, wantMsg)
		}

		c, err := jira.New(jira.Options{
			Kind:    jira.KindServer,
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
		if _, err := c.ServerInfo(context.Background()); jira.KindOf(err) != jira.ErrBlocked || err.Error() != wantMsg {
			t.Errorf("metadata DNS %s: err = %v, want %q", metaIP, err, wantMsg)
		}
	}

	// Allowed exact host:port reaches the local server over plain http.
	okClient, err := jira.New(jira.Options{
		Kind:    jira.KindServer,
		BaseURL: srv.URL,
		Token:   testToken("srv"),
		Policy:  outbound.Policy{AllowedPrivateHosts: []string{allowedHP}},
	})
	if err != nil {
		t.Fatalf("allowed host rejected: %v", err)
	}
	info, err := okClient.ServerInfo(context.Background())
	if err != nil || info.DeploymentType != "Server" {
		t.Fatalf("ServerInfo = %+v, %v", info, err)
	}

	// Self-hosted rejects email/password style configuration.
	if _, err := jira.New(jira.Options{
		Kind:    jira.KindServer,
		BaseURL: srv.URL,
		Email:   "user@example.com",
		Token:   testToken("srv"),
		Policy:  outbound.Policy{AllowedPrivateHosts: []string{allowedHP}},
	}); jira.KindOf(err) != jira.ErrAuth {
		t.Fatalf("server with email err = %v, want ErrAuth", err)
	}

	// Cloud accepts api.atlassian.com/ex/jira/{cloudId} and rejects other paths on that host.
	if _, err := jira.New(jira.Options{
		Kind:    jira.KindCloud,
		BaseURL: "https://api.atlassian.com/ex/jira/11111111-2222-3333-4444-555555555555",
		Email:   "importer@example.com",
		Token:   testToken("cloud"),
	}); err != nil {
		t.Fatalf("valid Cloud gateway URL refused: %v", err)
	}
	if _, err := jira.New(jira.Options{
		Kind:    jira.KindCloud,
		BaseURL: "https://api.atlassian.com/other/path",
		Email:   "importer@example.com",
		Token:   testToken("cloud"),
	}); err == nil {
		t.Fatal("invalid Cloud gateway URL accepted")
	}
}

func TestTokenIsolationAndNoRedirects(t *testing.T) {
	var otherHits atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		otherHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer other.Close()

	tok := testToken("secret")
	fake := jiratest.New(jira.KindServer)
	fake.SetAuth("", tok)
	var srv *httptest.Server
	srv = httptest.NewServer(fake)
	defer srv.Close()
	fake.SetBaseURL(srv.URL + "/jira")

	_, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	allowedHP := net.JoinHostPort("127.0.0.1", port)
	client, err := jira.New(jira.Options{
		Kind:    jira.KindServer,
		BaseURL: srv.URL + "/jira",
		Token:   tok,
		Policy:  outbound.Policy{AllowedPrivateHosts: []string{allowedHP}},
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	// Redirect on JSON endpoint is not followed and does not forward the token.
	fake.QueueFault(jiratest.Fault{
		Status:   http.StatusFound,
		Location: other.URL + "/steal",
		Body:     "redirecting " + tok,
	})
	_, err = client.Myself(context.Background())
	if jira.KindOf(err) != jira.ErrRedirect {
		t.Fatalf("redirect err = %v, want ErrRedirect", err)
	}
	if strings.Contains(err.Error(), tok) || strings.Contains(err.Error(), other.URL) {
		t.Fatalf("redirect error leaked sensitive text: %q", err)
	}

	// Redirect on attachment download is not followed.
	fake.QueueFault(jiratest.Fault{
		Status:   http.StatusSeeOther,
		Location: other.URL + "/file",
		Body:     "moved " + tok,
	})
	var buf bytes.Buffer
	_, err = client.DownloadAttachment(context.Background(), jira.Attachment{
		ID:      "1",
		Content: srv.URL + "/jira/secure/attachment/1/a.txt",
	}, 1024, &buf)
	if jira.KindOf(err) != jira.ErrRedirect {
		t.Fatalf("attachment redirect err = %v, want ErrRedirect", err)
	}

	// Attachment URL on another host or sibling prefix is refused before sending the token.
	for _, badURL := range []string{
		other.URL + "/jira/secure/attachment/1/a.txt",
		srv.URL + "/jira-other/secure/attachment/1/a.txt",
		srv.URL + "/jira/../other/a.txt",
		srv.URL + "/jira/secure/attachment/%2e%2e/a.txt",
	} {
		_, err = client.DownloadAttachment(context.Background(), jira.Attachment{
			ID:      "1",
			Content: badURL,
		}, 1024, &buf)
		if jira.KindOf(err) != jira.ErrBlocked {
			t.Errorf("bad attachment URL %q: err = %v, want ErrBlocked", badURL, err)
		}
	}
	if otherHits.Load() != 0 {
		t.Fatalf("token or request reached another host (%d hits)", otherHits.Load())
	}
}

func TestCloudReadingAndPagination(t *testing.T) {
	ctx := context.Background()
	fake := jiratest.New(jira.KindCloud)
	fake.SetPageSize(2)
	fake.SetEmbeddedLimit(1)
	fake.AddProject(jira.Project{ID: "1", Key: "OPS", Name: "Ops"})
	fake.AddProject(jira.Project{ID: "2", Key: "ENG", Name: "Eng"})
	fake.AddProject(jira.Project{ID: "3", Key: "SEC", Name: "Sec"})
	fake.AddField(jira.Field{ID: "customfield_10020", Name: "Sprint", Custom: true, Schema: jira.FieldSchema{Type: "array", Custom: "com.pyxis.greenhopper.jira:gh-sprint"}})
	fake.SetIssueTypes("OPS", []jira.IssueType{{ID: "1", Name: "Epic", HierarchyLevel: 1}, {ID: "2", Name: "Task"}})
	fake.SetStatuses("OPS", []jira.IssueTypeWithStatuses{{ID: "2", Name: "Task", Statuses: []jira.Status{{ID: "1", Name: "Todo", StatusCategory: jira.StatusCategory{Key: "new"}}}}})
	fake.SetPriorities([]jira.Priority{{ID: "1", Name: "High"}})
	fake.SetResolutions([]jira.Resolution{{ID: "1", Name: "Done"}})
	fake.SetComponents("OPS", []jira.Component{{ID: "1", Name: "API"}, {ID: "2", Name: "UI"}, {ID: "3", Name: "DB"}})
	fake.SetVersions("OPS", []jira.Version{{ID: "1", Name: "v1"}, {ID: "2", Name: "v2"}, {ID: "3", Name: "v3"}})
	fake.AddSprint(jira.Sprint{ID: 7, Name: "Sprint 7", State: "active", OriginBoardID: 3})

	for i := 1; i <= 5; i++ {
		key := fmt.Sprintf("OPS-%d", i)
		iss := jiratest.FakeIssue{
			ID:     strconv.Itoa(100 + i),
			Key:    key,
			Fields: map[string]any{"summary": "Issue " + key},
			Changelogs: []jira.Changelog{
				{ID: fmt.Sprintf("cl-%d", i), Created: "2026-03-01T10:00:00Z", Items: []jira.ChangeItem{{Field: "status", ToString: "Done"}}},
			},
		}
		if i == 1 {
			iss.Comments = []jira.Comment{{ID: "c1"}, {ID: "c2"}, {ID: "c3"}}
			iss.Worklogs = []jira.Worklog{{ID: "w1", TimeSpentSeconds: 60}, {ID: "w2", TimeSpentSeconds: 120}, {ID: "w3", TimeSpentSeconds: 180}}
			iss.RemoteLinks = []jira.RemoteLink{{ID: 9, Object: jira.RemoteObject{URL: "https://docs.example.com", Title: "Docs"}}}
			iss.Attachments = []jiratest.FakeAttachment{{Meta: jira.Attachment{ID: "55", Filename: "note.txt", MimeType: "text/plain"}, Data: []byte("hello cloud")}}
		}
		fake.AddIssue("OPS", iss)
	}

	c, err := fake.JiraClient()
	if err != nil {
		t.Fatalf("JiraClient failed: %v", err)
	}
	if _, err := c.Myself(ctx); err != nil {
		t.Fatalf("Myself: %v", err)
	}
	projs, err := c.Projects(ctx)
	if err != nil || len(projs) != 3 {
		t.Fatalf("Projects = %d, %v", len(projs), err)
	}
	if comps, err := c.Components(ctx, "OPS"); err != nil || len(comps) != 3 {
		t.Fatalf("Components = %d, %v", len(comps), err)
	}
	if vers, err := c.Versions(ctx, "OPS"); err != nil || len(vers) != 3 {
		t.Fatalf("Versions = %d, %v", len(vers), err)
	}
	if count, err := c.ApproximateCount(ctx, "OPS"); err != nil || count != 5 {
		t.Fatalf("ApproximateCount = %d, %v", count, err)
	}
	if types, err := c.IssueTypes(ctx, "1"); err != nil || len(types) != 2 || types[0].HierarchyLevel != 1 {
		t.Fatalf("IssueTypes = %+v, %v", types, err)
	}
	if sp, err := c.Sprint(ctx, 7); err != nil || sp.BoardID != 3 {
		t.Fatalf("Sprint = %+v, %v", sp, err)
	}
	if _, err := c.Fields(ctx); err != nil {
		t.Fatalf("Fields: %v", err)
	}
	if _, err := c.ProjectStatuses(ctx, "OPS"); err != nil {
		t.Fatalf("ProjectStatuses: %v", err)
	}
	if _, err := c.Priorities(ctx); err != nil {
		t.Fatalf("Priorities: %v", err)
	}
	if _, err := c.Resolutions(ctx); err != nil {
		t.Fatalf("Resolutions: %v", err)
	}

	var keys []string
	var first jira.Issue
	var cur jira.Cursor
	for {
		page, err := c.SearchPage(ctx, jira.SearchRequest{ProjectKey: "OPS", Fields: []string{"summary", "comment", "worklog", "attachment"}, PageSize: 2, Cursor: cur})
		if err != nil {
			t.Fatalf("SearchPage: %v", err)
		}
		for _, iss := range page.Issues {
			if first.ID == "" {
				first = iss
			}
			keys = append(keys, iss.Key)
		}
		if page.IsLast {
			break
		}
		cur = page.Next
	}
	wantKeys := []string{"OPS-1", "OPS-2", "OPS-3", "OPS-4", "OPS-5"}
	if !slices.Equal(keys, wantKeys) {
		t.Fatalf("keys = %v, want %v", keys, wantKeys)
	}

	// Fetch remaining comments and worklogs beyond embedded page.
	var embC jira.CommentPage
	_ = json.Unmarshal(first.Fields["comment"], &embC)
	allC, err := c.RemainingComments(ctx, first.Key, embC)
	if err != nil || len(allC) != 3 {
		t.Fatalf("RemainingComments = %d, %v", len(allC), err)
	}
	var embW jira.WorklogPage
	_ = json.Unmarshal(first.Fields["worklog"], &embW)
	allW, err := c.RemainingWorklogs(ctx, first.Key, embW)
	if err != nil || len(allW) != 3 {
		t.Fatalf("RemainingWorklogs = %d, %v", len(allW), err)
	}
	links, err := c.RemoteLinks(ctx, first.Key)
	if err != nil || len(links) != 1 || links[0].Object.URL != "https://docs.example.com" {
		t.Fatalf("RemoteLinks = %+v, %v", links, err)
	}

	// Bulk changelog pages across all issues.
	var clCount int
	var clTok string
	for {
		cl, err := c.BulkChangelogs(ctx, []string{"101", "102", "103", "104", "105"}, 2, clTok)
		if err != nil {
			t.Fatalf("BulkChangelogs: %v", err)
		}
		clCount += len(cl.IssueChangeLogs)
		if cl.NextPageToken == "" {
			break
		}
		clTok = cl.NextPageToken
	}
	if clCount != 5 {
		t.Fatalf("BulkChangelogs count = %d, want 5", clCount)
	}

	// Cloud attachment download uses ?redirect=false and streams bytes.
	var attBuf bytes.Buffer
	n, err := c.DownloadAttachment(ctx, jira.Attachment{ID: "55", Filename: "note.txt"}, 100, &attBuf)
	if err != nil || n != 11 || attBuf.String() != "hello cloud" {
		t.Fatalf("DownloadAttachment = %d, %q, %v", n, attBuf.String(), err)
	}
	// Too-large attachment rejected before reading more than maxBytes.
	attBuf.Reset()
	if _, err := c.DownloadAttachment(ctx, jira.Attachment{ID: "55", Filename: "note.txt"}, 5, &attBuf); jira.KindOf(err) != jira.ErrTooLarge {
		t.Fatalf("oversized attachment err = %v, want ErrTooLarge", err)
	}

	// Expired nextPageToken maps to ErrTokenExpired.
	page1, err := c.SearchPage(ctx, jira.SearchRequest{ProjectKey: "OPS", PageSize: 2})
	if err != nil || page1.IsLast {
		t.Fatalf("page1 = %+v, %v", page1, err)
	}
	fake.SetExpireNextPageTokens(true)
	if _, err := c.SearchPage(ctx, jira.SearchRequest{ProjectKey: "OPS", PageSize: 2, Cursor: page1.Next}); jira.KindOf(err) != jira.ErrTokenExpired {
		t.Fatalf("expired token err = %v, want ErrTokenExpired", err)
	}

	// Ensure every call made was strictly read-only.
	for _, call := range fake.Calls() {
		if call.Method == http.MethodGet {
			continue
		}
		if call.Method == http.MethodPost && (call.Path == "/rest/api/3/search/jql" || call.Path == "/rest/api/3/search/approximate-count" || call.Path == "/rest/api/3/changelog/bulkfetch") {
			continue
		}
		t.Fatalf("unexpected non-read call: %s %s", call.Method, call.Path)
	}
}

func TestServerKeyPaginationAndDeletedCursor(t *testing.T) {
	ctx := context.Background()
	fake := jiratest.New(jira.KindServer)
	fake.SetMaxResultWindow(3)
	fake.SetPageSize(2)
	fake.AddProject(jira.Project{ID: "1", Key: "OPS", Name: "Ops"})
	for i := 1; i <= 7; i++ {
		fake.AddIssue("OPS", jiratest.FakeIssue{
			ID:     strconv.Itoa(i),
			Key:    fmt.Sprintf("OPS-%d", i),
			Fields: map[string]any{"summary": fmt.Sprintf("Item %d", i)},
		})
	}
	c, err := fake.JiraClient()
	if err != nil {
		t.Fatalf("JiraClient failed: %v", err)
	}

	// Read past maxResultWindow=3 across 7 issues using key > LAST.
	var got []string
	var cur jira.Cursor
	for i := range 10 {
		page, err := c.SearchPage(ctx, jira.SearchRequest{ProjectKey: "OPS", PageSize: 2, Cursor: cur, Expand: []string{"changelog"}})
		if err != nil {
			t.Fatalf("page %d: %v", i, err)
		}
		for _, iss := range page.Issues {
			got = append(got, iss.Key)
		}
		// Delete OPS-2 right after reading it so the next key > OPS-2 steps back to OPS-1.
		if i == 0 {
			fake.DeleteIssue("OPS-2")
		}
		if page.IsLast {
			break
		}
		cur = page.Next
	}
	want := []string{"OPS-1", "OPS-2", "OPS-3", "OPS-4", "OPS-5", "OPS-6", "OPS-7"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestCursor400WithoutTextMatching(t *testing.T) {
	ctx := context.Background()

	// Multiple moved and deleted keys in a row (including Data Center's real moved-key
	// message and a non-English message) step back to the last surviving key.
	for _, tc := range []struct {
		name     string
		errMsg   string
		mutate   func(*jiratest.Fake)
		wantTail []string
	}{
		{
			name: "moved and deleted run with real moved message",
			mutate: func(f *jiratest.Fake) {
				f.MoveIssue("OPS-4")
				f.DeleteIssue("OPS-3")
				f.MoveIssue("OPS-2")
			},
			wantTail: []string{"OPS-5", "OPS-6", "OPS-7"},
		},
		{
			name:   "non-English cursor error",
			errMsg: "Der Vorgang mit dem Schlüssel existiert nicht.",
			mutate: func(f *jiratest.Fake) {
				f.MoveIssue("OPS-4")
			},
			wantTail: []string{"OPS-5", "OPS-6", "OPS-7"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := jiratest.New(jira.KindServer)
			fake.SetMaxResultWindow(10)
			fake.SetPageSize(4)
			fake.AddProject(jira.Project{ID: "1", Key: "OPS", Name: "Ops"})
			for i := 1; i <= 7; i++ {
				fake.AddIssue("OPS", jiratest.FakeIssue{
					ID:     strconv.Itoa(i),
					Key:    fmt.Sprintf("OPS-%d", i),
					Fields: map[string]any{"summary": fmt.Sprintf("Item %d", i)},
				})
			}
			if tc.errMsg != "" {
				fake.SetKeyCursorError(tc.errMsg)
			}
			c, err := fake.JiraClient()
			if err != nil {
				t.Fatalf("JiraClient failed: %v", err)
			}
			page1, err := c.SearchPage(ctx, jira.SearchRequest{ProjectKey: "OPS", PageSize: 4})
			if err != nil || page1.IsLast {
				t.Fatalf("page1 = %+v, %v", page1, err)
			}
			tc.mutate(fake)
			page2, err := c.SearchPage(ctx, jira.SearchRequest{ProjectKey: "OPS", PageSize: 4, Cursor: page1.Next})
			if err != nil {
				t.Fatalf("page2 failed: %v", err)
			}
			var tail []string
			for _, iss := range page2.Issues {
				tail = append(tail, iss.Key)
			}
			if !slices.Equal(tail, tc.wantTail) {
				t.Fatalf("tail = %v, want %v", tail, tc.wantTail)
			}
		})
	}

	// If the Server query without the cursor also returns 400, report ErrBadResponse (not ErrInvalidKeyCursor).
	fakeSrv := jiratest.New(jira.KindServer)
	fakeSrv.AddProject(jira.Project{ID: "1", Key: "OPS", Name: "Ops"})
	fakeSrv.AddIssue("OPS", jiratest.FakeIssue{ID: "1", Key: "OPS-1"})
	cSrv, _ := fakeSrv.JiraClient()
	fakeSrv.QueueFault(
		jiratest.Fault{Status: http.StatusBadRequest, Body: `{"errorMessages":["Ungültige JQL"]}`},
		jiratest.Fault{Status: http.StatusBadRequest, Body: `{"errorMessages":["Ungültige JQL"]}`},
	)
	_, err := cSrv.SearchPage(ctx, jira.SearchRequest{
		ProjectKey: "OPS",
		Cursor:     jira.Cursor{AfterKey: "OPS-1", PrevKeys: []string{"OPS-1"}},
	})
	if jira.KindOf(err) != jira.ErrBadResponse {
		t.Fatalf("server bad query without cursor err = %v, want ErrBadResponse", err)
	}

	// Cloud 400 with nextPageToken and non-English text maps to ErrTokenExpired when base query succeeds.
	fakeCloud := jiratest.New(jira.KindCloud)
	fakeCloud.AddIssue("OPS", jiratest.FakeIssue{ID: "1", Key: "OPS-1"})
	cCloud, _ := fakeCloud.JiraClient()
	fakeCloud.QueueFault(jiratest.Fault{
		Status: http.StatusBadRequest,
		Body:   `{"errorMessages":["Sayfa belirteci geçersiz"]}`,
	})
	_, err = cCloud.SearchPage(ctx, jira.SearchRequest{
		ProjectKey: "OPS",
		Cursor:     jira.Cursor{NextPageToken: "expired-tok"},
	})
	if jira.KindOf(err) != jira.ErrTokenExpired {
		t.Fatalf("cloud non-English token 400 err = %v, want ErrTokenExpired", err)
	}

	// If the Cloud query without nextPageToken also returns 400, report ErrBadResponse.
	fakeCloud.QueueFault(
		jiratest.Fault{Status: http.StatusBadRequest, Body: `{"errorMessages":["Bad JQL"]}`},
		jiratest.Fault{Status: http.StatusBadRequest, Body: `{"errorMessages":["Bad JQL"]}`},
	)
	_, err = cCloud.SearchPage(ctx, jira.SearchRequest{
		ProjectKey: "OPS",
		Cursor:     jira.Cursor{NextPageToken: "some-tok"},
	})
	if jira.KindOf(err) != jira.ErrBadResponse {
		t.Fatalf("cloud bad query without token err = %v, want ErrBadResponse", err)
	}
}

func TestOversizedJSONPageHalving(t *testing.T) {
	ctx := context.Background()
	fake := jiratest.New(jira.KindCloud)
	for i := 1; i <= 4; i++ {
		fake.AddIssue("OPS", jiratest.FakeIssue{
			ID:     strconv.Itoa(i),
			Key:    fmt.Sprintf("OPS-%d", i),
			Fields: map[string]any{"summary": strings.Repeat("a", 400)},
		})
	}
	c, err := fake.JiraClient(func(opts *jira.Options) {
		opts.MaxAnswerBytes = 900
	})
	if err != nil {
		t.Fatalf("JiraClient failed: %v", err)
	}
	page, err := c.SearchPage(ctx, jira.SearchRequest{ProjectKey: "OPS", PageSize: 4})
	if err != nil {
		t.Fatalf("expected halving to succeed, got %v", err)
	}
	if len(page.Issues) != 1 || page.HalvedTo != 1 {
		t.Fatalf("len=%d HalvedTo=%d, want 1 and 1", len(page.Issues), page.HalvedTo)
	}

	// A single oversized issue returns its key and next cursor alongside ErrTooLarge
	// so reading continues with the following issues, on both Cloud and Server.
	for _, kind := range []jira.Kind{jira.KindCloud, jira.KindServer} {
		t.Run(string(kind), func(t *testing.T) {
			f := jiratest.New(kind)
			f.AddProject(jira.Project{ID: "1", Key: "OPS", Name: "Ops"})
			f.AddIssue("OPS", jiratest.FakeIssue{
				ID:     "1",
				Key:    "OPS-1",
				Fields: map[string]any{"summary": strings.Repeat("x", 400)},
			})
			f.AddIssue("OPS", jiratest.FakeIssue{
				ID:     "2",
				Key:    "OPS-2",
				Fields: map[string]any{"summary": "ok 2"},
			})
			f.AddIssue("OPS", jiratest.FakeIssue{
				ID:     "3",
				Key:    "OPS-3",
				Fields: map[string]any{"summary": "ok 3"},
			})
			cl, err := f.JiraClient(func(opts *jira.Options) {
				opts.MaxAnswerBytes = 320
			})
			if err != nil {
				t.Fatalf("JiraClient failed: %v", err)
			}
			var skipped []string
			var got []string
			var cur jira.Cursor
			for range 5 {
				p, err := cl.SearchPage(ctx, jira.SearchRequest{ProjectKey: "OPS", PageSize: 4, Fields: []string{"summary"}, Cursor: cur})
				if err != nil {
					if jira.KindOf(err) != jira.ErrTooLarge {
						t.Fatalf("unexpected error: %v", err)
					}
					if len(p.Issues) != 1 || p.Issues[0].Key == "" {
						t.Fatalf("ErrTooLarge page = %+v, want issue key", p)
					}
					skipped = append(skipped, p.Issues[0].Key)
				} else {
					for _, iss := range p.Issues {
						got = append(got, iss.Key)
					}
				}
				if p.IsLast {
					break
				}
				cur = p.Next
			}
			if !slices.Equal(skipped, []string{"OPS-1"}) || !slices.Equal(got, []string{"OPS-2", "OPS-3"}) {
				t.Fatalf("skipped=%v got=%v, want [OPS-1] and [OPS-2 OPS-3]", skipped, got)
			}
		})
	}
}

func TestIssueChangelog(t *testing.T) {
	ctx := context.Background()

	// Cloud pages /rest/api/3/issue/{key}/changelog until IsLast.
	cloud := jiratest.New(jira.KindCloud)
	cloud.SetPageSize(2)
	var entries []jira.Changelog
	for i := 1; i <= 5; i++ {
		entries = append(entries, jira.Changelog{ID: fmt.Sprintf("c%d", i)})
	}
	cloud.AddIssue("OPS", jiratest.FakeIssue{ID: "1", Key: "OPS-1", Changelogs: entries})
	cc, _ := cloud.JiraClient()
	var gotCloud []string
	startAt := 0
	for range 5 {
		page, err := cc.IssueChangelog(ctx, "OPS-1", startAt, 2)
		if err != nil {
			t.Fatalf("cloud IssueChangelog: %v", err)
		}
		for _, h := range page.Histories {
			gotCloud = append(gotCloud, h.ID)
		}
		if page.IsLast {
			break
		}
		startAt += len(page.Histories)
	}
	if !slices.Equal(gotCloud, []string{"c1", "c2", "c3", "c4", "c5"}) {
		t.Fatalf("cloud changelog = %v", gotCloud)
	}

	// Server sets IsLast on full embedded history and handles startAt at or past end.
	srv := jiratest.New(jira.KindServer)
	srv.AddIssue("OPS", jiratest.FakeIssue{ID: "1", Key: "OPS-1", Changelogs: entries[:3]})
	srv.AddIssue("OPS", jiratest.FakeIssue{ID: "2", Key: "OPS-2"})
	sc, _ := srv.JiraClient()

	full, err := sc.IssueChangelog(ctx, "OPS-1", 0, 2)
	if err != nil || !full.IsLast || len(full.Histories) != 3 {
		t.Fatalf("server full changelog = %+v, %v", full, err)
	}
	mid, err := sc.IssueChangelog(ctx, "OPS-1", 2, 2)
	if err != nil || !mid.IsLast || len(mid.Histories) != 1 || mid.Histories[0].ID != "c3" || mid.StartAt != 2 {
		t.Fatalf("server mid changelog = %+v, %v", mid, err)
	}
	past, err := sc.IssueChangelog(ctx, "OPS-1", 3, 2)
	if err != nil || !past.IsLast || len(past.Histories) != 0 {
		t.Fatalf("server past-end changelog = %+v, %v", past, err)
	}
	empty, err := sc.IssueChangelog(ctx, "OPS-2", 0, 2)
	if err != nil || !empty.IsLast || len(empty.Histories) != 0 {
		t.Fatalf("server empty changelog = %+v, %v", empty, err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func jsonResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestRemainingCommentsAndWorklogsNewestAndDeleted(t *testing.T) {
	ctx := context.Background()
	fake := jiratest.New(jira.KindCloud)
	fake.SetPageSize(2)
	fake.AddIssue("OPS", jiratest.FakeIssue{
		ID:       "1",
		Key:      "OPS-1",
		Comments: []jira.Comment{{ID: "c1"}, {ID: "c2"}, {ID: "c3"}},
		Worklogs: []jira.Worklog{{ID: "w1"}, {ID: "w2"}, {ID: "w3"}},
	})
	c, _ := fake.JiraClient()

	// Embedded holds newest entries (StartAt != 0) and c1/w1 are deleted before reading the rest.
	fake.DeleteComment("OPS-1", "c1")
	gotC, err := c.RemainingComments(ctx, "OPS-1", jira.CommentPage{
		StartAt: 2, Total: 3, Comments: []jira.Comment{{ID: "c3"}},
	})
	if err != nil {
		t.Fatalf("RemainingComments: %v", err)
	}
	var cIDs []string
	for _, cm := range gotC {
		cIDs = append(cIDs, cm.ID)
	}
	if !slices.Equal(cIDs, []string{"c2", "c3"}) {
		t.Fatalf("comments = %v, want [c2 c3]", cIDs)
	}

	fake.DeleteWorklog("OPS-1", "w1")
	gotW, err := c.RemainingWorklogs(ctx, "OPS-1", jira.WorklogPage{
		StartAt: 2, Total: 3, Worklogs: []jira.Worklog{{ID: "w3"}},
	})
	if err != nil {
		t.Fatalf("RemainingWorklogs: %v", err)
	}
	var wIDs []string
	for _, wl := range gotW {
		wIDs = append(wIDs, wl.ID)
	}
	if !slices.Equal(wIDs, []string{"w2", "w3"}) {
		t.Fatalf("worklogs = %v, want [w2 w3]", wIDs)
	}

	// Overlapping pages drop repeated IDs (e.g. an insertion shifted pagination offset).
	overlap, err := jira.New(jira.Options{
		Kind:    jira.KindCloud,
		BaseURL: "https://team.example.atlassian.net",
		Email:   "importer@example.com",
		Token:   testToken("cloud"),
		HTTP: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Query().Get("startAt") == "0" {
				return jsonResponse(http.StatusOK, `{"startAt":0,"maxResults":2,"total":3,"comments":[{"id":"c1"},{"id":"c2"}]}`), nil
			}
			return jsonResponse(http.StatusOK, `{"startAt":2,"maxResults":2,"total":3,"comments":[{"id":"c2"},{"id":"c3"}]}`), nil
		})},
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	deduped, err := overlap.RemainingComments(ctx, "OPS-1", jira.CommentPage{
		StartAt: 0, Total: 3, Comments: []jira.Comment{{ID: "c3"}},
	})
	if err != nil {
		t.Fatalf("overlap RemainingComments: %v", err)
	}
	cIDs = nil
	for _, cm := range deduped {
		cIDs = append(cIDs, cm.ID)
	}
	if !slices.Equal(cIDs, []string{"c1", "c2", "c3"}) {
		t.Fatalf("deduped comments = %v, want [c1 c2 c3]", cIDs)
	}
}

func TestCollectionBoundsAndEndlessPages(t *testing.T) {
	ctx := context.Background()
	callers := []struct {
		name string
		run  func(*jira.Client) error
	}{
		{"Projects", func(c *jira.Client) error { _, err := c.Projects(ctx); return err }},
		{"Components", func(c *jira.Client) error { _, err := c.Components(ctx, "OPS"); return err }},
		{"Versions", func(c *jira.Client) error { _, err := c.Versions(ctx, "OPS"); return err }},
		{"RemainingComments", func(c *jira.Client) error {
			_, err := c.RemainingComments(ctx, "OPS-1", jira.CommentPage{Total: 100})
			return err
		}},
		{"RemainingWorklogs", func(c *jira.Client) error {
			_, err := c.RemainingWorklogs(ctx, "OPS-1", jira.WorklogPage{Total: 100})
			return err
		}},
	}

	makeEndless := func(unique bool, maxItems int, maxBytes int64) (*jira.Client, *atomic.Int32) {
		var calls atomic.Int32
		c, err := jira.New(jira.Options{
			Kind:           jira.KindCloud,
			BaseURL:        "https://team.example.atlassian.net",
			Email:          "importer@example.com",
			Token:          testToken("cloud"),
			MaxItems:       maxItems,
			MaxAnswerBytes: maxBytes,
			HTTP: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				n := calls.Add(1)
				id := "same"
				if unique {
					id = fmt.Sprintf("item-%d", n)
				}
				pad := ""
				if maxBytes > 0 {
					pad = strings.Repeat("p", 120)
				}
				switch {
				case strings.Contains(r.URL.Path, "/comment"):
					return jsonResponse(http.StatusOK, fmt.Sprintf(`{"startAt":0,"total":999999,"comments":[{"id":"%s","created":"%s"}]}`, id, pad)), nil
				case strings.Contains(r.URL.Path, "/worklog"):
					return jsonResponse(http.StatusOK, fmt.Sprintf(`{"startAt":0,"total":999999,"worklogs":[{"id":"%s","started":"%s"}]}`, id, pad)), nil
				default:
					return jsonResponse(http.StatusOK, fmt.Sprintf(`{"startAt":0,"total":999999,"isLast":false,"values":[{"id":"%s","key":"P%d","name":"%s"}]}`, id, n, pad)), nil
				}
			})},
		})
		if err != nil {
			t.Fatalf("New failed: %v", err)
		}
		return c, &calls
	}

	for _, tc := range callers {
		t.Run(tc.name+"/no_progress", func(t *testing.T) {
			c, calls := makeEndless(false, 100, 0)
			if err := tc.run(c); err != nil {
				t.Fatalf("expected stop without error, got %v", err)
			}
			if calls.Load() != 2 {
				t.Fatalf("calls = %d, want 2", calls.Load())
			}
		})
		t.Run(tc.name+"/max_items", func(t *testing.T) {
			c, _ := makeEndless(true, 3, 0)
			if err := tc.run(c); jira.KindOf(err) != jira.ErrTooLarge {
				t.Fatalf("err = %v, want ErrTooLarge", err)
			}
		})
		t.Run(tc.name+"/max_bytes", func(t *testing.T) {
			c, _ := makeEndless(true, 100, 350)
			if err := tc.run(c); jira.KindOf(err) != jira.ErrTooLarge {
				t.Fatalf("err = %v, want ErrTooLarge", err)
			}
		})
	}
}

type errBody struct {
	prefix []byte
	sent   bool
	err    error
}

func (b *errBody) Read(p []byte) (int, error) {
	if !b.sent {
		b.sent = true
		n := copy(p, b.prefix)
		return n, nil
	}
	return 0, b.err
}

func (b *errBody) Close() error { return nil }

type failWriter struct{ err error }

func (w failWriter) Write([]byte) (int, error) { return 0, w.err }

func TestBodyReadAndWriteErrors(t *testing.T) {
	ctx := context.Background()
	fake := jiratest.New(jira.KindCloud)
	fake.AddIssue("OPS", jiratest.FakeIssue{
		ID:          "1",
		Key:         "OPS-1",
		Attachments: []jiratest.FakeAttachment{{Meta: jira.Attachment{ID: "55", Filename: "a.bin"}, Data: []byte("hello world")}},
	})
	c, _ := fake.JiraClient()

	// Mid-body disconnect on JSON returns ErrUnreachable, not ErrBadResponse.
	fake.QueueFault(jiratest.Fault{
		Status:       http.StatusOK,
		Body:         `{"displayName":"Imp`,
		TruncateBody: true,
	})
	if _, err := c.Myself(ctx); jira.KindOf(err) != jira.ErrUnreachable {
		t.Fatalf("truncated JSON err = %v, want ErrUnreachable", err)
	}

	// Complete but broken JSON remains ErrBadResponse.
	fake.QueueFault(jiratest.Fault{Status: http.StatusOK, Body: `{broken`})
	if _, err := c.Myself(ctx); jira.KindOf(err) != jira.ErrBadResponse {
		t.Fatalf("broken JSON err = %v, want ErrBadResponse", err)
	}

	// Timeout while reading a JSON response body returns ErrUnreachable.
	cTimeout, _ := jira.New(jira.Options{
		Kind:    jira.KindCloud,
		BaseURL: "https://team.example.atlassian.net",
		Email:   "importer@example.com",
		Token:   testToken("cloud"),
		HTTP: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       &errBody{prefix: []byte(`{"displayName":"`), err: context.DeadlineExceeded},
			}, nil
		})},
	})
	if _, err := cTimeout.Myself(ctx); jira.KindOf(err) != jira.ErrUnreachable {
		t.Fatalf("mid-body timeout err = %v, want ErrUnreachable", err)
	}

	// Mid-body disconnect while downloading an attachment returns ErrUnreachable.
	var buf bytes.Buffer
	fake.QueueFault(jiratest.Fault{
		Status:       http.StatusOK,
		Body:         "part",
		TruncateBody: true,
	})
	if _, err := c.DownloadAttachment(ctx, jira.Attachment{ID: "55", Filename: "a.bin"}, 100, &buf); jira.KindOf(err) != jira.ErrUnreachable {
		t.Fatalf("truncated attachment err = %v, want ErrUnreachable", err)
	}

	// A local writer failure is returned directly and not misclassified as ErrUnreachable.
	errDiskFull := errors.New("disk full")
	_, err := c.DownloadAttachment(ctx, jira.Attachment{ID: "55", Filename: "a.bin"}, 100, failWriter{err: errDiskFull})
	if !errors.Is(err, errDiskFull) || jira.KindOf(err) != 0 {
		t.Fatalf("writer error = %v (kind %v), want direct errDiskFull", err, jira.KindOf(err))
	}
}

func TestRateLimitsNearLimitAndAuthStop(t *testing.T) {
	ctx := context.Background()

	// 429 with short Retry-After sleeps and retries.
	fake := jiratest.New(jira.KindCloud)
	fake.QueueFault(jiratest.Fault{Status: http.StatusTooManyRequests, RetryAfter: "15", Body: "slow down"})
	c, _ := fake.JiraClient()
	if _, err := c.Myself(ctx); err != nil {
		t.Fatalf("short Retry-After failed: %v", err)
	}
	if !slices.Equal(fake.Sleeps(), []time.Duration{15 * time.Second}) {
		t.Fatalf("sleeps = %v, want [15s]", fake.Sleeps())
	}

	// 429 with HTTP-date Retry-After > 60s returns ErrWait immediately without sleeping.
	fake2 := jiratest.New(jira.KindCloud)
	waitDate := fake2.Now().Add(120 * time.Second).UTC().Format(http.TimeFormat)
	fake2.QueueFault(jiratest.Fault{Status: http.StatusTooManyRequests, RetryAfter: waitDate, Body: "wait long"})
	c2, _ := fake2.JiraClient()
	_, err := c2.Myself(ctx)
	if jira.KindOf(err) != jira.ErrWait {
		t.Fatalf("long Retry-After err = %v, want ErrWait", err)
	}
	if len(fake2.Sleeps()) != 0 {
		t.Fatalf("long Retry-After must not sleep, slept %v", fake2.Sleeps())
	}
	if got := jira.WaitUntilOf(err); !got.Equal(fake2.Now().Add(120 * time.Second)) {
		t.Fatalf("WaitUntil = %v, want %v", got, fake2.Now().Add(120*time.Second))
	}

	// 429/503 without Retry-After backs off 2s, 4s, 8s, 16s then returns ErrWait(5m).
	fake3 := jiratest.New(jira.KindServer)
	for range 5 {
		fake3.QueueFault(jiratest.Fault{Status: http.StatusServiceUnavailable, Body: "busy"})
	}
	c3, _ := fake3.JiraClient()
	_, err = c3.Myself(ctx)
	if jira.KindOf(err) != jira.ErrWait {
		t.Fatalf("exhausted backoff err = %v, want ErrWait", err)
	}
	wantSleeps := []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second}
	if !slices.Equal(fake3.Sleeps(), wantSleeps) {
		t.Fatalf("backoff sleeps = %v, want %v", fake3.Sleeps(), wantSleeps)
	}
	if jira.WaitUntilOf(err).Sub(fake3.Now()) != jira.FallbackWait {
		t.Fatalf("fallback wait = %v, want %v", jira.WaitUntilOf(err).Sub(fake3.Now()), jira.FallbackWait)
	}

	// X-RateLimit-NearLimit: true pauses 1 second before the next request.
	fake4 := jiratest.New(jira.KindCloud)
	fake4.SetNearLimit(true)
	c4, _ := fake4.JiraClient()
	_, _ = c4.Myself(ctx)
	_, _ = c4.Myself(ctx)
	if !slices.Equal(fake4.Sleeps(), []time.Duration{jira.NearLimitPause}) {
		t.Fatalf("near-limit sleeps = %v, want [1s]", fake4.Sleeps())
	}

	// 401 and 403 stop immediately without retrying.
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		f := jiratest.New(jira.KindCloud)
		f.QueueFault(jiratest.Fault{Status: status, Body: "denied"})
		cl, _ := f.JiraClient()
		if _, err := cl.Myself(ctx); jira.KindOf(err) != jira.ErrAuth {
			t.Fatalf("status %d err = %v, want ErrAuth", status, err)
		}
		if len(f.Calls()) != 1 || len(f.Sleeps()) != 0 {
			t.Fatalf("status %d retried: calls=%d sleeps=%d", status, len(f.Calls()), len(f.Sleeps()))
		}
	}
}

func TestErrorsNeverLeakTokenOrServerText(t *testing.T) {
	ctx := context.Background()
	fake := jiratest.New(jira.KindCloud)
	tok := fake.Token()
	email := fake.Email()
	marker := "SECRET-OTHER-SIDE-TEXT"
	c, _ := fake.JiraClient()

	cases := []jiratest.Fault{
		{Status: http.StatusBadRequest, Body: `{"errorMessages":["` + marker + ` ` + tok + ` ` + email + `"]}`},
		{Status: http.StatusUnauthorized, Body: marker + " " + tok},
		{Status: http.StatusForbidden, Body: marker + " " + tok},
		{Status: http.StatusNotFound, Body: marker + " " + tok},
		{Status: http.StatusInternalServerError, Body: marker + " " + tok},
		{Status: http.StatusFound, Location: "https://other.example.com/" + marker + "/" + tok, Body: marker},
		{Status: http.StatusOK, Body: `{broken ` + marker + ` ` + tok},
		{CloseConn: true},
	}
	for i, flt := range cases {
		fake.QueueFault(flt)
		_, err := c.Myself(ctx)
		if err == nil {
			t.Fatalf("case %d unexpectedly succeeded", i)
		}
		msg := err.Error()
		for _, forbidden := range []string{marker, tok, email, "other.example.com"} {
			if strings.Contains(msg, forbidden) {
				t.Errorf("case %d leaked %q in error %q", i, forbidden, msg)
			}
		}
	}
}

func TestFlexIDAndSprintParsing(t *testing.T) {
	var att1, att2 jira.Attachment
	if err := json.Unmarshal([]byte(`{"id":10000,"filename":"a.txt"}`), &att1); err != nil || att1.ID != "10000" {
		t.Fatalf("numeric FlexID = %q, %v", att1.ID, err)
	}
	if err := json.Unmarshal([]byte(`{"id":"10001","filename":"b.txt"}`), &att2); err != nil || att2.ID != "10001" {
		t.Fatalf("string FlexID = %q, %v", att2.ID, err)
	}

	rawServer := json.RawMessage(`["com.atlassian.greenhopper.service.sprint.Sprint@12ab[id=42,rapidViewId=5,state=ACTIVE,name=Sprint 3,startDate=2026-03-01T00:00:00.000Z,endDate=2026-03-15T00:00:00.000Z,completeDate=<null>,goal=Ship auth, v2]"]`)
	ids, sprints := jira.SprintIDsFromRaw(rawServer)
	if !slices.Equal(ids, []int64{42}) || len(sprints) != 0 {
		t.Fatalf("server SprintIDsFromRaw = %v, %v", ids, sprints)
	}
	sp, ok := jira.ParseSprintString("com.atlassian.greenhopper.service.sprint.Sprint@12ab[id=42,rapidViewId=5,state=ACTIVE,name=Sprint 3,startDate=2026-03-01T00:00:00.000Z,endDate=2026-03-15T00:00:00.000Z,completeDate=<null>,goal=Ship auth, v2]")
	if !ok || sp.ID != 42 || sp.BoardID != 5 || sp.State != "active" || sp.CompleteDate != "" || sp.Goal != "Ship auth, v2" {
		t.Fatalf("ParseSprintString = %+v, %v", sp, ok)
	}

	rawCloud := json.RawMessage(`[{"id":9,"name":"Sprint 9","state":"closed","boardId":2}]`)
	ids, sprints = jira.SprintIDsFromRaw(rawCloud)
	if !slices.Equal(ids, []int64{9}) || len(sprints) != 1 || sprints[0].OriginBoardID != 2 {
		t.Fatalf("cloud SprintIDsFromRaw = %v, %+v", ids, sprints)
	}
}
