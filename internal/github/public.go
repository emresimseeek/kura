package github

import (
	"context"
	"net/http"
)

// PublicReleases reads the newest releases of a public repository without a sign-in,
// in the order of GitHub. With an etag that is still right the error is NotChanged.
// The call says nothing about who asks.
func (a API) PublicReleases(ctx context.Context, repo, etag string) (list []Release, newEtag string, err error) {
	target, err := path(repo, "/releases?per_page=30")
	if err != nil {
		return nil, "", err
	}
	h, err := a.call(ctx, http.MethodGet, target, "", etag, nil, &list)
	if err != nil {
		return nil, "", err
	}
	return list, h.Get("Etag"), nil
}
