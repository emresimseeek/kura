package contract

import (
	"strings"
	"testing"
)

// TestNoGitHub: the server of this suite reaches no GitHub, so nothing is connected.
// What needs an account is refused, and the ways back from GitHub lead somewhere.
func TestNoGitHub(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	c, nobody := w.callers[owner], w.callers[signedOut]
	choice := obj{"account_id": unknownID, "external_id": 1}
	project := "/projects/" + str(w.proj, "id")
	for _, r := range []struct {
		method, path string
		body         any
	}{
		{"DELETE", "/git-accounts/" + unknownID, nil},
		{"GET", "/git-accounts/" + unknownID + "/repos", nil},
		{"POST", project + "/repos/preview", choice},
		{"POST", project + "/repos", choice},
		{"PATCH", "/project-repos/" + unknownID, obj{"follows_releases": true}},
		{"DELETE", "/project-repos/" + unknownID, nil},
		{"POST", "/project-repos/" + unknownID + "/read", nil},
		{"POST", "/project-repos/" + unknownID + "/issues/preview", obj{"state": "open"}},
		{"POST", "/project-repos/" + unknownID + "/issues", obj{"state": "none"}},
		{"POST", "/github-issues/" + unknownID + "/accept", obj{"revision": 1}},
		{"POST", "/github-issues/" + unknownID + "/decline", nil},
		{"POST", "/github-issues/" + unknownID + "/duplicate", obj{"issue": unknownID}},
		{"POST", "/github-comments/" + unknownID + "/accept", obj{"revision": 1}},
		{"POST", "/github-comments/" + unknownID + "/decline", nil},
		{"GET", "/issues/" + unknownID + "/github", nil},
		{"DELETE", "/issues/" + unknownID + "/github", nil},
		{"POST", "/issues/" + unknownID + "/github/text", obj{"title": true, "revision": 1}},
		{"POST", "/changes/" + unknownID + "/issues/" + unknownID, nil},
		{"DELETE", "/changes/" + unknownID + "/issues/" + unknownID, nil},
	} {
		c.send(t, r.method, r.path, r.body).refused(t, 404, "not_found")
		// Issues and projects ask first who is there. An account or a connection that
		// does not exist is not found for everybody, as with sprints and releases.
		if strings.HasPrefix(r.path, "/git-accounts/") || strings.HasPrefix(r.path, "/project-repos/") {
			nobody.send(t, r.method, r.path, r.body).refused(t, 404, "not_found")
		} else {
			nobody.send(t, r.method, r.path, r.body).refused(t, 401, "unauthenticated")
		}
	}

	// Whoever reads the release hears why there is no form.
	release := str(c.object(t, "POST", project+"/releases", obj{"name": "Form " + letters(6)}, "Release & {skipped: string[]}"), "id")
	w.callers[viewer].send(t, "GET", "/releases/"+release+"/github-form", nil).refused(t, 409, "not_connected")

	tokens := "/workspaces/" + w.ws + "/git-accounts/token"
	c.send(t, "POST", tokens, obj{"token": "made-up"}).refused(t, 422, "git_token")
	c.send(t, "POST", tokens, obj{"token": "ghp_" + letters(36)}).refused(t, 422, "git_token_classic")

	back := c.send(t, "GET", "/git/github/created?code=made-up&state=made-up", nil).want(t, 302)
	same(t, "redirect without a beginning", back.header.Get("Location"), "/settings?error=git_expired")
	back = c.send(t, "GET", "/git/github/installed?installation_id=1&state=made-up", nil).want(t, 302)
	same(t, "redirect of an unknown app", back.header.Get("Location"), "/settings")
	nobody.send(t, "POST", "/git/github/"+unknownID+"/events", obj{"zen": "made-up"}).refused(t, 401, "unauthenticated")
}

// TestProjectRepoAddresses checks listing, adding, validating, normalizing, and deleting
// repository addresses without a GitHub account.
func TestProjectRepoAddresses(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	o, mem, vw, nobody := w.callers[owner], w.callers[member], w.callers[viewer], w.callers[signedOut]
	keyAdmin, keyNoDelete, keyRead, keyAgent := w.callers[adminKey], w.callers[noDeleteKey], w.callers[readKey], w.callers[agentKey]
	path := "/projects/" + str(w.proj, "id") + "/repo-addresses"

	// Unauthenticated, non-managers, read-only keys, and member-level agent keys are refused for writes.
	nobody.send(t, "POST", path, obj{"address": "acme/app"}).refused(t, 401, "unauthenticated")
	mem.send(t, "POST", path, obj{"address": "acme/app"}).refused(t, 403, "forbidden")
	vw.send(t, "POST", path, obj{"address": "acme/app"}).refused(t, 403, "forbidden")
	keyRead.send(t, "POST", path, obj{"address": "acme/app"}).refused(t, 403, "forbidden")
	keyAgent.send(t, "POST", path, obj{"address": "acme/app"}).refused(t, 403, "forbidden")
	o.send(t, "POST", "/projects/"+unknownID+"/repo-addresses", obj{"address": "acme/app"}).refused(t, 404, "not_found")

	// Invalid addresses are rejected with 422.
	o.send(t, "POST", path, obj{"address": "not-a-repo"}).refused(t, 422, "invalid")
	o.send(t, "POST", path, obj{"address": "https://github.com/onlyone"}).refused(t, 422, "invalid")

	// Add strips credentials and normalizes host + path.
	created := o.object(t, "POST", path, obj{"address": "https://user:secret@gitlab.example.com/Team/Sub/App.git"}, "ProjectRepoAddress")
	same(t, "normalized address", str(created, "address"), "gitlab.example.com/team/sub/app")
	addrID := str(created, "id")

	// Duplicate in same project is refused.
	o.send(t, "POST", path, obj{"address": "git@gitlab.example.com:team/sub/app.git"}).refused(t, 409, "exists")

	// Reader can list addresses.
	list := vw.list(t, path, "ProjectRepoAddress[]")
	if len(list) != 1 || str(list[0], "id") != addrID {
		t.Fatalf("unexpected repo addresses list: %+v", list)
	}

	// API key with manage level and write scope can add; deleting also requires delete scope.
	keyCreated := keyNoDelete.object(t, "POST", path, obj{"address": "acme/key-added"}, "ProjectRepoAddress")
	keyAddrID := str(keyCreated, "id")
	keyNoDelete.send(t, "DELETE", path+"/"+keyAddrID, nil).refused(t, 403, "forbidden")
	keyRead.send(t, "DELETE", path+"/"+keyAddrID, nil).refused(t, 403, "forbidden")
	keyAgent.send(t, "DELETE", path+"/"+keyAddrID, nil).refused(t, 403, "forbidden")
	keyAdmin.send(t, "DELETE", path+"/"+keyAddrID, nil).want(t, 204)

	// Non-managers cannot delete.
	nobody.send(t, "DELETE", path+"/"+addrID, nil).refused(t, 401, "unauthenticated")
	mem.send(t, "DELETE", path+"/"+addrID, nil).refused(t, 403, "forbidden")

	// Manager deletes cleanly; deleting again is 404.
	o.send(t, "DELETE", path+"/"+addrID, nil).want(t, 204)
	o.send(t, "DELETE", path+"/"+addrID, nil).refused(t, 404, "not_found")
}
