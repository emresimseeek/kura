package github

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Permissions are the rights an app or token asks for. All of them only read.
var Permissions = map[string]string{
	"metadata": "read", "contents": "read", "pull_requests": "read", "checks": "read", "statuses": "read", "issues": "read",
}

// Events are the messages an app asks for. Those about issues are not used yet, but adding
// them to an app later is up to its owner, by hand on the pages of GitHub.
var Events = []string{"release", "create", "push", "pull_request", "check_suite", "issues", "issue_comment"}

// ManifestInput is what a new app is made of. Its rights and messages are fixed.
type ManifestInput struct {
	// Name can be changed on the page of GitHub. It has to be a new one there.
	Name string
	// URL is the address of this server.
	URL string
	// EventsURL receives messages, unless Quiet. GitHub wants one in any case.
	EventsURL string
	Quiet     bool
	// CreatedURL gets the code for Convert, InstalledURL whoever chose repositories.
	CreatedURL, InstalledURL string
}

// Manifest describes a new app, as the form of AppFormURL sends it in the field
// "manifest".
func Manifest(in ManifestInput) string {
	raw, _ := json.Marshal(map[string]any{
		"name":                in.Name,
		"url":                 in.URL,
		"hook_attributes":     map[string]any{"url": in.EventsURL, "active": !in.Quiet},
		"redirect_url":        in.CreatedURL,
		"setup_url":           in.InstalledURL,
		"setup_on_update":     true,
		"public":              false,
		"default_permissions": Permissions,
		"default_events":      Events,
	})
	return string(raw)
}

// NewApp is an app that was just created. The key and the secret are told once.
type NewApp struct {
	ID       int64  `json:"id"`
	ClientID string `json:"client_id"`
	Slug     string `json:"slug"`
	Name     string `json:"name"`
	URL      string `json:"html_url"`
	Key      string `json:"pem"`
	// Secret signs messages. It can be empty for an app without them.
	Secret string `json:"webhook_secret"`
	Owner  Owner  `json:"owner"`
}

// Owner is a person or an organization.
type Owner struct {
	ID    int64  `json:"id"`
	Login string `json:"login"`
	// Type is User or Organization.
	Type string `json:"type"`
}

// Convert exchanges the code with which GitHub sends somebody back for the new
// app. A code works once and for an hour. Afterwards the error is Gone.
func (a API) Convert(ctx context.Context, code string) (NewApp, error) {
	var out NewApp
	if code == "" || len(code) > 200 {
		return out, &Error{Kind: Refused, Message: "the code is not valid"}
	}
	_, err := a.call(ctx, http.MethodPost, "/app-manifests/"+url.PathEscape(code)+"/conversions", "", "", nil, &out)
	if err == nil && (out.ID == 0 || out.Key == "" || out.Owner.ID == 0) {
		err = down("the answer lacks the app")
	}
	return out, err
}

// App signs in as an app, which can only look after its installations.
type App struct {
	issuer string
	key    *rsa.PrivateKey
	c      *Client
}

// App takes the ID of an app, or better its client ID, and its key.
func (a API) App(id int64, clientID, key string) (*App, error) {
	block, _ := pem.Decode([]byte(key))
	if block == nil {
		return nil, errors.New("the key of the app cannot be read")
	}
	private, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil {
		other, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, errors.New("the key of the app cannot be read")
		}
		var ok bool
		if private, ok = other.(*rsa.PrivateKey); !ok {
			return nil, errors.New("the key of the app has the wrong kind")
		}
	}
	out := &App{issuer: clientID, key: private}
	if clientID == "" {
		out.issuer = strconv.FormatInt(id, 10)
	}
	out.c = a.with(out, false)
	return out, nil
}

// token signs in for a few minutes. GitHub allows 10 at most, and a start in the
// past makes up for clocks that differ.
func (a *App) token(context.Context) (string, error) {
	now := a.c.api.now()
	part := func(v any) string {
		raw, _ := json.Marshal(v)
		return base64.RawURLEncoding.EncodeToString(raw)
	}
	text := part(map[string]string{"alg": "RS256", "typ": "JWT"}) + "." +
		part(map[string]any{"iat": now.Add(-time.Minute).Unix(), "exp": now.Add(9 * time.Minute).Unix(), "iss": a.issuer})
	sum := sha256.Sum256([]byte(text))
	signed, err := rsa.SignPKCS1v15(rand.Reader, a.key, crypto.SHA256, sum[:])
	if err != nil {
		return "", errors.New("signing in as the app failed")
	}
	return text + "." + base64.RawURLEncoding.EncodeToString(signed), nil
}

