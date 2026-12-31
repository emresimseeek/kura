package contract

import (
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"
)

var contractMetaRe = regexp.MustCompile(`<meta [^>]+>`)

func contractMetaTags(html string) string {
	return strings.Join(contractMetaRe.FindAllString(html, -1), "\n")
}

// TestShortLink verifies POST /short-links validation/permissions, GET/HEAD /s/{code}
// redirects while signed in and signed out, unknown/malformed codes, and link card parity.
func TestShortLink(t *testing.T) {
	t.Parallel()
	w := getWorld(t)

	issue := w.admin.issue(t, w.proj, nil)
	page := w.admin.page(t, w.proj, nil)
	wsSlug := str(firstWorkspace(t, w), "slug")
	projKey := str(w.proj, "key")
	issueLong := "/w/" + wsSlug + "/issue/" + str(issue, "key")
	pageLong := "/w/" + wsSlug + "/p/" + projKey + "/wiki/" + str(page, "id")

	// Invalid input.
	for _, bad := range []string{"", "//evil.example", "https://evil.example/i/x", "/api/v1/me", "/settings/profile", "/p/a%2fb"} {
		w.admin.send(t, "POST", "/short-links", obj{"path": bad}).refused(t, 422, "invalid")
	}

	// Denied access.
	w.callers[signedOut].send(t, "POST", "/short-links", obj{"path": issueLong}).refused(t, 401, "unauthenticated")
	w.callers[readKey].send(t, "POST", "/short-links", obj{"path": issueLong}).refused(t, 403, "forbidden")
	w.callers[outsider].send(t, "POST", "/short-links", obj{"path": issueLong}).refused(t, 404, "not_found")

	issueShort := w.admin.object(t, "POST", "/short-links", obj{"path": issueLong}, "ShortLink")
	pageShort := w.admin.object(t, "POST", "/short-links", obj{"path": pageLong + "#intro"}, "ShortLink")
	same(t, "same issue code", str(w.admin.object(t, "POST", "/short-links", obj{"path": "/i/" + str(issue, "id")}, "ShortLink"), "code"), str(issueShort, "code"))

	getRoot := func(method, path string, cookie *http.Cookie) (int, http.Header, string) {
		t.Helper()
		req, err := http.NewRequest(method, w.srv.url+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, resp.Header, string(raw)
	}

	for _, tc := range []struct {
		name string
		code string
		want string
		byID string
	}{
		{"issue", str(issueShort, "code"), issueLong, "/i/" + str(issue, "id")},
		{"page", str(pageShort, "code"), pageLong, "/p/" + str(page, "id")},
	} {
		// Names are for who may read the target. Signed out it leads to the ID, never cached.
		for _, who := range []struct {
			name   string
			cookie *http.Cookie
			want   string
		}{
			{"signed out", nil, tc.byID},
			{"signed in", w.admin.cookie, tc.want},
		} {
			for _, method := range []string{http.MethodGet, http.MethodHead} {
				status, hdr, _ := getRoot(method, "/s/"+tc.code, who.cookie)
				same(t, tc.name+" "+who.name+" "+method+" status", status, 302)
				same(t, tc.name+" "+who.name+" "+method+" cache", hdr.Get("Cache-Control"), "no-store")
				same(t, tc.name+" "+who.name+" "+method+" location", hdr.Get("Location"), who.want)
			}
		}
		// Link card after redirect matches the long URL card when the web app is embedded.
		// (Makefile's `contract` runs without `web/dist`; CI passes bin/kura with it embedded.)
		_, hdr, _ := getRoot(http.MethodGet, "/s/"+tc.code, nil)
		loc := hdr.Get("Location")
		followStatus, _, followHTML := getRoot(http.MethodGet, loc, nil)
		longStatus, _, longHTML := getRoot(http.MethodGet, tc.want, nil)
		if followStatus == 404 && strings.Contains(followHTML, "The web app is not part of this build") {
			same(t, tc.name+" long status (no web build)", longStatus, 404)
			continue
		}
		same(t, tc.name+" follow status", followStatus, 200)
		same(t, tc.name+" long status", longStatus, 200)
		gotTags, wantTags := contractMetaTags(followHTML), contractMetaTags(longHTML)
		if gotTags != wantTags || !strings.Contains(gotTags, "og:url") {
			t.Errorf("%s card mismatch:\ngot:\n%s\nwant:\n%s", tc.name, gotTags, wantTags)
		}
	}

	// Unknown and malformed codes return the web app shell without a redirect or hint.
	for _, bad := range []string{"NoSuch1", "abc", "tooLong12", "bad_123"} {
		status, hdr, body := getRoot(http.MethodGet, "/s/"+bad, nil)
		same(t, "unknown "+bad+" location", hdr.Get("Location"), "")
		if status == 404 && strings.Contains(body, "The web app is not part of this build") {
			continue
		}
		same(t, "unknown "+bad+" status", status, 200)
		if !strings.Contains(body, "<title>Kura</title>") {
			t.Errorf("unknown %s did not return web app shell", bad)
		}
	}
	recordFlowCall(t, "GET", "/s/"+str(issueShort, "code"), true, 302)
}

func firstWorkspace(t *testing.T, w *world) obj {
	t.Helper()
	list := w.admin.list(t, "/workspaces", "Workspace[]")
	for _, item := range list {
		if str(item, "id") == w.ws {
			return item
		}
	}
	t.Fatalf("workspace %s not found in %v", w.ws, list)
	return nil
}
