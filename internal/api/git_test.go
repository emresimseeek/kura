package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/github/githubtest"
	"github.com/emresimseeek/kura/internal/service"
)

// TestCreateGitApp goes the way of a browser: the form, back from GitHub, on to the
// installation and back again.
func TestCreateGitApp(t *testing.T) {
	each(t, func(w *world) {
		fake := githubtest.New()
		w.s.HTTP = fake.Client()
		// An app signs in with the time of the server, which may be some minutes off.
		fake.Pass(time.Since(fake.Now()) + 4*time.Minute)
		repo := fake.NewRepo("orbit-labs/probe", true)
		form, cookie, err := w.s.StartGitApp(t.Context(), w.owner, w.ws, service.GitAppInput{Organization: "orbit-labs"})
		if err != nil || !strings.HasPrefix(form.Action, "https://github.com/organizations/orbit-labs/settings/apps/new?state=") {
			t.Fatalf("the form: %q %v", form.Action, err)
		}
		var manifest struct {
			URL         string `json:"url"`
			Description string `json:"description"`
		}
		if err := json.Unmarshal([]byte(form.Manifest), &manifest); err != nil {
			t.Fatal(err)
		}
		if manifest.URL != github.ProjectURL || strings.TrimSpace(manifest.Description) == "" {
			t.Fatalf("unexpected manifest metadata: %+v", manifest)
		}
		address, err := url.Parse(form.Action)
		if err != nil {
			t.Fatal(err)
		}
		state := address.Query().Get("state")
		back := func(path string, query url.Values, headers map[string]string) string {
			t.Helper()
			r := httptest.NewRequestWithContext(t.Context(), "GET", "http://kura.test"+gitPath+path+"?"+query.Encode(), nil)
			for name, value := range headers {
				r.Header.Set(name, value)
			}
			out := httptest.NewRecorder()
			w.ServeHTTP(out, r)
			if out.Code != http.StatusFound {
				t.Fatalf("%s answers %d", path, out.Code)
			}
			return out.Header().Get("Location")
		}
		olga := w.session("Olga")
		olga["Cookie"] += "; " + gitCookie + "=" + cookie
		code, app := fake.Code("orbit-labs", form.Manifest)
		returned := url.Values{"state": {state}, "code": {code}}

		page := "/settings/w/nova/github?error=git_expired"
		if got := back("created", returned, w.session("Olga")); got != page {
			t.Errorf("without the cookie: %s", got)
		}
		if got := back("created", url.Values{"state": {"nova.other"}, "code": {code}}, olga); got != page {
			t.Errorf("another state: %s", got)
		}
		mia := w.session("Mia")
		mia["Cookie"] += "; " + gitCookie + "=" + cookie
		if got := back("created", returned, mia); got != page {
			t.Errorf("another person: %s", got)
		}
		install := back("created", returned, olga)
		if !strings.HasPrefix(install, github.AppURL(app.Slug())+"/installations/new?state=") {
			t.Fatalf("after creating: %s", install)
		}
		if got := back("created", returned, olga); got != page {
			t.Errorf("a code that was used: %s", got)
		}

		address, _ = url.Parse(install)
		installed := url.Values{"state": {address.Query().Get("state")}, "installation_id": {"4711"}}
		stateOf := func() string {
			var out string
			if err := w.s.DB.Q().Get(t.Context(), &out, `SELECT state FROM git_accounts WHERE id = ?`, installed.Get("state")); err != nil {
				t.Fatal(err)
			}
			return out
		}
		if back("installed", installed, w.session("Olga")); stateOf() != "pending" {
			t.Error("a number in the address counts as an installation")
		}
		app.Install(repo)
		if got := back("installed", installed, w.session("Olga")); got != "/settings/w/nova/github?account="+installed.Get("state") || stateOf() != "ok" {
			t.Errorf("after installing: %s, %s", got, stateOf())
		}
		if got := back("installed", installed, w.session("Mia")); !strings.HasSuffix(got, "?error=forbidden") {
			t.Errorf("somebody who does not manage the workspace: %s", got)
		}
	})
}

func TestGitMessages(t *testing.T) {
	each(t, func(w *world) {
		body := []byte(`{"action":"created","repository":{"id":1}}`)
		send := func(account, secret string, body []byte) (int, string) {
			return w.call(endpoint{method: "POST", url: gitPath + account + "/events", body: body, kind: "application/json"}, map[string]string{
				github.EventHeader: "push", github.SignatureHeader: github.Sign(secret, body),
				// What else comes along makes nobody of it, and no key is looked up.
				"Authorization": "Bearer kura_wrong",
			})
		}
		// The account of a token gets no messages, and an unknown one looks the same.
		known, said := send(w.ids["git-accounts"], "", body)
		unknown, same := send("nothing", "secret", body)
		if known != 401 || unknown != 401 || said != same {
			t.Errorf("a wrong signature: %d %s, an unknown account: %d %s", known, said, unknown, same)
		}
		if status, _ := send("nothing", "secret", make([]byte, github.MaxMessage+1)); status != 413 {
			t.Errorf("a large message: %d", status)
		}
		status := 0
		for range 40 {
			status, _ = send("nothing", "secret", body)
		}
		if status != 429 {
			t.Errorf("guessing goes on: %d", status)
		}
		if safePath(gitPath+"some-account/events") != gitPath+"..." {
			t.Error("the log shows the address for messages")
		}
	})
}

// A message that breaks off held a turn as well, so an address cannot go on with them.
func TestBrokenGitMessages(t *testing.T) {
	each(t, func(w *world) {
		send := func(body io.Reader) int {
			out := httptest.NewRecorder()
			w.ServeHTTP(out, httptest.NewRequestWithContext(t.Context(), "POST", "http://kura.test"+gitPath+"nothing/events", body))
			return out.Code
		}
		for n := range 30 {
			if status := send(io.MultiReader(strings.NewReader("{"), iotest.ErrReader(io.ErrUnexpectedEOF))); status != 400 {
				t.Fatalf("broken message %d: %d", n, status)
			}
		}
		if status := send(strings.NewReader("{}")); status != 429 {
			t.Errorf("after them: %d", status)
		}
	})
}
