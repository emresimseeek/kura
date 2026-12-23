-- Repositories at GitHub, what was read from them, and where it belongs in Kura.
-- A repository is only read. What the other side calls a thing is its external_id,
-- a number that stays when it is renamed.

-- How a workspace signs in: as an app that was made for it, or with the token of a person.
CREATE TABLE git_accounts (
  id TEXT PRIMARY KEY,
  workspace_id TEXT NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
  kind TEXT NOT NULL CHECK (kind IN ('app', 'token')),
  external_id BIGINT NOT NULL,
  name TEXT NOT NULL,
  app_id BIGINT,
  app_client_id TEXT,
  -- The name of the app in addresses.
  app_slug TEXT,
  -- Null until somebody has chosen repositories for the app.
  installation_id BIGINT,
  -- The key of the app or the token, and what messages are signed with. Both are
  -- encrypted. Without the second one no message is accepted.
  secret TEXT NOT NULL,
  message_secret TEXT,
  -- Whether the other side was told to send messages. It cannot reach every server.
  messages BOOLEAN NOT NULL DEFAULT FALSE,
  -- pending is an app that is not installed yet.
  state TEXT NOT NULL DEFAULT 'ok' CHECK (state IN ('pending', 'ok', 'expired', 'no_access', 'paused')),
  state_at BIGINT NOT NULL,
  expires_at BIGINT,
  -- When people were told that the token expires soon.
  warned_at BIGINT,
  last_message_at BIGINT,
  created_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  created_at BIGINT NOT NULL,
  CHECK ((kind = 'app') = (app_id IS NOT NULL)),
  CHECK (kind = 'app' OR message_secret IS NULL)
);
CREATE INDEX git_accounts_workspace ON git_accounts (workspace_id);
CREATE UNIQUE INDEX git_accounts_app ON git_accounts (workspace_id, external_id) WHERE kind = 'app';

CREATE TABLE git_repos (
  id TEXT PRIMARY KEY,
  workspace_id TEXT NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
  -- Null once the account was disconnected. The rest stays.
  account_id TEXT REFERENCES git_accounts (id) ON DELETE SET NULL,
  external_id BIGINT NOT NULL,
  -- With its owner, such as nova-works/rocket.
  name TEXT NOT NULL,
  private BOOLEAN NOT NULL DEFAULT TRUE,
  default_branch TEXT NOT NULL,
  -- The branch that is read. Null follows the default one.
  branch TEXT,
  -- The newest commit of the branch, as far as it was read, and its build.
  head TEXT,
  build_state TEXT CHECK (build_state IN ('running', 'passed', 'failed')),
  build_url TEXT,
  -- no_access is also a deleted one, because GitHub does not tell them apart.
  state TEXT NOT NULL DEFAULT 'ok' CHECK (state IN ('ok', 'no_access')),
  -- JSON, by what was asked for.
  etags TEXT NOT NULL DEFAULT '{}',
  -- Pull requests that changed before this are known.
  pulls_until BIGINT,
  read_at BIGINT,
  -- When the complete list of releases was read.
  listed_at BIGINT,
  next_read_at BIGINT NOT NULL,
  -- When somebody or a message last asked for a look.
  asked_at BIGINT,
  locked_until BIGINT,
  -- Failed rounds in a row, and since when.
  failures BIGINT NOT NULL DEFAULT 0,
  failing_since BIGINT,
  last_error TEXT NOT NULL DEFAULT '',
  last_message_at BIGINT,
  created_at BIGINT NOT NULL,
  UNIQUE (workspace_id, external_id)
);
CREATE INDEX git_repos_account ON git_repos (account_id);
CREATE INDEX git_repos_due ON git_repos (next_read_at);

-- Former names, in lower case. GitHub leads on from them until another repository gets
-- such a name.
CREATE TABLE git_repo_names (
  workspace_id TEXT NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
  name TEXT NOT NULL,
  repo_id TEXT NOT NULL REFERENCES git_repos (id) ON DELETE CASCADE,
  PRIMARY KEY (workspace_id, name)
);
CREATE INDEX git_repo_names_repo ON git_repo_names (repo_id);