func (a *App) forget(string) bool { return false }

// Installation is the place where an app may read.
type Installation struct {
	ID      int64  `json:"id"`
	Account Owner  `json:"account"`
	URL     string `json:"html_url"`
	// Repos is all or selected.
	Repos       string    `json:"repository_selection"`
	SuspendedAt time.Time `json:"suspended_at"`
}

// Paused tells whether somebody suspended the app.
func (i Installation) Paused() bool { return !i.SuspendedAt.IsZero() }

// Installations lists where the app is installed. This is the word to trust, not
// the number with which a browser comes back.
func (a *App) Installations(ctx context.Context) ([]Installation, error) {
	out := []Installation{}
	_, err := each(ctx, a.c, "/app/installations?per_page="+strconv.Itoa(perPage), "", func(page []Installation) bool {
		out = append(out, page...)
		return true
	})
	return out, err
}

// Installation reads one. The error is Gone when the app was removed.
func (a *App) Installation(ctx context.Context, id int64) (Installation, error) {
	var out Installation
	_, err := a.c.get(ctx, "/app/installations/"+strconv.FormatInt(id, 10), "", &out)
	return out, err
}

// Client reads what one installation may see. It gets its own tokens, which live
// for an hour, and keeps them in memory only.
func (a *App) Client(installation int64) *Client {
	return a.c.api.with(&installed{app: a, id: installation}, true)
}

// installed signs in as an installation.
type installed struct {
	app *App
	id  int64

	mu      sync.Mutex
	current string
	until   time.Time
}

func (i *installed) token(ctx context.Context) (string, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	// A call that begins just before the end must still be answered.
	if i.current != "" && i.until.After(i.app.c.api.now().Add(5*time.Minute)) {
		return i.current, nil
	}
	var out struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	_, err := i.app.c.do(ctx, http.MethodPost, "/app/installations/"+strconv.FormatInt(i.id, 10)+"/access_tokens", "", nil, &out)
	if KindOf(err) == Gone {
		// Here it has only one meaning: the app is not installed any more.
		return "", &Error{Kind: SignIn, Status: http.StatusNotFound, Message: "the app is not installed"}
	}
	if err != nil {
		return "", err
	}
	if out.Token == "" {
		return "", down("the answer lacks the token")
	}
	i.current, i.until = out.Token, out.ExpiresAt
	return i.current, nil
}

func (i *installed) forget(token string) bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.current == token {
		i.current = ""
	}
	return true
}

// AppFormURL is where a browser posts the manifest to: for the person themselves,
// or for an organization.
func AppFormURL(organization, state string) (string, error) {
	path := "/settings/apps/new"
	if organization != "" {
		if !ownerName.MatchString(organization) {
			return "", &Error{Kind: Refused, Message: "this is not the name of an organization"}
		}
		path = "/organizations/" + organization + path
	}
	return Web + path + "?" + url.Values{"state": {state}}.Encode(), nil
}

// InstallURL is where somebody chooses the repositories for an app. GitHub gives
// the state back.
func InstallURL(slug, state string) string {
	return Web + "/apps/" + url.PathEscape(slug) + "/installations/new?" + url.Values{"state": {state}}.Encode()
}

// TokenFormURL is where somebody creates a token, with the rights filled in.
// Without an owner it is for the repositories of the person.
func TokenFormURL(owner string) string {
	q := url.Values{"name": {"Kura"}, "description": {"Read releases, code and pull requests"}, "expires_in": {"366"}}
	if owner = strings.TrimSpace(owner); owner != "" {
		q.Set("target_name", owner)
	}
	// Metadata comes along by itself, and tokens cannot read build results.
	for _, right := range []string{"contents", "pull_requests", "issues"} {
		q.Set(right, Permissions[right])
	}
	return Web + "/settings/personal-access-tokens/new?" + q.Encode()
}
