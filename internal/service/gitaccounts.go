package service

import "context"

// Connecting accounts and repositories. A person needs manage on the workspace and a
// session to connect an account or to choose a repository, because the list names
// private ones. Changing a connection and ending it needs manage on the project.

// GitAppInput begins the creation of an app.
type GitAppInput struct {
	Organization string `json:"organization,omitempty" doc:"Its name at GitHub. Empty for the own account"`
}

// GitAppForm is the form that the browser posts to GitHub.
type GitAppForm struct {
	Action   string `json:"action" doc:"Where the form goes"`
	Manifest string `json:"manifest" doc:"The value of its only field, which has the same name"`
}

// GitTokenInput is the token of a person.
type GitTokenInput struct {
	Token string `json:"token"`
}

// ProjectRepoInput chooses a repository for a project.
type ProjectRepoInput struct {
	AccountID       string  `json:"account_id"`
	ExternalID      int64   `json:"external_id"`
	Branch          *string `json:"branch,omitempty"`
	FollowsReleases bool    `json:"follows_releases,omitempty"`
	ReleaseSource   string  `json:"release_source,omitempty" enum:"releases,tags" doc:"By what the repository has when absent"`
	TakePast        bool    `json:"take_past,omitempty" doc:"Also take over the releases from before"`
	OpenedStatusID  *string `json:"opened_status_id,omitempty"`
	MergedStatusID  *string `json:"merged_status_id,omitempty"`
}

// ProjectRepoChange changes a connection. An empty text takes a value away.
type ProjectRepoChange struct {
	Branch          *string `json:"branch,omitempty"`
	FollowsReleases *bool   `json:"follows_releases,omitempty"`
	ReleaseSource   *string `json:"release_source,omitempty" enum:"releases,tags"`
	TakePast        *bool   `json:"take_past,omitempty" doc:"Take over the releases from before again, also those that were deleted here"`
	OpenedStatusID  *string `json:"opened_status_id,omitempty"`
	MergedStatusID  *string `json:"merged_status_id,omitempty"`
}

// GitAccounts lists the accounts of a workspace.
func (s *Service) GitAccounts(ctx context.Context, a Actor, workspaceID string) ([]GitAccount, error) {
	return nil, errGitLater
}

// DeleteGitAccount deletes the secrets of an account at once. What was read stays.
func (s *Service) DeleteGitAccount(ctx context.Context, a Actor, id string) error { return errGitLater }

// StartGitApp prepares the form for a new app. cookie is a sealed state for the
// browser, as in StartOAuth. It has the ID of the account that will be, because the
// address for messages is part of the form.
func (s *Service) StartGitApp(ctx context.Context, a Actor, workspaceID string, in GitAppInput) (form GitAppForm, cookie string, err error) {
	return form, "", errGitLater
}

// FinishGitApp takes over the app that GitHub created and returns where the browser
// goes on, which is where repositories are chosen for it.
func (s *Service) FinishGitApp(ctx context.Context, a Actor, state, code, cookie string) (redirect string, err error) {
	return "", errGitLater
}

// GitAppInstalled is where somebody comes back to who chose repositories. It asks
// GitHub where the app is installed and trusts no number in the address.
func (s *Service) GitAppInstalled(ctx context.Context, a Actor, state string) (redirect string, err error) {
	return "", errGitLater
}

// AddGitToken tries a token and saves it.
func (s *Service) AddGitToken(ctx context.Context, a Actor, workspaceID string, in GitTokenInput) (GitAccount, error) {
	return GitAccount{}, errGitLater
}

// GitRepoChoices lists the repositories that an account can read.
func (s *Service) GitRepoChoices(ctx context.Context, a Actor, accountID string) ([]GitRepoChoice, error) {
	return nil, errGitLater
}

// PreviewProjectRepo tells what connecting would do. It writes nothing.
func (s *Service) PreviewProjectRepo(ctx context.Context, a Actor, projectID string, in ProjectRepoInput) (RepoPreview, error) {
	return RepoPreview{}, errGitLater
}

// ProjectRepos lists the repositories of a project.
func (s *Service) ProjectRepos(ctx context.Context, a Actor, projectID string) ([]ProjectRepo, error) {
	return nil, errGitLater
}

// ConnectProjectRepo connects a repository and has it read at once.
func (s *Service) ConnectProjectRepo(ctx context.Context, a Actor, projectID string, in ProjectRepoInput) (ProjectRepo, error) {
	return ProjectRepo{}, errGitLater
}

// UpdateProjectRepo changes a connection.
func (s *Service) UpdateProjectRepo(ctx context.Context, a Actor, id string, in ProjectRepoChange) (ProjectRepo, error) {
	return ProjectRepo{}, errGitLater
}

// DisconnectProjectRepo ends a connection. Releases, links and code lists stay.
func (s *Service) DisconnectProjectRepo(ctx context.Context, a Actor, id string) error {
	return errGitLater
}

// ReadProjectRepo has a repository read now.
func (s *Service) ReadProjectRepo(ctx context.Context, a Actor, id string) (ProjectRepo, error) {
	return ProjectRepo{}, errGitLater
}

// ReceiveGitMessage takes a message from GitHub. It checks the signature before it
// reads a byte of it, answers an unknown account in the same way as a wrong signature,
// notes that there is something to look at, and hands drafts to takeDraftMessage.
func (s *Service) ReceiveGitMessage(ctx context.Context, accountID, event, signature string, body []byte) error {
	return errGitLater
}

// gitAccountFailed is called by the reader when GitHub refused an account: err has the
// kind SignIn or NoAccess. It sets the state and tells those who manage the workspace
// once. gitAccountWorks is called after every round that worked and takes it back.
func (s *Service) gitAccountFailed(ctx context.Context, accountID string, err error) error {
	return nil
}

func (s *Service) gitAccountWorks(ctx context.Context, accountID string) error { return nil }

// WatchGitAccounts warns once, 14 days before a token ends.
func (s *Service) WatchGitAccounts(ctx context.Context) error { return nil }
