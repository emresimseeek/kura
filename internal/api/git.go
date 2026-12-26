package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/service"
)

const (
	// gitPath is below which GitHub calls. A firewall may let through only this, so it
	// has to stay as it is.
	gitPath   = prefix + "/git/github/"
	gitCookie = "kura_git"
	// gitMessages is how many messages are taken at once, and gitWait how long the next
	// one waits for its turn.
	gitMessages = 4
	gitWait     = 5 * time.Second
	// gitBody is how long a message may take to arrive.
	gitBody = 20 * time.Second
	// gitAfter bounds what is done once a message is answered.
	gitAfter = time.Minute
)

// isGitMessage tells whether a path is where messages of GitHub arrive. They have
// neither a session nor a key, but a signature.
func isGitMessage(path string) bool {
	rest, ok := strings.CutPrefix(path, gitPath)
	return ok && strings.HasSuffix(rest, "/events")
}

func registerGit(r *router) {
	route(r, "GET", "/workspaces/{id}/git-accounts", "List GitHub accounts", func(ctx context.Context, a service.Actor, in *IDPath) ([]service.GitAccount, error) {
		return r.s.GitAccounts(ctx, a, in.ID)
	})
	route(r, "POST", "/workspaces/{id}/git-accounts/app", "Prepare a GitHub app", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.GitAppInput
	}) (service.GitAppForm, error) {
		form, cookie, err := r.s.StartGitApp(ctx, a, in.ID, in.Body)
		if x := exchangeOf(ctx); err == nil && x.w != nil {
			r.setGitCookie(x.w, cookie, 3600)
		}
		return form, err
	})
	route(r, "GET", "/workspaces/{id}/git-accounts/token", "Find the form for a GitHub token", func(ctx context.Context, a service.Actor, in *IDPath) (service.GitTokenForm, error) {
		return r.s.GitTokenForm(ctx, a, in.ID)
	})
	route(r, "POST", "/workspaces/{id}/git-accounts/token", "Add a GitHub token", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.GitTokenInput
	}) (service.GitAccount, error) {
		return r.s.AddGitToken(ctx, a, in.ID, in.Body)
	})
	action(r, "DELETE", "/git-accounts/{id}", "Disconnect a GitHub account", func(ctx context.Context, a service.Actor, in *IDPath) error {
		return r.s.DeleteGitAccount(ctx, a, in.ID)
	})
	route(r, "GET", "/git-accounts/{id}/repos", "List repositories of a GitHub account", func(ctx context.Context, a service.Actor, in *IDPath) ([]service.GitRepoChoice, error) {
		return r.s.GitRepoChoices(ctx, a, in.ID)
	})

	type chosen struct {
		IDPath
		Body service.ProjectRepoInput
	}
	route(r, "POST", "/projects/{id}/repos/preview", "Preview a repository", func(ctx context.Context, a service.Actor, in *chosen) (service.RepoPreview, error) {
		return r.s.PreviewProjectRepo(ctx, a, in.ID, in.Body)
	})
	route(r, "GET", "/projects/{id}/repos", "List repositories of a project", func(ctx context.Context, a service.Actor, in *IDPath) ([]service.ProjectRepo, error) {
		return r.s.ProjectRepos(ctx, a, in.ID)
	})
	route(r, "GET", "/projects/{id}/repo-addresses", "List repository addresses of a project", func(ctx context.Context, a service.Actor, in *IDPath) ([]service.ProjectRepoAddress, error) {
		return r.s.ListProjectRepoAddresses(ctx, a, in.ID)
	})
	route(r, "POST", "/projects/{id}/repo-addresses", "Add a repository address to a project", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.ProjectRepoAddressInput
	}) (service.ProjectRepoAddress, error) {
		return r.s.AddProjectRepoAddress(ctx, a, in.ID, in.Body)
	})
	action(r, "DELETE", "/projects/{id}/repo-addresses/{address_id}", "Delete a repository address from a project", func(ctx context.Context, a service.Actor, in *struct {
		ID        string `path:"id"`
		AddressID string `path:"address_id"`
	}) error {
		return r.s.DeleteProjectRepoAddress(ctx, a, in.ID, in.AddressID)
	})
	route(r, "POST", "/projects/{id}/repos", "Connect a repository", func(ctx context.Context, a service.Actor, in *chosen) (service.ProjectRepo, error) {
		return r.s.ConnectProjectRepo(ctx, a, in.ID, in.Body)
	})
	route(r, "PATCH", "/project-repos/{id}", "Update a connected repository", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.ProjectRepoChange
	}) (service.ProjectRepo, error) {
		return r.s.UpdateProjectRepo(ctx, a, in.ID, in.Body)
	})
	action(r, "DELETE", "/project-repos/{id}", "Disconnect a repository", func(ctx context.Context, a service.Actor, in *IDPath) error {
		return r.s.DisconnectProjectRepo(ctx, a, in.ID)
	})
	route(r, "POST", "/project-repos/{id}/read", "Read a repository now", func(ctx context.Context, a service.Actor, in *IDPath) (service.ProjectRepo, error) {
		return r.s.ReadProjectRepo(ctx, a, in.ID)
	})

	type issues struct {
		IDPath
		Body service.GitIssueChoice
	}
	route(r, "POST", "/project-repos/{id}/issues/preview", "Preview the issues of a repository", func(ctx context.Context, a service.Actor, in *issues) (service.GitIssuePreview, error) {
		return r.s.PreviewGitIssues(ctx, a, in.ID, in.Body)
	})
	route(r, "POST", "/project-repos/{id}/issues", "Take over the issues of a repository", func(ctx context.Context, a service.Actor, in *issues) (service.ProjectRepo, error) {
		return r.s.TakeGitIssues(ctx, a, in.ID, in.Body)
	})

	route(r, "GET", "/projects/{id}/github-issues", "List GitHub issues that wait for a look", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		State  string `query:"state" enum:"waiting,declined" default:"waiting"`
		Limit  int    `query:"limit" minimum:"1" maximum:"100" default:"50"`
		Offset int    `query:"offset" minimum:"0"`
	}) (service.GitBox, error) {
		return r.s.GitHubBox(ctx, a, in.ID, in.State, in.Limit, in.Offset)
	})
	route(r, "POST", "/github-issues/{id}/accept", "Accept a GitHub issue", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.GitAcceptInput
	}) (service.IssueDetail, error) {
		return r.s.AcceptGitIssue(ctx, a, in.ID, in.Body)
	})
	action(r, "POST", "/github-issues/{id}/decline", "Decline a GitHub issue", func(ctx context.Context, a service.Actor, in *IDPath) error {
		return r.s.DeclineGitIssue(ctx, a, in.ID)
	})
	action(r, "POST", "/github-issues/{id}/duplicate", "Mark a GitHub issue as a duplicate", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.GitDuplicateInput
	}) error {
		return r.s.DuplicateGitIssue(ctx, a, in.ID, in.Body)
	})
	action(r, "POST", "/github-comments/{id}/accept", "Accept a GitHub comment", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body struct {
			Revision int64 `json:"revision"`
		}
	}) error {
		return r.s.AcceptGitComment(ctx, a, in.ID, in.Body.Revision)
	})
	action(r, "POST", "/github-comments/{id}/decline", "Decline a GitHub comment", func(ctx context.Context, a service.Actor, in *IDPath) error {
		return r.s.DeclineGitComment(ctx, a, in.ID)
	})
	route(r, "GET", "/issues/{issue}/github", "Get what GitHub has for an issue", func(ctx context.Context, a service.Actor, in *IssuePath) (service.GitHubText, error) {
		return r.s.IssueGitHubText(ctx, a, in.Issue)
	})
	route(r, "POST", "/issues/{issue}/github/text", "Use the text of GitHub", func(ctx context.Context, a service.Actor, in *struct {
		IssuePath
		Body service.GitHubTextInput
	}) (service.IssueDetail, error) {
		return r.s.UseGitHubText(ctx, a, in.Issue, in.Body)
	})
	action(r, "DELETE", "/issues/{issue}/github", "Stop following a GitHub issue", func(ctx context.Context, a service.Actor, in *IssuePath) error {
		return r.s.UnfollowGitHub(ctx, a, in.Issue)
	})

	route(r, "GET", "/projects/{id}/code", "Get the code since the last release", func(ctx context.Context, a service.Actor, in *IDPath) (service.Code, error) {
		return r.s.ProjectCode(ctx, a, in.ID)
	})
	route(r, "GET", "/releases/{id}/code", "Get the code of a release", func(ctx context.Context, a service.Actor, in *IDPath) (service.Code, error) {
		return r.s.ReleaseCode(ctx, a, in.ID)
	})
	type link struct {
		IDPath
		Issue string `path:"issue" doc:"An ID or a key"`
	}
	route(r, "POST", "/changes/{id}/issues/{issue}", "Link code to an issue", func(ctx context.Context, a service.Actor, in *link) (service.CodeChange, error) {
		return r.s.LinkChange(ctx, a, in.ID, in.Issue)
	})
	action(r, "DELETE", "/changes/{id}/issues/{issue}", "Remove code from an issue", func(ctx context.Context, a service.Actor, in *link) error {
		return r.s.UnlinkChange(ctx, a, in.ID, in.Issue)
	})

	raw(r, "GET", "/git/github/created", "Return from creating a GitHub app", r.gitCreated)
	raw(r, "GET", "/git/github/installed", "Return from choosing repositories", r.gitInstalled)
	r.receiveGit()
}

