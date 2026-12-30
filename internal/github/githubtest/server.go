package githubtest

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/github"
)

// Client reaches the fake without a network, and nothing else: a call to another
// host fails.
func (f *Fake) Client() *http.Client { return &http.Client{Transport: wire{f}} }

// API is package github on top of the fake, with its clock.
func (f *Fake) API() github.API { return github.API{HTTP: f.Client(), Now: f.Now} }

type wire struct{ f *Fake }

func (w wire) RoundTrip(r *http.Request) (*http.Response, error) {
	if at := r.URL.Scheme + "://" + r.URL.Host; at != github.Host {
		return nil, errors.New("a test tried to reach " + at)
	}
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	in := r.Clone(r.Context())
	if in.Body == nil {
		in.Body = http.NoBody
	}
	rec := httptest.NewRecorder()
	if !w.f.serve(rec, in) {
		return nil, errors.New("the connection was closed")
	}
	res := rec.Result()
	res.Request = r
	return res, nil
}

// ServeHTTP answers calls that come over a network.
func (f *Fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !f.serve(w, r) {
		panic(http.ErrAbortHandler)
	}
}

// answer is what goes back: a status, a value and headers.
type answer struct {
	status int
	value  any
	header map[string]string
}

type rawPayload struct {
	body        []byte
	contentType string
}

func ok(value any) answer { return answer{status: http.StatusOK, value: value} }

func refuse(status int, message string) answer {
	return answer{status: status, value: map[string]any{"message": message, "documentation_url": "https://docs.github.com/rest"}}
}

var notFound = refuse(http.StatusNotFound, "Not Found")

func (f *Fake) serve(w http.ResponseWriter, r *http.Request) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.faults) > 0 {
		status := f.faults[0]
		f.faults = f.faults[1:]
		f.calls = append(f.calls, r.Method+" "+r.URL.Path+" "+strconv.Itoa(status))
		if status == 0 {
			return false
		}
		write(w, refuse(status, "Server Error"))
		return true
	}
	h := w.Header()
	reset := f.now.Truncate(time.Hour).Add(time.Hour)
	h.Set("X-Ratelimit-Limit", "5000")
	h.Set("X-Ratelimit-Remaining", "4999")
	limited := f.limitedUntil.After(f.now)
	if limited {
		reset = f.limitedUntil
		h.Set("X-Ratelimit-Remaining", "0")
	}
	h.Set("X-Ratelimit-Reset", strconv.FormatInt(reset.Unix(), 10))
	if r.URL.Path == "/graphql" && r.Method == http.MethodPost {
		write(w, f.graph(r, limited))
		return true
	}
	call := r.Method + " " + r.URL.Path
	if limited {
		f.calls = append(f.calls, call+" 403")
		write(w, refuse(http.StatusForbidden, "API rate limit exceeded for installation."))
		return true
	}
	out := f.rest(r)
	if out.status == -1 {
		f.calls = append(f.calls, call+" drop")
		return false
	}
	if r.Method == http.MethodGet && out.status == http.StatusOK {
		if _, isRaw := out.value.(rawPayload); !isRaw {
			raw, err := json.Marshal(out.value)
			if err != nil {
				panic(err)
			}
			sum := sha256.Sum256(append(raw, out.header["Link"]...))
			etag := `W/"` + hex.EncodeToString(sum[:16]) + `"`
			h.Set("Etag", etag)
			if r.Header.Get("If-None-Match") == etag {
				f.calls = append(f.calls, call+" 304")
				w.WriteHeader(http.StatusNotModified)
				return true
			}
		}
	}
	f.calls = append(f.calls, call)
	write(w, out)
	return true
}