CREATE TABLE project_repos (
  id TEXT PRIMARY KEY,
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  repo_id TEXT NOT NULL REFERENCES git_repos (id) ON DELETE CASCADE,
  -- False after disconnecting, because what was read stays.
  enabled BOOLEAN NOT NULL DEFAULT TRUE,
  -- Up to which changed_at its pull requests were known when it was disconnected. What
  -- others read of them later is not for this project.
  known_until BIGINT,
  -- Since when it is connected. What happened before moves no issue and tells nobody.
  enabled_at BIGINT NOT NULL,
  follows_releases BOOLEAN NOT NULL DEFAULT TRUE,
  release_source TEXT NOT NULL DEFAULT 'releases' CHECK (release_source IN ('releases', 'tags')),
  -- Where a pull request moves its issues. No foreign keys: one that points at
  -- nothing says that the status was deleted, which switches the movement off.
  opened_status_id TEXT,
  merged_status_id TEXT,
  -- How far the releases from before are taken over, of how many.
  past TEXT NOT NULL DEFAULT 'off' CHECK (past IN ('off', 'waiting', 'running', 'done')),
  past_done BIGINT NOT NULL DEFAULT 0,
  past_total BIGINT NOT NULL DEFAULT 0,
  created_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  created_at BIGINT NOT NULL,
  UNIQUE (project_id, repo_id)
);
CREATE INDEX project_repos_repo ON project_repos (repo_id);
CREATE UNIQUE INDEX project_repos_releases ON project_repos (project_id) WHERE enabled AND follows_releases;

CREATE TABLE git_releases (
  id TEXT PRIMARY KEY,
  project_repo_id TEXT NOT NULL REFERENCES project_repos (id) ON DELETE CASCADE,
  -- Null when it was deleted in Kura. The row keeps it from coming back.
  release_id TEXT REFERENCES releases (id) ON DELETE SET NULL,
  -- Null for a tag without a release.
  external_id BIGINT,
  tag TEXT NOT NULL,
  -- The commit of the tag, so that a moved tag is noticed.
  sha TEXT,
  title TEXT NOT NULL DEFAULT '',
  notes TEXT NOT NULL DEFAULT '',
  url TEXT NOT NULL,
  draft BOOLEAN NOT NULL DEFAULT FALSE,
  prerelease BOOLEAN NOT NULL DEFAULT FALSE,
  published_at BIGINT,
  -- When GitHub changed it, so that an older message never replaces something newer.
  changed_at BIGINT NOT NULL,
  -- Since when it is no longer there.
  gone_at BIGINT,
  build_state TEXT CHECK (build_state IN ('running', 'passed', 'failed')),
  build_url TEXT,
  -- What its code is counted from. Null for the first release.
  since_tag TEXT,
  -- waiting to be read, listed, cut at the limit, unrelated to the one before,
  -- or none, because it is too old.
  code TEXT NOT NULL DEFAULT 'waiting' CHECK (code IN ('waiting', 'listed', 'cut', 'unrelated', 'none')),
  created_at BIGINT NOT NULL,
  UNIQUE (project_repo_id, external_id)
);
CREATE UNIQUE INDEX git_releases_tag ON git_releases (project_repo_id, tag) WHERE external_id IS NULL;
CREATE INDEX git_releases_release ON git_releases (release_id);