func (r *router) setGitCookie(w http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: gitCookie, Value: value, Path: strings.TrimSuffix(gitPath, "/"), HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Secure: strings.HasPrefix(r.s.Cfg.BaseURL, "https://"), MaxAge: maxAge})
}

// gitCreated always redirects, because the browser shows its answer as a page.
func (r *router) gitCreated(w http.ResponseWriter, req *http.Request, a service.Actor) error {
	var state string
	if c, err := req.Cookie(gitCookie); err == nil {
		state = c.Value
	}
	r.setGitCookie(w, "", -1)
	query := req.URL.Query()
	target, err := r.s.FinishGitApp(req.Context(), a, query.Get("state"), query.Get("code"), state)
	r.backFromGit(w, req, target, err)
	return nil
}

func (r *router) gitInstalled(w http.ResponseWriter, req *http.Request, a service.Actor) error {
	query := req.URL.Query()
	// A number that cannot be read is about no account.
	installation, _ := strconv.ParseInt(query.Get("installation_id"), 10, 64)
	target, err := r.s.GitAppInstalled(req.Context(), a, query.Get("state"), installation)
	r.backFromGit(w, req, target, err)
	return nil
}

func (r *router) backFromGit(w http.ResponseWriter, req *http.Request, target string, err error) {
	if err != nil {
		mark := "?"
		if strings.Contains(target, "?") {
			mark = "&"
		}
		target += mark + "error=" + url.QueryEscape(r.failure(err).(*Problem).Code)
	}
	http.Redirect(w, req, target, http.StatusFound)
}

