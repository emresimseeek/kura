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

		check := func(shortCode, wantLoc string) {
			t.Helper()
			for _, method := range []string{http.MethodGet, http.MethodHead} {
				req := httptest.NewRequest(method, "/s/"+shortCode, nil)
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
			// Card after following redirect matches the long URL card.
			longRec := httptest.NewRecorder()
			srv.ServeHTTP(longRec, httptest.NewRequest(http.MethodGet, wantLoc, nil))
			redirRec := httptest.NewRecorder()
			srv.ServeHTTP(redirRec, httptest.NewRequest(http.MethodGet, "/s/"+shortCode, nil))
			followRec := httptest.NewRecorder()
			srv.ServeHTTP(followRec, httptest.NewRequest(http.MethodGet, redirRec.Header().Get("Location"), nil))
			if got, want := metaTags(followRec.Body.String()), metaTags(longRec.Body.String()); got != want || !strings.Contains(got, "og:url") {
				t.Errorf("card mismatch for %s:\ngot:\n%s\nwant:\n%s", wantLoc, got, want)
			}
		}
		check(issueLink.Code, "/w/"+ws[0].Slug+"/issue/"+is.Key)
		check(pageLink.Code, "/w/"+ws[0].Slug+"/p/"+proj.Key+"/wiki/"+pg.ID)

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
	})
}
