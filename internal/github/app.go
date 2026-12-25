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
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Permissions are the rights the GitHub App asks for in its manifest.
var Permissions = map[string]string{
	"metadata": "read", "contents": "write", "pull_requests": "write", "checks": "read", "statuses": "read", "issues": "read", "actions": "read",
}

// ReadPermissions are the read-only rights minted for reader tokens and suggested
// for personal access tokens.
var ReadPermissions = map[string]string{
	"metadata": "read", "contents": "read", "pull_requests": "read", "checks": "read", "statuses": "read", "issues": "read",
}

// permissionCovers reports whether granted satisfies wanted ("write" covers "read").
func permissionCovers(granted, wanted string) bool {
	if wanted == "" {
		return true
	}
	return granted == wanted || (granted == "write" && wanted == "read")
}

// CoversPermissions reports whether have grants every permission in want at least
// at the requested level.
func CoversPermissions(have, want map[string]string) bool {
	for name, level := range want {
		if !permissionCovers(have[name], level) {
			return false
		}
	}
	return true
}

// MissingPermissions returns sorted "name:level" entries that have does not grant.
func MissingPermissions(have, want map[string]string) []string {
	var missing []string
	for name, level := range want {
		if !permissionCovers(have[name], level) {
			missing = append(missing, name+":"+level)
		}
	}
	slices.Sort(missing)
	return missing
}

// MissingEvents returns sorted event names in want that have does not subscribe to.
func MissingEvents(have, want []string) []string {
	var missing []string
	for _, ev := range want {
		if !slices.Contains(have, ev) {
			missing = append(missing, ev)
		}
	}
	slices.Sort(missing)
	return missing
}

// Events are the messages an app asks for. One that was made with fewer goes on without
// the others, and what they are about is found a few minutes later.
var Events = []string{"release", "create", "push", "pull_request", "pull_request_review", "pull_request_review_comment", "check_suite", "issues", "issue_comment"}

// ProjectURL is the public repository address of Kura, used as the homepage URL
// of newly created GitHub Apps.
const ProjectURL = "https://github.com/emresimseeek/kura"

// ManifestInput is what a new app is made of. Its rights and messages are fixed.
type ManifestInput struct {
	// Name can be changed on the page of GitHub. It has to be a new one there.
	Name string
	// URL is the homepage address of the app.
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
		"description":         "Connects Kura, an issue tracker, with repositories, and is the author of what its agents push.",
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

// Installation is the place where an app is installed.
type Installation struct {
	// AppSlug is the present name of the app in addresses. It changes with its name.
	AppSlug string `json:"app_slug"`
	ID      int64  `json:"id"`
	Account Owner  `json:"account"`
	URL     string `json:"html_url"`
	// Repos is all or selected.
	Repos       string            `json:"repository_selection"`
	Permissions map[string]string `json:"permissions"`
	Events      []string          `json:"events"`
	SuspendedAt time.Time         `json:"suspended_at"`
}

// InstallationURL returns the page where an account owner manages an installation
// and approves requested permissions.
func InstallationURL(owner Owner, id int64) string {
	num := strconv.FormatInt(id, 10)
	if strings.EqualFold(owner.Type, "Organization") && ownerName.MatchString(owner.Login) {
		return Web + "/organizations/" + url.PathEscape(owner.Login) + "/settings/installations/" + num
	}
	return Web + "/settings/installations/" + num
}

// RepoToken is an installation token scoped to one repository and exact permissions.
type RepoToken struct {
	Token       string
	ExpiresAt   time.Time
	Permissions map[string]string
}

// RepoToken mints a one-hour installation token limited to repoID and permissions.
// The token is never cached by the client.
func (a *App) RepoToken(ctx context.Context, installation, repoID int64, permissions map[string]string) (RepoToken, error) {
	if installation == 0 || repoID == 0 || len(permissions) == 0 {
		return RepoToken{}, &Error{Kind: Refused, Message: "repository and permissions are required"}
	}
	body := map[string]any{
		"repository_ids": []int64{repoID},
		"permissions":    permissions,
	}
	var out struct {
		Token       string            `json:"token"`
		ExpiresAt   time.Time         `json:"expires_at"`
		Permissions map[string]string `json:"permissions"`
	}
	_, err := a.c.do(ctx, http.MethodPost, "/app/installations/"+strconv.FormatInt(installation, 10)+"/access_tokens", "", body, &out)
	if KindOf(err) == Gone {
		return RepoToken{}, &Error{Kind: SignIn, Status: http.StatusNotFound, Message: "the app is not installed"}
	}
	if err != nil {
		return RepoToken{}, err
	}
	if out.Token == "" {
		return RepoToken{}, down("the answer lacks the token")
	}
	if len(out.Permissions) > 0 && !CoversPermissions(out.Permissions, permissions) {
		return RepoToken{}, &Error{Kind: NoAccess, Status: http.StatusForbidden, Message: "the requested permissions are not granted to this installation"}
	}
	return RepoToken{Token: out.Token, ExpiresAt: out.ExpiresAt, Permissions: out.Permissions}, nil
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

// readSubset returns the subset of ReadPermissions covered by have.
func readSubset(have map[string]string) map[string]string {
	out := map[string]string{}
	for name, level := range ReadPermissions {
		if permissionCovers(have[name], level) {
			out[name] = level
		}
	}
	return out
}

func (i *installed) token(ctx context.Context) (string, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	// A call that begins just before the end must still be answered.
	if i.current != "" && i.until.After(i.app.c.api.now().Add(5*time.Minute)) {
		return i.current, nil
	}
	mint := func(perms map[string]string) (string, time.Time, error) {
		var out struct {
			Token     string    `json:"token"`
			ExpiresAt time.Time `json:"expires_at"`
		}
		// Reader tokens are always minted with strictly read-only permissions.
		body := map[string]any{"permissions": perms}
		_, err := i.app.c.do(ctx, http.MethodPost, "/app/installations/"+strconv.FormatInt(i.id, 10)+"/access_tokens", "", body, &out)
		if KindOf(err) == Gone {
			// Here it has only one meaning: the app is not installed any more.
			return "", time.Time{}, &Error{Kind: SignIn, Status: http.StatusNotFound, Message: "the app is not installed"}
		}
		if err != nil {
			return "", time.Time{}, err
		}
		if out.Token == "" {
			return "", time.Time{}, down("the answer lacks the token")
		}
		return out.Token, out.ExpiresAt, nil
	}
	tok, until, err := mint(ReadPermissions)
	if err != nil {
		var ge *Error
		if errors.As(err, &ge) && ge.Kind == Refused && ge.Status == http.StatusUnprocessableEntity {
			inst, instErr := i.app.Installation(ctx, i.id)
			if instErr == nil {
				subset := readSubset(inst.Permissions)
				if len(subset) > 0 && len(subset) < len(ReadPermissions) {
					tok, until, err = mint(subset)
				}
			}
		}
	}
	if err != nil {
		return "", err
	}
	i.current, i.until = tok, until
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
		q.Set(right, ReadPermissions[right])
	}
	return Web + "/settings/personal-access-tokens/new?" + q.Encode()
}
