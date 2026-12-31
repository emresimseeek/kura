package api

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/emresimseeek/kura/internal/config"
	"github.com/emresimseeek/kura/internal/service"
	"github.com/emresimseeek/kura/internal/store"
	"github.com/emresimseeek/kura/internal/store/storetest"
)

var metaTagRe = regexp.MustCompile(`<meta [^>]+>`)

func metaTags(html string) string {
	return strings.Join(metaTagRe.FindAllString(html, -1), "\n")
}

func TestShortLinkRedirectAndCard(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		ctx := t.Context()
		cfg := config.Config{DataDir: t.TempDir(), BaseURL: "http://kura.test", MaxUploadBytes: 1 << 20, SecretKey: bytes.Repeat([]byte{9}, 32)}
		s, err := service.New(db, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), "test")
		if err != nil {
			t.Fatal(err)
		}
		_, tok, err := s.Setup(ctx, service.SetupInput{Name: "Olga", Email: "olga@example.com", Password: "correct horse battery", Workspace: "Nova", Locale: "en"}, "", "")
		if err != nil {
			t.Fatal(err)
		}
		owner, err := s.SessionActor(ctx, tok, "")
		if err != nil {
			t.Fatal(err)
		}
		ws, err := s.Workspaces(ctx, owner)
		if err != nil {
			t.Fatal(err)
		}
		name, key := "Nova", "NOVA"
		proj, err := s.CreateProject(ctx, owner, ws[0].ID, service.ProjectInput{Name: &name, Key: &key})
		if err != nil {
			t.Fatal(err)
		}
		title := "Card issue"
		is, err := s.CreateIssue(ctx, owner, proj.ID, service.IssueInput{Title: &title})
		if err != nil {
			t.Fatal(err)
		}
		pg, err := s.CreatePage(ctx, owner, proj.SpaceID, service.NewPageInput{Title: "Card page"})
		if err != nil {
			t.Fatal(err)
		}
		issueLink, err := s.CreateShortLink(ctx, owner, "/i/"+is.ID)
		if err != nil {
			t.Fatal(err)
		}
		pageLink, err := s.CreateShortLink(ctx, owner, "/p/"+pg.ID+"#intro")
		if err != nil {
			t.Fatal(err)
		}

		app := fstest.MapFS{
			"index.html": {Data: []byte(`<!doctype html><head><title>Kura</title></head><body>app</body>`)},
		}
		srv := New(s, app)

		ask := func(method, path, session string) *http.Request {
			req := httptest.NewRequest(method, path, nil)
			if session != "" {
				req.AddCookie(&http.Cookie{Name: sessionCookie, Value: session})
			}
			return req
		}
		check := func(shortCode, wantLoc string) {
			t.Helper()
			for _, method := range []string{http.MethodGet, http.MethodHead} {
				req := ask(method, "/s/"+shortCode, tok)
				rec := httptest.NewRecorder()
				srv.ServeHTTP(rec, req)
				if rec.Code != http.StatusFound {
					t.Fatalf("%s /s/%s: status = %d, want 302", method, shortCode, rec.Code)
				}
				if got := rec.Header().Get("Cache-Control"); got != "no-store" {
					t.Errorf("%s /s/%s: Cache-Control = %q, want no-store", method, shortCode, got)
				}
				if got := rec.Header().Get("Location"); got != wantLoc || strings.Contains(got, "#") {
					t.Errorf("%s /s/%s: Location = %q, want %q", method, shortCode, got, wantLoc)
				}
			}
		}
		check(issueLink.Code, "/w/"+ws[0].Slug+"/issue/"+is.Key)
		check(pageLink.Code, "/w/"+ws[0].Slug+"/p/"+proj.Key+"/wiki/"+pg.ID)

		// A chat program has no session: neither the address nor the card it
		// draws says the workspace, the project or the number. A session that
		// does not work is none.
		for _, session := range []string{"", "not-a-session"} {
			for code, want := range map[string]string{issueLink.Code: "/i/" + is.ID, pageLink.Code: "/p/" + pg.ID} {
				rec := httptest.NewRecorder()
				srv.ServeHTTP(rec, ask(http.MethodGet, "/s/"+code, session))
				if rec.Code != http.StatusFound || rec.Header().Get("Location") != want {
					t.Fatalf("session %q: %d %q, want %q", session, rec.Code, rec.Header().Get("Location"), want)
				}
				followed := httptest.NewRecorder()
				srv.ServeHTTP(followed, ask(http.MethodGet, want, session))
				for _, named := range []string{is.Key, proj.Key + "/", ws[0].Slug, "Card issue", "Card page"} {
					if card := metaTags(followed.Body.String()); strings.Contains(card, named) {
						t.Errorf("the card names %q: %s", named, card)
					}
				}
			}
		}

		// Unknown and malformed codes serve the web app without a redirect or hint.
		for _, bad := range []string{"abcdefg", "abc", "abcdefghi", "abc_def"} {
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/s/"+bad, nil))
			if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "<body>app</body>") {
				t.Errorf("/s/%s: got %d %q, want 200 app shell", bad, rec.Code, rec.Body.String())
			}
			if loc := rec.Header().Get("Location"); loc != "" {
				t.Errorf("/s/%s unexpectedly redirected to %q", bad, loc)
			}
		}

		// Without a session a link counts against the public read limit.
		var last *httptest.ResponseRecorder
		for range 121 {
			last = httptest.NewRecorder()
			srv.ServeHTTP(last, ask(http.MethodGet, "/s/"+issueLink.Code, ""))
		}
		if last.Code != http.StatusTooManyRequests || last.Header().Get("Location") != "" {
			t.Errorf("after many visits: %d %q", last.Code, last.Header().Get("Location"))
		}
		check(issueLink.Code, "/w/"+ws[0].Slug+"/issue/"+is.Key)
	})
}
