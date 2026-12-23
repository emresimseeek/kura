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