var errGitBusy = &service.Error{Status: http.StatusServiceUnavailable, Code: "busy", Message: "Too many messages at once"}

// receiveGit takes the messages of GitHub. A lost one does no harm, because the next
// look finds the same, so everything unusual is simply refused.
func (r *router) receiveGit() {
	turns := make(chan struct{}, gitMessages)
	raw(r, "POST", "/git/github/{account}/events", "Receive a message from GitHub", func(w http.ResponseWriter, req *http.Request, _ service.Actor) error {
		ip := exchangeOf(req.Context()).ip
		if err := r.s.MayReceiveGit(ip); err != nil {
			return err
		}
		if req.ContentLength > github.MaxMessage {
			return errGitTooLarge
		}
		wait := time.NewTimer(gitWait)
		defer wait.Stop()
		select {
		case turns <- struct{}{}:
			defer func() { <-turns }()
		case <-wait.C:
			return errGitBusy
		case <-req.Context().Done():
			return req.Context().Err()
		}
		answer := http.NewResponseController(w)
		_ = answer.SetReadDeadline(time.Now().Add(gitBody))
		body, err := io.ReadAll(req.Body)
		if err != nil {
			// It held a turn all the same, and nobody knows from whom it was.
			r.s.GitMessageBroke(ip)
		}
		if _, large := errors.AsType[*http.MaxBytesError](err); large {
			return errGitTooLarge
		}
		if err != nil {
			return &service.Error{Status: http.StatusBadRequest, Code: "invalid", Message: "The message did not arrive"}
		}
		after, err := r.s.ReceiveGitMessage(req.Context(), ip, req.PathValue("account"), req.Header.Get(github.EventHeader), req.Header.Get(github.SignatureHeader), body)
		if err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		if after == nil {
			return nil
		}
		// GitHub has its answer, and what is left to do asks GitHub itself.
		_ = answer.Flush()
		ctx, cancel := context.WithTimeout(context.WithoutCancel(req.Context()), gitAfter)
		defer cancel()
		if err := after(ctx); err != nil {
			r.s.Log.Warn("work after a message from GitHub failed", "err", err)
		}
		return nil
	})
}

var errGitTooLarge = &service.Error{Status: http.StatusRequestEntityTooLarge, Code: "too_large", Message: "The message is too large"}