-- A pull request, or a commit that came to the branch without one.
CREATE TABLE git_changes (
  id TEXT PRIMARY KEY,
  repo_id TEXT NOT NULL REFERENCES git_repos (id) ON DELETE CASCADE,
  number BIGINT,
  sha TEXT,
  title TEXT NOT NULL,
  url TEXT NOT NULL,
  author TEXT NOT NULL DEFAULT '',
  bot BOOLEAN NOT NULL DEFAULT FALSE,
  -- From somebody who may not write to the repository.
  outside BOOLEAN NOT NULL DEFAULT FALSE,
  -- Where the work is and where it goes. Empty for a commit.
  branch TEXT NOT NULL DEFAULT '',
  base TEXT NOT NULL DEFAULT '',
  -- The newest commit of a pull request, which its build is about.
  head TEXT,
  state TEXT NOT NULL CHECK (state IN ('open', 'draft', 'merged', 'closed')),
  build_state TEXT CHECK (build_state IN ('running', 'passed', 'failed')),
  build_url TEXT,
  -- For a commit when it was made.
  merged_at BIGINT,
  changed_at BIGINT NOT NULL,
  -- When it was opened, or for a commit when it was made.
  created_at BIGINT NOT NULL,
  UNIQUE (repo_id, number),
  UNIQUE (repo_id, sha),
  CHECK ((number IS NULL) <> (sha IS NULL)),
  CHECK (number IS NOT NULL OR state = 'merged')
);
CREATE INDEX git_changes_open ON git_changes (repo_id) WHERE state IN ('open', 'draft');

CREATE TABLE git_change_issues (
  change_id TEXT NOT NULL REFERENCES git_changes (id) ON DELETE CASCADE,
  issue_id TEXT NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
  found_in TEXT NOT NULL CHECK (found_in IN ('title', 'branch', 'text', 'address', 'hand')),
  -- False when the change only refers to the issue.
  moves BOOLEAN NOT NULL DEFAULT TRUE,
  -- The movement that was tried last, so that none is tried twice, and why it was refused.
  moved TEXT CHECK (moved IN ('opened', 'merged')),
  -- The movement that is still to come. One by a merge waits while another pull
  -- request for the issue is open.
  due TEXT CHECK (due IN ('opened', 'merged')),
  refused TEXT,
  -- Taken away by hand. The row keeps it from coming back.
  removed BOOLEAN NOT NULL DEFAULT FALSE,
  created_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  created_at BIGINT NOT NULL,
  PRIMARY KEY (change_id, issue_id)
);
CREATE INDEX git_change_issues_issue ON git_change_issues (issue_id);
CREATE INDEX git_change_issues_due ON git_change_issues (change_id) WHERE due IS NOT NULL;

-- What is in a release. Written once, when it comes out.
CREATE TABLE release_changes (
  release_id TEXT NOT NULL REFERENCES releases (id) ON DELETE CASCADE,
  change_id TEXT NOT NULL REFERENCES git_changes (id) ON DELETE CASCADE,
  PRIMARY KEY (release_id, change_id)
);
CREATE INDEX release_changes_change ON release_changes (change_id);

-- What is on the branch and in no final release yet. Each connection has its own, because
-- one can follow releases and another one tags.
CREATE TABLE unreleased_changes (
  project_repo_id TEXT NOT NULL REFERENCES project_repos (id) ON DELETE CASCADE,
  change_id TEXT NOT NULL REFERENCES git_changes (id) ON DELETE CASCADE,
  PRIMARY KEY (project_repo_id, change_id)
);
CREATE INDEX unreleased_changes_change ON unreleased_changes (change_id);

-- When a project came back from the archive, because pull requests from before that move
-- no issues.
CREATE INDEX events_restored ON events (project_id, created_at) WHERE kind = 'project.updated' AND field = 'archived_at' AND new_value IS NULL;

-- Who wrote the notes: somebody here, Kura from the finished issues, or GitHub.
-- What is there already counts as written by somebody, so nothing replaces it.
ALTER TABLE releases ADD COLUMN notes_from TEXT NOT NULL DEFAULT 'own' CHECK (notes_from IN ('own', 'draft', 'github'));

-- The pull request or commit behind an address. A pull request keeps its title and
-- state there. The
-- check waits for the end of a transaction, because a backup is loaded in the
-- order in which the tables were made.
ALTER TABLE issue_urls ADD COLUMN change_id TEXT REFERENCES git_changes (id) ON DELETE SET NULL DEFERRABLE INITIALLY DEFERRED;
CREATE UNIQUE INDEX issue_urls_change ON issue_urls (issue_id, change_id) WHERE change_id IS NOT NULL;
CREATE INDEX issue_urls_changes ON issue_urls (change_id) WHERE change_id IS NOT NULL;