func write(w http.ResponseWriter, a answer) {
	for name, value := range a.header {
		w.Header().Set(name, value)
	}
	if rp, ok := a.value.(rawPayload); ok {
		ct := rp.contentType
		if ct == "" {
			ct = "text/plain; charset=utf-8"
		}
		w.Header().Set("Content-Type", ct)
		w.WriteHeader(a.status)
		_, _ = w.Write(rp.body)
		return
	}
	if a.value == nil && (a.status == http.StatusNoContent || a.status >= 300 && a.status < 400) {
		w.WriteHeader(a.status)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(a.status)
	if err := json.NewEncoder(w).Encode(a.value); err != nil {
		panic(err)
	}
}

// Who is calling

func (f *Fake) grantOf(r *http.Request) *grant {
	token, there := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	g := f.tokens[token]
	if !there || g == nil || g.ends && !g.expires.After(f.now) {
		return nil
	}
	return g
}

// appOf checks the signature with which an app signs in for itself.
func (f *Fake) appOf(r *http.Request) *App {
	parts := strings.Split(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), ".")
	if len(parts) != 3 {
		return nil
	}
	var head struct {
		Alg string `json:"alg"`
	}
	var claims struct {
		Iat int64  `json:"iat"`
		Exp int64  `json:"exp"`
		Iss string `json:"iss"`
	}
	for i, into := range []any{&head, &claims} {
		raw, err := base64.RawURLEncoding.DecodeString(parts[i])
		if err != nil || json.Unmarshal(raw, into) != nil {
			return nil
		}
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	now := f.now.Unix()
	if err != nil || head.Alg != "RS256" || claims.Iat > now || claims.Exp <= now || claims.Exp > now+600 {
		return nil
	}
	i := slices.IndexFunc(f.apps, func(a *App) bool { return claims.Iss == a.ClientID() || claims.Iss == strconv.FormatInt(a.id, 10) })
	if i < 0 {
		return nil
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if rsa.VerifyPKCS1v15(&f.apps[i].key.PublicKey, crypto.SHA256, sum[:], signature) != nil {
		return nil
	}
	return f.apps[i]
}

// lists tells whether a sign-in was given a repository, and sees whether it can read it.
func (g *grant) lists(r *Repo) bool {
	if r.deleted {
		return false
	}
	if g.app != nil {
		if len(g.repos) > 0 && !slices.Contains(g.repos, r) {
			return false
		}
		return g.app.sees(r)
	}
	return slices.Contains(g.repos, r)
}

func (g *grant) sees(r *Repo) bool { return !r.deleted && (!r.private || g.lists(r)) }

// REST

func (f *Fake) rest(r *http.Request) answer {
	parts := strings.Split(strings.Trim(r.URL.EscapedPath(), "/"), "/")
	for i, p := range parts {
		plain, err := url.PathUnescape(p)
		if err != nil {
			return refuse(http.StatusBadRequest, "Bad Request")
		}
		parts[i] = plain
	}
	if parts[0] == "_logs" && len(parts) == 2 && r.Method == http.MethodGet {
		if r.Header.Get("Authorization") != "" {
			return refuse(http.StatusBadRequest, "Authorization header must not be forwarded to log download")
		}
		id, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil {
			return notFound
		}
		for _, repo := range f.repos {
			for _, j := range repo.workflowJobs {
				if j.id == id {
					return answer{status: http.StatusOK, value: rawPayload{body: []byte(j.log), contentType: "text/plain; charset=utf-8"}}
				}
			}
		}
		return notFound
	}
	if parts[0] == "_artifacts" && len(parts) == 2 && r.Method == http.MethodGet {
		if r.Header.Get("Authorization") != "" || r.Header.Get("X-GitHub-Api-Version") != "" {
			return refuse(http.StatusBadRequest, "GitHub headers must not be forwarded to artifact download")
		}
		id, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil {
			return notFound
		}
		for _, repo := range f.repos {
			for _, a := range repo.artifacts {
				if a.id == id {
					return answer{status: http.StatusOK, value: rawPayload{body: a.zip, contentType: "application/zip"}}
				}
			}
		}
		return notFound
	}
	if r.Header.Get("X-GitHub-Api-Version") != "2026-03-10" {
		return refuse(http.StatusBadRequest, "The test expects another version of the API")
	}
	if parts[0] == "app-manifests" && len(parts) == 3 && parts[2] == "conversions" && r.Method == http.MethodPost {
		return f.convert(parts[1])
	}
	if parts[0] == "app" {
		a := f.appOf(r)
		if a == nil {
			return refuse(http.StatusUnauthorized, "A JSON web token could not be decoded")
		}
		return f.asApp(r, a, parts[1:])
	}
	g := f.grantOf(r)
	if g == nil {
		return refuse(http.StatusUnauthorized, "Bad credentials")
	}
	if g.app != nil && g.app.paused {
		return refuse(http.StatusForbidden, "This installation has been suspended")
	}
	isCreatePull := r.Method == http.MethodPost && len(parts) == 4 && parts[0] == "repos" && parts[3] == "pulls"
	isPatchPull := r.Method == http.MethodPatch && len(parts) == 5 && parts[0] == "repos" && parts[3] == "pulls"
	isMergePull := r.Method == http.MethodPut && len(parts) == 6 && parts[0] == "repos" && parts[3] == "pulls" && parts[5] == "merge"
	isDeleteRef := r.Method == http.MethodDelete && len(parts) >= 7 && parts[0] == "repos" && parts[3] == "git" && parts[4] == "refs" && parts[5] == "heads"
	isCreateTag := r.Method == http.MethodPost && len(parts) == 5 && parts[0] == "repos" && parts[3] == "git" && parts[4] == "tags"
	isCreateRef := r.Method == http.MethodPost && len(parts) == 5 && parts[0] == "repos" && parts[3] == "git" && parts[4] == "refs"
	if r.Method != http.MethodGet && !isCreatePull && !isPatchPull && !isMergePull && !isDeleteRef && !isCreateTag && !isCreateRef {
		return refuse(http.StatusForbidden, "Resource not accessible by integration")
	}
	switch strings.Join(parts, "/") {
	case "user":
		if g.app != nil {
			return refuse(http.StatusForbidden, "Resource not accessible by integration")
		}
		out := ok(ownerJSON(g.owner))
		if g.ends {
			out.header = map[string]string{"GitHub-Authentication-Token-Expiration": g.expires.UTC().Format("2006-01-02 15:04:05 MST")}
		}
		return out
	case "user/repos", "installation/repositories":
		if (g.app != nil) != (parts[0] == "installation") {
			return refuse(http.StatusForbidden, "Resource not accessible by integration")
		}
		var list []map[string]any
		for _, repo := range f.repos {
			if g.lists(repo) {
				list = append(list, repo.json())
			}
		}
		slices.SortFunc(list, func(a, b map[string]any) int {
			return strings.Compare(a["full_name"].(string), b["full_name"].(string))
		})
		page, header := paged(f, r, list)
		if g.app == nil {
			return answer{http.StatusOK, page, header}
		}
		return answer{http.StatusOK, map[string]any{"total_count": len(list), "repositories": page}, header}
	}
	if len(parts) == 2 && parts[0] == "users" && r.Method == http.MethodGet {
		if slug, okSlug := strings.CutSuffix(parts[1], "[bot]"); okSlug {
			for _, a := range f.apps {
				if strings.EqualFold(a.slug, slug) {
					return ok(map[string]any{"id": a.botUserID, "login": a.slug + "[bot]", "type": "Bot"})
				}
			}
		}
		return notFound
	}
	var repo *Repo
	var rest []string
	switch {
	case parts[0] == "repos" && len(parts) >= 3:
		var former bool
		if repo, former = f.find(parts[1] + "/" + parts[2]); repo == nil || !g.sees(repo) {
			return notFound
		}
		rest = parts[3:]
		if former {
			_, tail, _ := strings.Cut(strings.TrimPrefix(r.URL.EscapedPath(), "/repos/"), "/")
			_, tail, _ = strings.Cut(tail, "/")
			target := strings.TrimSuffix(fmt.Sprintf("%s/repositories/%d/%s", github.Host, repo.id, tail), "/")
			if r.URL.RawQuery != "" {
				target += "?" + r.URL.RawQuery
			}
			return answer{http.StatusMovedPermanently, map[string]any{"message": "Moved Permanently", "url": target}, map[string]string{"Location": target}}
		}
	case parts[0] == "repositories" && len(parts) >= 2:
		i := slices.IndexFunc(f.repos, func(repo *Repo) bool { return strconv.FormatInt(repo.id, 10) == parts[1] })
		if i < 0 || !g.sees(f.repos[i]) {
			return notFound
		}
		repo, rest = f.repos[i], parts[2:]
	default:
		return notFound
	}
	return f.asReader(r, g, repo, rest)
}

// find looks up a repository by its name. former tells that it has another one now.
func (f *Fake) find(name string) (repo *Repo, former bool) {
	for _, r := range f.repos {
		if strings.EqualFold(r.name, name) && !r.deleted {
			return r, false
		}
	}
	for _, r := range f.repos {
		if slices.ContainsFunc(r.former, func(old string) bool { return strings.EqualFold(old, name) }) && !r.deleted {
			return r, true
		}
	}
	return nil, false
}

func (f *Fake) convert(code string) answer {
	a := f.codes[code]
	if a == nil {
		return notFound
	}
	delete(f.codes, code)
	f.apps = append(f.apps, a)
	var secret any
	if !a.quiet {
		secret = a.secret
	}
	return answer{status: http.StatusCreated, value: map[string]any{
		"id": a.id, "slug": a.slug, "name": "Kura", "client_id": a.ClientID(), "client_secret": "client-secret", "webhook_secret": secret,
		"pem": a.Key(), "owner": ownerJSON(a.owner), "html_url": github.AppURL(a.slug), "permissions": github.Permissions, "events": github.Events,
	}}
}

func (f *Fake) asApp(r *http.Request, a *App, parts []string) answer {
	installation := func() map[string]any {
		out := map[string]any{"id": a.installation, "account": ownerJSON(a.owner), "app_id": a.id, "app_slug": a.slug, "repository_selection": "selected",
			"html_url": fmt.Sprintf("%s/settings/installations/%d", github.Web, a.installation), "permissions": a.grantedPerms(), "events": a.subscribedEvents(), "suspended_at": nil}
		if a.all {
			out["repository_selection"] = "all"
		}
		if a.paused {
			out["suspended_at"] = f.now
		}
		return out
	}
	mine := len(parts) > 1 && a.installation != 0 && parts[1] == strconv.FormatInt(a.installation, 10)
	switch {
	case len(parts) == 1 && parts[0] == "installations" && r.Method == http.MethodGet:
		list := []map[string]any{}
		if a.installation != 0 {
			list = append(list, installation())
		}
		page, header := paged(f, r, list)
		return answer{http.StatusOK, page, header}
	case len(parts) == 2 && parts[0] == "installations" && mine && r.Method == http.MethodGet:
		return ok(installation())
	case len(parts) == 3 && parts[0] == "installations" && mine && parts[2] == "access_tokens" && r.Method == http.MethodPost:
		if a.paused {
			return refuse(http.StatusForbidden, "This installation has been suspended")
		}
		var req struct {
			RepositoryIDs []int64           `json:"repository_ids"`
			Repositories  []string          `json:"repositories"`
			Permissions   map[string]string `json:"permissions"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			return refuse(http.StatusBadRequest, "Problems parsing JSON")
		}
		have := a.grantedPerms()
		perms := have
		if len(req.Permissions) > 0 {
			if !github.CoversPermissions(have, req.Permissions) {
				return refuse(http.StatusUnprocessableEntity, "The permissions requested are not granted to this installation.")
			}
			perms = maps.Clone(req.Permissions)
		}
		var scoped []*Repo
		for _, id := range req.RepositoryIDs {
			i := slices.IndexFunc(f.repos, func(repo *Repo) bool { return repo.id == id && a.sees(repo) })
			if i < 0 {
				return refuse(http.StatusUnprocessableEntity, "Repository does not exist or is not accessible to the parent installation.")
			}
			scoped = append(scoped, f.repos[i])
		}
		for _, name := range req.Repositories {
			if strings.Contains(name, "/") {
				return refuse(http.StatusUnprocessableEntity, "Repository names must not include the owner prefix.")
			}
			i := slices.IndexFunc(f.repos, func(repo *Repo) bool {
				_, shortName, _ := strings.Cut(repo.name, "/")
				return strings.EqualFold(shortName, name) && a.sees(repo)
			})
			if i < 0 {
				return refuse(http.StatusUnprocessableEntity, "Repository does not exist or is not accessible to the parent installation.")
			}
			scoped = append(scoped, f.repos[i])
		}
		token := fmt.Sprintf("installation-token-%d", f.id())
		until := f.now.Add(time.Hour)
		f.tokens[token] = &grant{owner: a.owner, app: a, repos: scoped, perms: perms, expires: until, ends: true}
		return answer{status: http.StatusCreated, value: map[string]any{"token": token, "expires_at": until, "permissions": perms}}
	}
	return notFound
}

func (f *Fake) asReader(r *http.Request, g *grant, repo *Repo, rest []string) answer {
	if out, known := f.aboutIssues(r, repo, rest); known {
		return out
	}
	switch {
	case len(rest) == 0:
		return ok(repo.json())
	case len(rest) == 1 && rest[0] == "releases":
		list := []map[string]any{}
		for _, rel := range slices.Backward(repo.releases) {
			if !rel.draft || f.readersSeeDrafts {
				list = append(list, repo.releaseJSON(rel))
			}
		}
		page, header := paged(f, r, list)
		return answer{http.StatusOK, page, header}
	case len(rest) == 1 && rest[0] == "tags":
		list := []map[string]any{}
		for name, sha := range repo.tags {
			list = append(list, map[string]any{"name": name, "commit": map[string]any{"sha": sha}})
		}
		slices.SortFunc(list, func(a, b map[string]any) int { return strings.Compare(b["name"].(string), a["name"].(string)) })
		page, header := paged(f, r, list)
		return answer{http.StatusOK, page, header}
	case len(rest) == 2 && rest[0] == "branches":
		sha := repo.branches[rest[1]]
		if sha == "" {
			return refuse(http.StatusNotFound, "Branch not found")
		}
		return ok(map[string]any{"name": rest[1], "commit": map[string]any{"sha": sha}, "protected": false})
	case len(rest) >= 4 && rest[0] == "git" && rest[1] == "ref" && rest[2] == "tags" && r.Method == http.MethodGet:
		if !g.allows("contents", "read") {
			return refuse(http.StatusForbidden, "Resource not accessible by integration")
		}
		tagName := strings.Join(rest[3:], "/")
		sha := repo.tags[tagName]
		if sha == "" {
			return notFound
		}
		objType, objSHA := "commit", sha
		for _, obj := range repo.tagObjects {
			if obj.tag == tagName && obj.object == sha {
				objType, objSHA = "tag", obj.sha
				break
			}
		}
		return ok(map[string]any{
			"ref":    "refs/tags/" + tagName,
			"object": map[string]any{"type": objType, "sha": objSHA},
		})
	case len(rest) == 3 && rest[0] == "git" && rest[1] == "tags" && r.Method == http.MethodGet:
		if !g.allows("contents", "read") {
			return refuse(http.StatusForbidden, "Resource not accessible by integration")
		}
		obj, exists := repo.tagObjects[rest[2]]
		if !exists {
			return notFound
		}
		return ok(map[string]any{
			"sha":     obj.sha,
			"tag":     obj.tag,
			"message": obj.message,
			"object":  map[string]any{"type": obj.typ, "sha": obj.object},
		})
	case len(rest) == 2 && rest[0] == "git" && rest[1] == "tags" && r.Method == http.MethodPost:
		if !g.allows("contents", "write") {
			return refuse(http.StatusForbidden, "Resource not accessible by integration")
		}
		if repo.createTagStatus != 0 {
			msg := repo.createTagMsg
			if msg == "" {
				msg = "Tag creation refused"
			}
			return refuse(repo.createTagStatus, msg)
		}
		var in struct {
			Tag     string `json:"tag"`
			Message string `json:"message"`
			Object  string `json:"object"`
			Type    string `json:"type"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			return refuse(http.StatusBadRequest, "Problems parsing JSON")
		}
		if in.Tag == "" || in.Object == "" || repo.commits[in.Object] == nil {
			return refuse(http.StatusUnprocessableEntity, "Invalid tag object")
		}
		typ := in.Type
		if typ == "" {
			typ = "commit"
		}
		sum := sha256.Sum256([]byte(fmt.Sprintf("tag:%s:%s:%s:%d", in.Tag, in.Message, in.Object, f.id())))
		objSHA := hex.EncodeToString(sum[:20])
		if repo.tagObjects == nil {
			repo.tagObjects = map[string]tagObject{}
		}
		repo.tagObjects[objSHA] = tagObject{sha: objSHA, tag: in.Tag, message: in.Message, object: in.Object, typ: typ}
		repo.tagCreateCount++
		return answer{status: http.StatusCreated, value: map[string]any{
			"sha": objSHA, "tag": in.Tag, "message": in.Message,
			"object": map[string]any{"type": typ, "sha": in.Object},
		}}
	case len(rest) == 2 && rest[0] == "git" && rest[1] == "refs" && r.Method == http.MethodPost:
		if !g.allows("contents", "write") {
			return refuse(http.StatusForbidden, "Resource not accessible by integration")
		}
		if repo.createRefStatus != 0 {
			msg := repo.createRefMsg
			if msg == "" {
				msg = "Reference creation refused"
			}
			return refuse(repo.createRefStatus, msg)
		}
		var in struct {
			Ref string `json:"ref"`
			SHA string `json:"sha"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			return refuse(http.StatusBadRequest, "Problems parsing JSON")
		}
		tagName, okTag := strings.CutPrefix(in.Ref, "refs/tags/")
		if !okTag || tagName == "" {
			return refuse(http.StatusUnprocessableEntity, "Only tag refs supported")
		}
		if repo.tags[tagName] != "" {
			return refuse(http.StatusUnprocessableEntity, "Reference already exists")
		}
		commitSHA := in.SHA
		objType := "commit"
		if obj, exists := repo.tagObjects[in.SHA]; exists {
			commitSHA = obj.object
			objType = "tag"
		}
		if repo.commits[commitSHA] == nil {
			return refuse(http.StatusUnprocessableEntity, "Target commit not found")
		}
		repo.tag(tagName, commitSHA)
		repo.refCreateCount++
		if repo.loseNextRefAnswer {
			repo.loseNextRefAnswer = false
			// Return sentinel status -1 so serve drops the connection after persisting.
			return answer{status: -1}
		}
		return answer{status: http.StatusCreated, value: map[string]any{
			"ref":    in.Ref,
			"object": map[string]any{"type": objType, "sha": in.SHA},
		}}
	case len(rest) >= 4 && rest[0] == "git" && rest[1] == "refs" && rest[2] == "heads" && r.Method == http.MethodDelete:
		if !g.allows("contents", "write") {
			return refuse(http.StatusForbidden, "Resource not accessible by integration")
		}
		if repo.deleteRefStatus != 0 {
			msg := repo.deleteRefMsg
			if msg == "" {
				msg = "Delete failed"
			}
			return refuse(repo.deleteRefStatus, msg)
		}
		branch := strings.Join(rest[3:], "/")
		if repo.branches[branch] == "" {
			return refuse(http.StatusUnprocessableEntity, "Reference does not exist")
		}
		delete(repo.branches, branch)
		return answer{status: http.StatusNoContent}
	case len(rest) == 1 && rest[0] == "pulls":
		if r.Method == http.MethodPost {
			return f.createPull(r, g, repo)
		}
		return f.pullList(r, repo)
	case len(rest) == 2 && rest[0] == "pulls" && r.Method == http.MethodPatch:
		return f.patchPull(r, g, repo, rest[1])
	case len(rest) == 2 && rest[0] == "pulls" && r.Method == http.MethodGet:
		n, err := strconv.ParseInt(rest[1], 10, 64)
		if err != nil {
			return notFound
		}
		p := repo.pulls[n]
		if p == nil {
			return notFound
		}
		return ok(repo.pullDetailJSON(p))
	case len(rest) == 3 && rest[0] == "pulls" && rest[2] == "files" && r.Method == http.MethodGet:
		n, err := strconv.ParseInt(rest[1], 10, 64)
		if err != nil {
			return notFound
		}
		p := repo.pulls[n]
		if p == nil {
			return notFound
		}
		files := repo.pullFiles[n]
		if files == nil {
			files = []github.PullFile{}
		}
		return ok(files)
	case len(rest) == 3 && rest[0] == "pulls" && rest[2] == "commits" && r.Method == http.MethodGet:
		n, err := strconv.ParseInt(rest[1], 10, 64)
		if err != nil {
			return notFound
		}
		p := repo.pulls[n]
		if p == nil {
			return notFound
		}
		base := repo.branches[p.base]
		if base == "" {
			base = p.from
		}
		list, related := repo.between(base, p.head)
		out := []map[string]any{}
		if related {
			for _, c := range list {
				out = append(out, map[string]any{"sha": c.sha})
			}
		} else if p.head != "" {
			out = append(out, map[string]any{"sha": p.head})
		}
		page, header := paged(f, r, out)
		return answer{http.StatusOK, page, header}
	case len(rest) == 3 && rest[0] == "pulls" && rest[2] == "merge" && r.Method == http.MethodPut:
		return f.mergePull(r, g, repo, rest[1])
	case len(rest) == 3 && rest[0] == "commits" && rest[2] == "status" && r.Method == http.MethodGet:
		sha := repo.resolve(rest[1])
		state := repo.commitStatuses[sha]
		if state == "" {
			state = repo.commitStatuses[rest[1]]
		}
		if state == "" {
			if c := repo.commits[sha]; c != nil && c.build != "" {
				hasRuns := false
				for _, cr := range repo.checkRuns {
					if cr.headSHA == sha {
						hasRuns = true
						break
					}
				}
				if !hasRuns {
					switch strings.ToUpper(c.build) {
					case "SUCCESS":
						state = "success"
					case "FAILURE", "ERROR":
						state = "failure"
					default:
						state = "pending"
					}
				}
			}
		}
		if state == "" {
			return ok(map[string]any{"state": "pending", "total_count": 0, "statuses": []any{}})
		}
		return ok(map[string]any{"state": state, "total_count": 1, "statuses": []map[string]any{{"state": state}}})
	case len(rest) == 2 && rest[0] == "commits" && r.Method == http.MethodGet:
		if !g.allows("contents", "read") {
			return refuse(http.StatusForbidden, "Resource not accessible by integration")
		}
		sha := repo.resolve(rest[1])
		c := repo.commits[sha]
		if c == nil {
			return notFound
		}
		parents := make([]map[string]any, 0, len(c.parents))
		for _, p := range c.parents {
			if p != "" {
				parents = append(parents, map[string]any{"sha": p})
			}
		}
		files := c.files
		if files == nil {
			files = []github.CommitFile{}
		}
		return ok(map[string]any{
			"sha":     c.sha,
			"parents": parents,
			"files":   files,
		})
	case len(rest) == 2 && rest[0] == "compare" && r.Method == http.MethodGet:
		if !g.allows("contents", "read") {
			return refuse(http.StatusForbidden, "Resource not accessible by integration")
		}
		baseRef, headRef, sep := strings.Cut(rest[1], "...")
		if !sep {
			return notFound
		}
		baseSHA, headSHA := repo.resolve(baseRef), repo.resolve(headRef)
		if baseSHA == "" || headSHA == "" {
			return notFound
		}
		baseSet := map[string]bool{}
		for _, c := range repo.upTo(baseSHA) {
			baseSet[c.sha] = true
		}
		headList := repo.upTo(headSHA)
		headSet := map[string]bool{}
		for _, c := range headList {
			headSet[c.sha] = true
		}
		ahead, behind := 0, 0
		for sha := range headSet {
			if !baseSet[sha] {
				ahead++
			}
		}
		for sha := range baseSet {
			if !headSet[sha] {
				behind++
			}
		}
		mergeBase := ""
		var mergeBaseOrder int64 = -1
		for _, c := range headList {
			if baseSet[c.sha] && c.order > mergeBaseOrder {
				mergeBase = c.sha
				mergeBaseOrder = c.order
			}
		}
		files := []github.CommitFile{}
		if headCommit := repo.commits[headSHA]; headCommit != nil && len(headCommit.parents) == 2 && headCommit.parents[0] == baseSHA && headCommit.files != nil {
			files = append(files, headCommit.files...)
		} else {
			byFile := map[string]github.CommitFile{}
			var order []string
			for _, c := range headList {
				if baseSet[c.sha] {
					continue
				}
				for _, f := range c.files {
					if _, seen := byFile[f.Filename]; !seen {
						order = append(order, f.Filename)
					}
					byFile[f.Filename] = f
				}
			}
			for _, name := range order {
				files = append(files, byFile[name])
			}
		}
		status := "identical"
		switch {
		case ahead > 0 && behind > 0:
			status = "diverged"
		case ahead > 0:
			status = "ahead"
		case behind > 0:
			status = "behind"
		}
		return ok(map[string]any{
			"status":        status,
			"ahead_by":      ahead,
			"behind_by":     behind,
			"total_commits": ahead,
			"merge_base_commit": map[string]any{
				"sha": mergeBase,
			},
			"files": files,
		})
	case len(rest) == 3 && rest[0] == "commits" && rest[2] == "check-suites" && r.Method == http.MethodGet:
		if !g.allows("checks", "read") {
			return refuse(http.StatusForbidden, "Resource not accessible by integration")
		}
		sha := repo.resolve(rest[1])
		list := []map[string]any{}
		for _, s := range repo.checkSuites {
			if s.headSHA == sha || s.headSHA == rest[1] {
				count := 0
				for _, cr := range repo.checkRuns {
					if cr.suiteID == s.id {
						count++
					}
				}
				list = append(list, map[string]any{
					"id": s.id, "head_sha": s.headSHA, "status": s.status, "conclusion": s.conclusion,
					"latest_check_runs_count": count,
					"app":                     map[string]any{"slug": s.appSlug},
				})
			}
		}
		return ok(map[string]any{"total_count": len(list), "check_suites": list})
	case len(rest) == 3 && rest[0] == "check-suites" && rest[2] == "check-runs" && r.Method == http.MethodGet:
		if !g.allows("checks", "read") {
			return refuse(http.StatusForbidden, "Resource not accessible by integration")
		}
		suiteID, err := strconv.ParseInt(rest[1], 10, 64)
		if err != nil {
			return notFound
		}
		list := []map[string]any{}
		for _, cr := range repo.checkRuns {
			if cr.suiteID == suiteID {
				list = append(list, map[string]any{
					"id": cr.id, "name": cr.name, "head_sha": cr.headSHA, "status": cr.status,
					"conclusion": cr.conclusion, "html_url": cr.url, "details_url": cr.detailsURL,
					"app": map[string]any{"slug": cr.appSlug},
				})
			}
		}
		return ok(map[string]any{"total_count": len(list), "check_runs": list})
	case len(rest) == 2 && rest[0] == "actions" && rest[1] == "runs" && r.Method == http.MethodGet:
		if !g.allows("actions", "read") {
			return refuse(http.StatusForbidden, "Resource not accessible by integration")
		}
		suiteFilter, _ := strconv.ParseInt(r.URL.Query().Get("check_suite_id"), 10, 64)
		shaFilter := r.URL.Query().Get("head_sha")
		list := []map[string]any{}
		for _, wr := range repo.workflowRuns {
			if suiteFilter != 0 && wr.suiteID != suiteFilter {
				continue
			}
			if shaFilter != "" && wr.headSHA != shaFilter {
				continue
			}
			list = append(list, workflowRunJSON(repo, wr))
		}
		return ok(map[string]any{"total_count": len(list), "workflow_runs": list})
	case len(rest) == 3 && rest[0] == "actions" && rest[1] == "runs" && r.Method == http.MethodGet:
		if !g.allows("actions", "read") {
			return refuse(http.StatusForbidden, "Resource not accessible by integration")
		}
		runID, err := strconv.ParseInt(rest[2], 10, 64)
		if err != nil {
			return notFound
		}
		for _, wr := range repo.workflowRuns {
			if wr.id == runID {
				return ok(workflowRunJSON(repo, wr))
			}
		}
		return notFound
	case len(rest) == 4 && rest[0] == "actions" && rest[1] == "runs" && rest[3] == "artifacts" && r.Method == http.MethodGet:
		if !g.allows("actions", "read") {
			return refuse(http.StatusForbidden, "Resource not accessible by integration")
		}
		runID, err := strconv.ParseInt(rest[2], 10, 64)
		if err != nil {
			return notFound
		}
		var run *workflowRun
		for _, wr := range repo.workflowRuns {
			if wr.id == runID {
				run = wr
				break
			}
		}
		if run == nil {
			return notFound
		}
		list := []map[string]any{}
		for _, a := range repo.artifacts {
			if a.runID != runID {
				continue
			}
			entry := map[string]any{
				"id":                   a.id,
				"name":                 a.name,
				"size_in_bytes":        a.sizeInBytes,
				"expired":              a.expired,
				"archive_download_url": fmt.Sprintf("%s/repos/%s/actions/artifacts/%d/zip", github.Host, repo.name, a.id),
				"created_at":           moment(a.createdAt),
				"expires_at":           moment(a.expiresAt),
			}
			if !a.noDigest && a.digest != "" {
				entry["digest"] = a.digest
			}
			if !a.omitWorkflowRun {
				repoID := a.repoID
				if repoID == 0 {
					repoID = run.repoID
				}
				if repoID == 0 {
					repoID = repo.id
				}
				headRepoID := a.headRepoID
				if headRepoID == 0 {
					headRepoID = run.headRepoID
				}
				if headRepoID == 0 {
					headRepoID = repo.id
				}
				entry["workflow_run"] = map[string]any{
					"id":                 run.id,
					"repository_id":      repoID,
					"head_repository_id": headRepoID,
					"head_branch":        run.headBranch,
					"head_sha":           run.headSHA,
				}
			}
			list = append(list, entry)
		}
		return ok(map[string]any{"total_count": len(list), "artifacts": list})
	case len(rest) == 4 && rest[0] == "actions" && rest[1] == "artifacts" && rest[3] == "zip" && r.Method == http.MethodGet:
		if !g.allows("actions", "read") {
			return refuse(http.StatusForbidden, "Resource not accessible by integration")
		}
		artID, err := strconv.ParseInt(rest[2], 10, 64)
		if err != nil {
			return notFound
		}
		for _, a := range repo.artifacts {
			if a.id != artID {
				continue
			}
			if a.downloadStatus != 0 {
				return refuse(a.downloadStatus, "Artifact unavailable")
			}
			if a.expired {
				return refuse(http.StatusGone, "Artifact has expired")
			}
			if a.redirectLocation != "" {
				return answer{status: http.StatusFound, header: map[string]string{"Location": a.redirectLocation}}
			}
			if repo.artifactRedirect {
				return answer{status: http.StatusFound, header: map[string]string{"Location": fmt.Sprintf("%s/_artifacts/%d?sig=fake-artifact-sig", github.Host, a.id)}}
			}
			return answer{status: http.StatusOK, value: rawPayload{body: a.zip, contentType: "application/zip"}}
		}
		return notFound
	case len(rest) == 4 && rest[0] == "actions" && rest[1] == "runs" && rest[3] == "jobs" && r.Method == http.MethodGet:
		if !g.allows("actions", "read") {
			return refuse(http.StatusForbidden, "Resource not accessible by integration")
		}
		runID, err := strconv.ParseInt(rest[2], 10, 64)
		if err != nil {
			return notFound
		}
		list := []map[string]any{}
		for _, j := range repo.workflowJobs {
			if j.runID == runID {
				entry := map[string]any{
					"id": j.id, "run_id": j.runID, "name": j.name, "head_sha": j.headSHA,
					"status": j.status, "conclusion": j.conclusion, "html_url": j.url,
				}
				if j.runAttempt > 0 {
					entry["run_attempt"] = j.runAttempt
				}
				if !j.createdAt.IsZero() {
					entry["created_at"] = moment(j.createdAt)
				}
				if !j.startedAt.IsZero() {
					entry["started_at"] = moment(j.startedAt)
				}
				if !j.completedAt.IsZero() {
					entry["completed_at"] = moment(j.completedAt)
				}
				if len(j.steps) > 0 {
					entry["steps"] = j.steps
				}
				list = append(list, entry)
			}
		}
		return ok(map[string]any{"total_count": len(list), "jobs": list})
	case len(rest) == 4 && rest[0] == "actions" && rest[1] == "jobs" && rest[3] == "logs" && r.Method == http.MethodGet:
		if !g.allows("actions", "read") {
			return refuse(http.StatusForbidden, "Resource not accessible by integration")
		}
		jobID, err := strconv.ParseInt(rest[2], 10, 64)
		if err != nil {
			return notFound
		}
		for _, j := range repo.workflowJobs {
			if j.id == jobID {
				if j.logStatus != 0 {
					return refuse(j.logStatus, "Log unavailable")
				}
				if repo.logRedirect {
					return answer{status: http.StatusFound, header: map[string]string{"Location": fmt.Sprintf("%s/_logs/%d", github.Host, j.id)}}
				}
				return answer{status: http.StatusOK, value: rawPayload{body: []byte(j.log), contentType: "text/plain; charset=utf-8"}}
			}
		}
		return notFound
	}
	return notFound
}

func workflowRunJSON(repo *Repo, wr *workflowRun) map[string]any {
	wfPath := wr.path
	if !wr.pathSet && wfPath == "" {
		wfPath = ".github/workflows/ci.yml"
	}
	repoID := wr.repoID
	if repoID == 0 {
		repoID = repo.id
	}
	headRepoID := wr.headRepoID
	if headRepoID == 0 {
		headRepoID = repo.id
	}
	repoName := wr.repoName
	if repoName == "" {
		repoName = repo.name
	}
	headRepoName := wr.headRepoName
	if headRepoName == "" {
		headRepoName = repo.name
	}
	entry := map[string]any{
		"id":              wr.id,
		"workflow_id":     wr.workflowID,
		"name":            wr.name,
		"path":            wfPath,
		"event":           wr.event,
		"head_branch":     wr.headBranch,
		"check_suite_id":  wr.suiteID,
		"head_sha":        wr.headSHA,
		"status":          wr.status,
		"conclusion":      wr.conclusion,
		"html_url":        wr.url,
		"repository":      map[string]any{"id": repoID, "full_name": repoName},
		"head_repository": map[string]any{"id": headRepoID, "full_name": headRepoName},
	}
	if wr.runNumber > 0 {
		entry["run_number"] = wr.runNumber
	}
	if wr.runAttempt > 0 {
		entry["run_attempt"] = wr.runAttempt
	}
	if !wr.createdAt.IsZero() {
		entry["created_at"] = moment(wr.createdAt)
	}
	if !wr.runStartedAt.IsZero() {
		entry["run_started_at"] = moment(wr.runStartedAt)
	}
	return entry
}

func (f *Fake) createPull(r *http.Request, g *grant, repo *Repo) answer {
	if !g.allows("pull_requests", "write") {
		return refuse(http.StatusForbidden, "Resource not accessible by integration")
	}
	var in struct {
		Title string `json:"title"`
		Body  string `json:"body"`
		Head  string `json:"head"`
		Base  string `json:"base"`
		Draft bool   `json:"draft"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		return refuse(http.StatusBadRequest, "Problems parsing JSON")
	}
	if in.Draft && repo.noDrafts {
		return refuse(http.StatusUnprocessableEntity, "Draft pull requests are not supported for private repositories on this plan")
	}
	if in.Base == "" {
		in.Base = "main"
	}
	if in.Head == "" || in.Title == "" {
		return refuse(http.StatusUnprocessableEntity, "Validation Failed")
	}
	if repo.branches[in.Base] == "" {
		return refuse(http.StatusUnprocessableEntity, "Validation Failed")
	}
	for _, p := range repo.pulls {
		if p.state == github.Open && !p.fork && p.branch == in.Head && p.base == in.Base {
			return refuse(http.StatusUnprocessableEntity, "A pull request already exists for "+repo.owner()+":"+in.Head)
		}
	}
	headSHA := repo.branches[in.Head]
	if headSHA == "" {
		headSHA = repo.commit(in.Title, "bot", []string{repo.branches[in.Base]}).sha
		repo.branches[in.Head] = headSHA
	}
	repo.number++
	now := f.tick()
	mergeable := true
	p := &pull{
		number: repo.number, title: in.Title, text: in.Body, author: "kura", bot: true, draft: in.Draft,
		association: "NONE", branch: in.Head, base: in.Base, head: headSHA, state: github.Open,
		mergeable: &mergeable, mergeableState: "clean", created: now, updated: now, from: repo.branches[in.Base],
	}
	repo.pulls[p.number] = p
	repo.tellPull("opened", p)
	return answer{status: http.StatusCreated, value: repo.pullDetailJSON(p)}
}

func (f *Fake) patchPull(r *http.Request, g *grant, repo *Repo, numStr string) answer {
	if !g.allows("pull_requests", "write") {
		return refuse(http.StatusForbidden, "Resource not accessible by integration")
	}
	n, err := strconv.ParseInt(numStr, 10, 64)
	if err != nil {
		return notFound
	}
	p := repo.pulls[n]
	if p == nil {
		return notFound
	}
	var in struct {
		Title *string `json:"title"`
		Body  *string `json:"body"`
		Base  *string `json:"base"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		return refuse(http.StatusBadRequest, "Problems parsing JSON")
	}
	if in.Title != nil {
		p.title = *in.Title
	}
	if in.Body != nil {
		p.text = *in.Body
	}
	if in.Base != nil {
		p.base = *in.Base
	}
	p.updated = f.tick()
	return ok(repo.pullDetailJSON(p))
}

func (f *Fake) mergePull(r *http.Request, g *grant, repo *Repo, numStr string) answer {
	if !g.allows("pull_requests", "write") || !g.allows("contents", "write") {
		return refuse(http.StatusForbidden, "Resource not accessible by integration")
	}
	n, err := strconv.ParseInt(numStr, 10, 64)
	if err != nil {
		return notFound
	}
	p := repo.pulls[n]
	if p == nil {
		return notFound
	}
	var in struct {
		SHA           string  `json:"sha"`
		MergeMethod   string  `json:"merge_method"`
		CommitTitle   *string `json:"commit_title"`
		CommitMessage *string `json:"commit_message"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		return refuse(http.StatusBadRequest, "Problems parsing JSON")
	}
	if p.draft {
		return refuse(http.StatusMethodNotAllowed, "Pull Request is still a draft")
	}
	if p.state != github.Open {
		return refuse(http.StatusMethodNotAllowed, "Pull Request is not open")
	}
	if repo.mergeStatus != 0 {
		msg := repo.mergeMsg
		if msg == "" {
			msg = "Protected branch"
		}
		return refuse(repo.mergeStatus, msg)
	}
	if in.SHA == "" || in.SHA != p.head {
		return refuse(http.StatusConflict, "Head branch was modified. Review and try the merge again.")
	}
	if p.mergeable != nil && !*p.mergeable {
		return refuse(http.StatusMethodNotAllowed, "Pull Request is not mergeable")
	}
	method := in.MergeMethod
	if method == "" {
		method = "merge"
	}
	allowed := (method == "squash" && !repo.noSquash) || (method == "merge" && !repo.noMergeCommit) || (method == "rebase" && !repo.noRebase)
	if !allowed {
		return refuse(http.StatusMethodNotAllowed, "Merge method is not allowed for this repository")
	}
	commitMsg := "Merge PR #" + strconv.FormatInt(p.number, 10)
	if in.CommitTitle != nil {
		commitMsg = *in.CommitTitle
		if in.CommitMessage != nil && *in.CommitMessage != "" {
			commitMsg += "\n\n" + *in.CommitMessage
		}
	}
	mergeCommit := repo.commit(commitMsg, "kura", []string{repo.branches[p.base], p.head})
	repo.branches[p.base] = mergeCommit.sha
	now := f.tick()
	p.state, p.merged, p.updated = github.Merged, now, now
	if repo.mergedMethod == nil {
		repo.mergedMethod = map[int64]string{}
	}
	repo.mergedMethod[p.number] = method
	if repo.mergedCommit == nil {
		repo.mergedCommit = map[int64]MergedCommit{}
	}
	mc := MergedCommit{Method: method, HasTitle: in.CommitTitle != nil, HasMessage: in.CommitMessage != nil}
	if in.CommitTitle != nil {
		mc.Title = *in.CommitTitle
	}
	if in.CommitMessage != nil {
		mc.Message = *in.CommitMessage
	}
	repo.mergedCommit[p.number] = mc
	repo.tellPull("closed", p)
	return ok(map[string]any{"sha": mergeCommit.sha, "merged": true, "message": "Pull Request successfully merged"})
}

func (f *Fake) pullList(r *http.Request, repo *Repo) answer {
	q := r.URL.Query()
	headFilter := q.Get("head")
	baseFilter := q.Get("base")
	var found []*pull
	for _, p := range repo.pulls {
		open := p.state == github.Open
		if state := q.Get("state"); state != "all" && (state == "closed") == open {
			continue
		}
		if headFilter != "" {
			wantBranch := headFilter
			if owner, branch, ok := strings.Cut(headFilter, ":"); ok {
				if !strings.EqualFold(owner, repo.owner()) || p.fork {
					continue
				}
				wantBranch = branch
			}
			if p.branch != wantBranch {
				continue
			}
		}
		if baseFilter != "" && p.base != baseFilter {
			continue
		}
		found = append(found, p)
	}
	slices.SortFunc(found, func(a, b *pull) int {
		n := a.created.Compare(b.created)
		if q.Get("sort") == "updated" {
			n = a.updated.Compare(b.updated)
		}
		if q.Get("direction") == "desc" {
			n = -n
		}
		return n
	})
	list := make([]map[string]any, len(found))
	for i, p := range found {
		list[i] = repo.pullJSON(p)
	}
	page, header := paged(f, r, list)
	return answer{http.StatusOK, page, header}
}

// paged cuts a list and says where the next part is.
func paged(f *Fake, r *http.Request, list []map[string]any) ([]map[string]any, map[string]string) {
	q := r.URL.Query()
	size, err := strconv.Atoi(q.Get("per_page"))
	if err != nil || size < 1 {
		size = 30
	}
	if size = min(size, 100); f.pageSize > 0 {
		size = min(size, f.pageSize)
	}
	page, err := strconv.Atoi(q.Get("page"))
	if err != nil || page < 1 {
		page = 1
	}
	from := min((page-1)*size, len(list))
	to := min(from+size, len(list))
	var links []string
	link := func(rel string, page int) {
		q.Set("page", strconv.Itoa(page))
		links = append(links, fmt.Sprintf(`<%s%s?%s>; rel="%s"`, github.Host, r.URL.EscapedPath(), q.Encode(), rel))
	}
	if page > 1 {
		link("prev", page-1)
	}
	if to < len(list) {
		link("next", page+1)
		link("last", (len(list)+size-1)/size)
	}
	out := append([]map[string]any{}, list[from:to]...)
	if len(links) == 0 {
		return out, nil
	}
	return out, map[string]string{"Link": strings.Join(links, ", ")}
}

// UserID is the number of an account. The same name always has the same.
func UserID(login string) int64 {
	sum := sha256.Sum256([]byte(strings.ToLower(login)))
	return int64(sum[0])<<16 | int64(sum[1])<<8 | int64(sum[2]) + 1
}

func ownerJSON(login string) map[string]any {
	kind := "User"
	if strings.Contains(login, "-") {
		kind = "Organization"
	}
	return map[string]any{"login": login, "id": UserID(login), "type": kind}
}

func (r *Repo) json() map[string]any {
	return map[string]any{"id": r.id, "name": r.name[strings.IndexByte(r.name, '/')+1:], "full_name": r.name, "private": r.private, "archived": false, "has_issues": !r.noIssues,
		"allow_squash_merge": !r.noSquash, "allow_merge_commit": !r.noMergeCommit, "allow_rebase_merge": !r.noRebase,
		"default_branch": "main", "html_url": github.RepoURL(r.name), "owner": ownerJSON(r.owner())}
}

func moment(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UTC().Format(time.RFC3339)
}

func (r *Repo) releaseJSON(rel *release) map[string]any {
	at, created := "tag/"+url.PathEscape(rel.tag), rel.created
	if rel.draft {
		at = fmt.Sprintf("tag/untagged-%020x", rel.id)
	} else if c := r.commits[r.tags[rel.tag]]; c != nil {
		// Once it is public, it has the time of its commit.
		created = c.at
	}
	return map[string]any{"id": rel.id, "tag_name": rel.tag, "target_commitish": rel.target, "name": rel.title, "body": rel.notes, "draft": rel.draft,
		"prerelease": rel.prerelease, "created_at": moment(created), "published_at": moment(rel.published), "updated_at": moment(rel.updated),
		"html_url": github.RepoURL(r.name) + "/releases/" + at, "author": ownerJSON("ada")}
}

func (r *Repo) pullJSON(p *pull) map[string]any {
	state := github.Closed
	if p.state == github.Open {
		state = github.Open
	}
	user := ownerJSON(p.author)
	if p.bot {
		user["login"], user["type"] = p.author+"[bot]", "Bot"
	}
	from := r.id
	if p.fork {
		from = p.forkID
	}
	return map[string]any{"number": p.number, "title": p.title, "body": p.text, "html_url": r.pullURL(p), "state": state, "draft": p.draft, "user": user,
		"head":               map[string]any{"ref": p.branch, "sha": p.head, "repo": map[string]any{"id": from}},
		"base":               map[string]any{"ref": p.base, "sha": r.branches[p.base], "repo": map[string]any{"id": r.id}},
		"author_association": p.association, "created_at": moment(p.created), "updated_at": moment(p.updated), "merged_at": moment(p.merged)}
}

func (r *Repo) pullDetailJSON(p *pull) map[string]any {
	out := r.pullJSON(p)
	out["node_id"] = r.PullNodeID(p.number)
	out["mergeable"] = p.mergeable
	if p.mergeableState != "" {
		out["mergeable_state"] = p.mergeableState
	}
	return out
}

func (r *Repo) pullURL(p *pull) string {
	return fmt.Sprintf("%s/pull/%d", github.RepoURL(r.name), p.number)
}

// GraphQL. Queries and mutations are known by their names, and an answer has more than was asked for.

var operation = regexp.MustCompile(`^(?:query|mutation) (\w+)`)

type graphAnswer struct {
	Data   any              `json:"data"`
	Errors []map[string]any `json:"errors,omitempty"`
}

func (f *Fake) graph(r *http.Request, limited bool) answer {
	var in struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		return refuse(http.StatusBadRequest, "Problems parsing JSON")
	}
	m := operation.FindStringSubmatch(in.Query)
	if m == nil {
		return refuse(http.StatusBadRequest, "A query was not specified")
	}
	f.calls = append(f.calls, m[1])
	g := f.grantOf(r)
	if g == nil {
		return refuse(http.StatusUnauthorized, "Bad credentials")
	}
	if g.app != nil && g.app.paused {
		return refuse(http.StatusForbidden, "This installation has been suspended")
	}
	if limited {
		return ok(graphAnswer{Errors: []map[string]any{{"type": "RATE_LIMITED", "message": "API rate limit exceeded"}}})
	}
	if m[1] == "MarkPullReady" {
		if !g.allows("pull_requests", "write") {
			return refuse(http.StatusForbidden, "Resource not accessible by integration")
		}
		idStr, _ := in.Variables["id"].(string)
		for _, rr := range f.repos {
			if !g.sees(rr) {
				continue
			}
			for _, p := range rr.pulls {
				if rr.PullNodeID(p.number) == idStr {
					p.draft = false
					p.updated = f.tick()
					rr.tellPull("ready_for_review", p)
					return ok(graphAnswer{Data: map[string]any{"markPullRequestReadyForReview": map[string]any{
						"pullRequest": map[string]any{"id": idStr, "isDraft": false},
					}}})
				}
			}
		}
		return ok(graphAnswer{Errors: []map[string]any{{"type": "NOT_FOUND", "message": "Pull request not found"}}})
	}
	text := func(name string) string { s, _ := in.Variables[name].(string); return s }
	repo, _ := f.find(text("owner") + "/" + text("name"))
	if repo == nil || !g.sees(repo) {
		return ok(graphAnswer{map[string]any{"repository": nil}, []map[string]any{{"type": "NOT_FOUND", "path": []any{"repository"},
			"message": "Could not resolve to a Repository with that name."}}})
	}
	size := 100
	if f.pageSize > 0 {
		size = f.pageSize
	}
	after, _ := strconv.Atoi(text("after"))
	commits := func(list []*commit) map[string]any {
		from := min(after, len(list))
		to := min(from+size, len(list))
		nodes := []any{}
		for _, c := range list[from:to] {
			nodes = append(nodes, repo.commitGraph(c))
		}
		return map[string]any{"totalCount": len(list), "nodes": nodes, "pageInfo": map[string]any{"hasNextPage": to < len(list), "endCursor": strconv.Itoa(to)}}
	}
	inside := map[string]any{}
	out := graphAnswer{Data: map[string]any{"repository": inside}}
	switch m[1] {
	case "Compare":
		base, head := repo.resolve(text("base")), repo.resolve(text("head"))
		inside["ref"] = nil
		if base == "" {
			break
		}
		inside["ref"] = map[string]any{"compare": nil}
		if list, related := repo.between(base, head); head != "" && related {
			inside["ref"] = map[string]any{"compare": map[string]any{"headTarget": map[string]any{"oid": head}, "commits": commits(list)}}
		}
	case "History":
		inside["object"] = nil
		if head := repo.resolve(text("head")); head != "" {
			list := repo.upTo(head)
			slices.Reverse(list)
			inside["object"] = map[string]any{"oid": head, "history": commits(list)}
		}
	case "Pulls", "Builds", "Commits", "TagTimes":
		for i := 0; ; i++ {
			v, there := in.Variables[fmt.Sprintf("v%d", i)]
			if !there {
				break
			}
			name := fmt.Sprintf("a%d", i)
			found := repo.one(m[1], v)
			inside[name] = found
			if m[1] == "Pulls" && found == nil {
				out.Errors = append(out.Errors, map[string]any{"type": "NOT_FOUND", "path": []any{"repository", name},
					"message": "Could not resolve to a PullRequest with that number."})
			}
			// Build results are for apps only.
			if found, _ := found.(map[string]any); found["statusCheckRollup"] != nil && g.app == nil {
				found["statusCheckRollup"] = nil
				if strings.Contains(in.Query, "statusCheckRollup") {
					out.Errors = append(out.Errors, map[string]any{"type": "FORBIDDEN", "path": []any{"repository", name, "statusCheckRollup"},
						"message": "Resource not accessible by personal access token"})
				}
			}
		}
	default:
		return refuse(http.StatusBadRequest, "The test does not know the query "+m[1])
	}
	return ok(out)
}

// one answers one of several parts of the same kind. nil is not there.
func (r *Repo) one(kind string, v any) any {
	if kind == "Pulls" {
		n, _ := v.(float64)
		p := r.pulls[int64(n)]
		if p == nil {
			return nil
		}
		author := map[string]any{"__typename": "User", "login": p.author}
		if p.bot {
			author["__typename"] = "Bot"
		}
		return map[string]any{"number": p.number, "title": p.title, "body": p.text, "url": r.pullURL(p), "state": strings.ToUpper(p.state), "isDraft": p.draft,
			"headRefName": p.branch, "baseRefName": p.base, "headRefOid": p.head, "isCrossRepository": p.fork, "authorAssociation": p.association,
			"createdAt": moment(p.created), "updatedAt": moment(p.updated), "mergedAt": moment(p.merged), "checksUrl": r.pullURL(p) + "/checks",
			"author": author, "statusCheckRollup": rollup(r.commits[p.head])}
	}
	name, _ := v.(string)
	c := r.commits[r.resolve(name)]
	if c == nil {
		return nil
	}
	if kind == "TagTimes" {
		return map[string]any{"target": map[string]any{"committedDate": moment(c.at)}}
	}
	return r.commitGraph(c)
}

func rollup(c *commit) any {
	if c == nil || c.build == "" {
		return nil
	}
	return map[string]any{"state": c.build}
}

func (r *Repo) commitGraph(c *commit) map[string]any {
	author := map[string]any{"name": c.author, "user": map[string]any{"login": c.author}}
	if c.bot {
		author = map[string]any{"name": c.author + "[bot]", "user": nil}
	}
	pulls := []any{}
	for _, n := range c.pulls {
		if r.f.pullsLate {
			break
		}
		p := r.pulls[n]
		pulls = append(pulls, map[string]any{"number": n, "merged": p.state == github.Merged, "baseRefName": p.base})
	}
	return map[string]any{"oid": c.sha, "message": c.message, "url": github.RepoURL(r.name) + "/commit/" + c.sha, "committedDate": moment(c.at),
		"parents": map[string]any{"totalCount": len(c.parents)}, "author": author, "associatedPullRequests": map[string]any{"nodes": pulls},
		"statusCheckRollup": rollup(c)}
}
