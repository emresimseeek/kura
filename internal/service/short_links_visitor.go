package service

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"strings"

	"github.com/emresimseeek/kura/internal/store"
)

// shortLinkForVisitor is where a short link leads somebody without an account: to
// the public screen of what it names, and else to the sign-in and back.
func (s *Service) shortLinkForVisitor(ctx context.Context, q *store.Q, code, stored string) (string, error) {
	path, query, _ := strings.Cut(stored, "?")
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	public, err := publicAddress(ctx, q, parts, query)
	switch {
	case err != nil && !errors.Is(err, errNotFound):
		return "", err
	case err == nil && public != "":
		return public, nil
	case parts[0] == "i" || parts[0] == "p":
		// Only an ID. The app asks to sign in and finds the way from it.
		return stored, nil
	}
	// The path says names, so the way back is the short link itself.
	return "/sign-in?redirect=" + url.QueryEscape("/s/"+code), nil
}

// shortLinkForOutsider is where a short link leads somebody with an account who
// may not read what it names: what everybody reads, or an ID that the app finds
// nothing for. A path with names is answered like an unknown link.
func shortLinkForOutsider(ctx context.Context, q *store.Q, stored string) (string, bool, error) {
	path, query, _ := strings.Cut(stored, "?")
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	public, err := publicAddress(ctx, q, parts, query)
	switch {
	case err != nil && !errors.Is(err, errNotFound):
		return "", false, err
	case err == nil && public != "":
		return public, true, nil
	case parts[0] == "i" || parts[0] == "p":
		return stored, true, nil
	}
	return "", false, nil
}

// publicAddress gives the screen for visitors that shows what a stored path of a
// short link names. It is empty, or errNotFound, when there is none.
func publicAddress(ctx context.Context, q *store.Q, parts []string, query string) (string, error) {
	switch {
	case parts[0] == "i" && len(parts) == 2:
		return publicIssueAddress(ctx, q, "", parts[1])
	case parts[0] == "p" && len(parts) == 2:
		readable, err := visitorsRead(ctx, q, []string{parts[1]}, asIf{})
		page, ok := readable[parts[1]]
		if err != nil || !ok {
			return "", err
		}
		return "/public/spaces/" + page.SpaceID + "/pages/" + page.ID, nil
	case parts[0] == "w" && len(parts) == 3 && parts[2] == "wiki":
		var spaceID string
		if err := q.Get(ctx, &spaceID, `SELECT sp.id FROM spaces sp JOIN workspaces w ON w.id = sp.workspace_id
			WHERE w.slug = ? AND sp.project_id IS NULL`, parts[1]); err != nil {
			return "", orNotFound(err)
		}
		return publicWikiAddress(ctx, q, spaceID)
	case parts[0] == "w" && len(parts) >= 5 && parts[2] == "p":
		return publicProjectAddress(ctx, q, parts[1], parts[3], parts[4:], query)
	}
	return "", nil
}

// publicProjectAddress is publicAddress for a screen of a project: its wiki, its
// release notes or its issues, each public by a switch of its own.
func publicProjectAddress(ctx context.Context, q *store.Q, slug, key string, screen []string, query string) (string, error) {
	var projectID string
	if err := q.Get(ctx, &projectID, `SELECT p.id FROM projects p JOIN workspaces w ON w.id = p.workspace_id
		WHERE w.slug = ? AND p.archived_at IS NULL AND (p.key = ? OR p.id IN
			(SELECT k.project_id FROM project_keys k WHERE k.workspace_id = w.id AND k.key = ?))
		ORDER BY CASE WHEN p.key = ? THEN 0 ELSE 1 END LIMIT 1`, slug, key, key, key); err != nil {
		return "", orNotFound(err)
	}
	switch screen[0] {
	case "wiki":
		var spaceID string
		if err := q.Get(ctx, &spaceID, `SELECT id FROM spaces WHERE project_id = ?`, projectID); err != nil {
			return "", orNotFound(err)
		}
		return publicWikiAddress(ctx, q, spaceID)
	case "releases":
		if _, err := publicReleaseNotesProject(ctx, q, projectID); err != nil {
			return "", err
		}
		list := "/public/" + projectID + "/releases"
		if len(screen) == 1 {
			return list, nil
		}
		var releaseID string
		if err := q.Get(ctx, &releaseID, `SELECT id FROM releases WHERE id = ? AND project_id = ? AND state = 'released'`, screen[1], projectID); err != nil {
			return "", orNotFound(err)
		}
		return list + "/" + releaseID, nil
	}
	if _, err := publicProject(ctx, q, projectID); err != nil {
		return "", err
	}
	values, err := url.ParseQuery(query)
	if err != nil {
		return "", nil
	}
	// The screen decides: an issue that visitors cannot read is left out.
	if ref := values.Get("issue"); ref != "" {
		if address, err := publicIssueAddress(ctx, q, projectID, ref); address != "" || err != nil {
			return address, err
		}
	}
	return "/public/" + projectID, nil
}

// publicIssueAddress is the address of an issue that visitors can read, by its ID,
// or by its key within a project. It is empty when there is none.
func publicIssueAddress(ctx context.Context, q *store.Q, projectID, ref string) (string, error) {
	if projectID == "" {
		if err := q.Get(ctx, &projectID, `SELECT project_id FROM issues WHERE id = ?`, ref); err != nil {
			return "", orNotFound(err)
		}
	}
	project, err := publicProject(ctx, q, projectID)
	if err != nil {
		return "", err
	}
	match, args := `i.id = ?`, []any{projectID, ref}
	if key, number, ok := splitKey(ref); ok {
		// A key names its project too, by the key of today or an earlier one.
		const named = `(SELECT n.id FROM projects n WHERE n.workspace_id = (SELECT workspace_id FROM projects WHERE id = ?)
			AND (n.key = ? OR n.id IN (SELECT k.project_id FROM project_keys k WHERE k.workspace_id = n.workspace_id AND k.key = ?)))`
		match = `i.id IN (SELECT id FROM issues WHERE number = ? AND project_id IN ` + named + `
			UNION SELECT issue_id FROM issue_keys WHERE number = ? AND project_id IN ` + named + `)`
		args = []any{projectID, number, projectID, key, key, number, projectID, key, key}
	}
	var number int64
	if err := q.Get(ctx, &number, `SELECT i.number FROM issues i `+publicWhere+` AND `+match, args...); store.NotFound(err) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	return "/public/" + projectID + "?issue=" + url.QueryEscape(project.Key+"-"+strconv.FormatInt(number, 10)), nil
}

// publicWikiAddress is the address of a wiki of which visitors can read anything.
func publicWikiAddress(ctx context.Context, q *store.Q, spaceID string) (string, error) {
	sp, err := publicSpace(ctx, q, spaceID, asIf{})
	if err != nil {
		return "", err
	}
	// Only where single pages are public does it take the pages to know of any.
	if !sp.Whole {
		tree, err := publicPageTree(ctx, q, sp)
		if err != nil || len(tree.Items) == 0 {
			return "", err
		}
	}
	return "/public/spaces/" + sp.ID, nil
}
