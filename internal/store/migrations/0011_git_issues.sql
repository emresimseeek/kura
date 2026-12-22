-- Issues of a repository that a project takes over once and then follows, and what
-- the standard of a type asks for before an issue is done. Nothing is written back.

-- A repository gives its issues to one project, a project can have those of several.
ALTER TABLE project_repos ADD COLUMN follows_issues BOOLEAN NOT NULL DEFAULT FALSE;
-- Issues that were opened before this come only when they were chosen.
ALTER TABLE project_repos ADD COLUMN issues_from BIGINT;
-- JSON: which issues from before were chosen, and which labels may be made for them.
ALTER TABLE project_repos ADD COLUMN issues_choice TEXT NOT NULL DEFAULT '{}';
-- How far they are taken over, of how many.
ALTER TABLE project_repos ADD COLUMN issues_past TEXT NOT NULL DEFAULT 'off' CHECK (issues_past IN ('off', 'waiting', 'running', 'done'));
ALTER TABLE project_repos ADD COLUMN issues_done BIGINT NOT NULL DEFAULT 0;
ALTER TABLE project_repos ADD COLUMN issues_total BIGINT NOT NULL DEFAULT 0;
-- Issues and comments that changed before this are known.
ALTER TABLE project_repos ADD COLUMN issues_until BIGINT;
ALTER TABLE project_repos ADD COLUMN comments_until BIGINT;
-- When the complete list was read, which finds what is gone.
ALTER TABLE project_repos ADD COLUMN issues_listed_at BIGINT;
CREATE UNIQUE INDEX project_repos_issues ON project_repos (repo_id) WHERE enabled AND follows_issues;

-- Who may write to a repository, as GitHub said last. Only their texts arrive without
-- a look by a person.
CREATE TABLE git_people (
  repo_id TEXT NOT NULL REFERENCES git_repos (id) ON DELETE CASCADE,
  external_id BIGINT NOT NULL,
  login TEXT NOT NULL,
  writes BOOLEAN NOT NULL,
  checked_at BIGINT NOT NULL,
  PRIMARY KEY (repo_id, external_id)
);

-- An issue at GitHub. What strangers wrote stays in this table and the next one until a
-- person accepts it, so that no list, search, export, history or tool can show it.
CREATE TABLE git_issues (
  id TEXT PRIMARY KEY,
  project_repo_id TEXT NOT NULL REFERENCES project_repos (id) ON DELETE CASCADE,
  external_id BIGINT NOT NULL,
  number BIGINT NOT NULL,
  url TEXT NOT NULL,
  -- waiting for a person, or what became of it. coming is still to be taken over, or
  -- from a stranger while the box is full: then it has no text here.
  place TEXT NOT NULL CHECK (place IN ('coming', 'waiting', 'taken', 'declined', 'duplicate')),
  -- What it became here. Null for a taken one says that the issue was deleted here,
  -- and the row keeps it from coming back.
  issue_id TEXT REFERENCES issues (id) ON DELETE SET NULL,
  -- The issue here that already says the same.
  duplicate_of TEXT REFERENCES issues (id) ON DELETE SET NULL,
  -- False once somebody cut the issue here from the one at GitHub.
  follows BOOLEAN NOT NULL DEFAULT TRUE,
  -- As they are at GitHub now, whoever wrote them.
  title TEXT NOT NULL,
  body TEXT NOT NULL DEFAULT '',
  -- Raised when one of the two changes, and the one that the issue here has or that a
  -- person decided about. A higher one of a stranger waits, and one of anybody else is
  -- only offered, because somebody changed the text here.
  revision BIGINT NOT NULL DEFAULT 1,
  accepted_revision BIGINT,
  -- Whose title and text the issue here has. Once somebody changed them here they stay.
  title_from TEXT NOT NULL DEFAULT 'github' CHECK (title_from IN ('github', 'own')),
  text_from TEXT NOT NULL DEFAULT 'github' CHECK (text_from IN ('github', 'own')),
  -- The name at GitHub, and its number unless the account is gone.
  author TEXT NOT NULL DEFAULT '',
  author_external_id BIGINT,
  bot BOOLEAN NOT NULL DEFAULT FALSE,
  -- From somebody who may not write to the repository.
  outside BOOLEAN NOT NULL,
  -- A JSON list of names, as they were carried over last.
  labels TEXT NOT NULL DEFAULT '[]',
  milestone TEXT NOT NULL DEFAULT '',
  -- The name of its type, and a JSON list of the numbers of who is assigned. Like the
  -- milestone they count when it becomes an issue here.
  type_name TEXT NOT NULL DEFAULT '',
  assignees TEXT NOT NULL DEFAULT '[]',
  -- The number of the issue above it in the same repository, and whether that was
  -- carried over, which happens once.
  parent_number BIGINT,
  parent_used BOOLEAN NOT NULL DEFAULT FALSE,
  state TEXT NOT NULL CHECK (state IN ('open', 'closed')),
  -- completed, not_planned or duplicate, or empty.
  state_reason TEXT NOT NULL DEFAULT '',
  closed_at BIGINT,
  -- The state that was carried over last, so that nothing is tried twice, and why the
  -- rules of the project refused it.
  state_used TEXT CHECK (state_used IN ('open', 'closed')),
  refused TEXT,
  -- hidden is one that is not there and may be deleted or moved out of sight.
  gone TEXT CHECK (gone IN ('deleted', 'moved', 'hidden')),
  gone_at BIGINT,
  -- Something says that it may be gone, so the next round asks for it alone.
  look BOOLEAN NOT NULL DEFAULT FALSE,
  -- When all its comments were read. Null while they are still to come.
  comments_read_at BIGINT,
  -- There was no room for all its comments, so some are only at GitHub.
  comments_more BOOLEAN NOT NULL DEFAULT FALSE,
  decided_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  decided_at BIGINT,
  changed_at BIGINT NOT NULL,
  -- When it was opened at GitHub.
  created_at BIGINT NOT NULL,
  UNIQUE (project_repo_id, external_id),
  CHECK (place = 'taken' OR issue_id IS NULL),
  CHECK (place = 'duplicate' OR duplicate_of IS NULL)
);
CREATE INDEX git_issues_number ON git_issues (project_repo_id, number);
CREATE UNIQUE INDEX git_issues_issue ON git_issues (issue_id) WHERE issue_id IS NOT NULL;
CREATE INDEX git_issues_duplicate ON git_issues (duplicate_of) WHERE duplicate_of IS NOT NULL;
CREATE INDEX git_issues_waiting ON git_issues (project_repo_id, created_at) WHERE place = 'waiting';

CREATE TABLE git_comments (
  id TEXT PRIMARY KEY,
  git_issue_id TEXT NOT NULL REFERENCES git_issues (id) ON DELETE CASCADE,
  external_id BIGINT NOT NULL,
  url TEXT NOT NULL,
  place TEXT NOT NULL CHECK (place IN ('waiting', 'taken', 'declined')),
  -- As issue_id in git_issues.
  comment_id TEXT REFERENCES comments (id) ON DELETE SET NULL,
  -- The text that waits: a new comment, or a later version of one that was taken.
  -- Null when none does, because the text is in comments then.
  waiting_body TEXT,
  -- A hash of the text at GitHub, so that it is compared with itself and not with what
  -- stands here.
  digest TEXT NOT NULL DEFAULT '',
  -- Raised with every other text.
  revision BIGINT NOT NULL DEFAULT 1,
  author TEXT NOT NULL DEFAULT '',
  author_external_id BIGINT,
  bot BOOLEAN NOT NULL DEFAULT FALSE,
  outside BOOLEAN NOT NULL,
  decided_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  decided_at BIGINT,
  changed_at BIGINT NOT NULL,
  created_at BIGINT NOT NULL,
  UNIQUE (git_issue_id, external_id),
  CHECK (place = 'taken' OR comment_id IS NULL),
  CHECK (place <> 'waiting' OR waiting_body IS NOT NULL)
);
CREATE INDEX git_comments_comment ON git_comments (comment_id) WHERE comment_id IS NOT NULL;
CREATE INDEX git_comments_waiting ON git_comments (git_issue_id, created_at) WHERE waiting_body IS NOT NULL;

-- A JSON list of what an issue of the type needs before it is done: checked, boxes,
-- code, other.
ALTER TABLE issue_standards ADD COLUMN done_rules TEXT NOT NULL DEFAULT '[]';

-- The issue is a copy of one with words of somebody without write rights at GitHub. That
-- one itself is known by its row in git_issues.
ALTER TABLE issues ADD COLUMN outside BOOLEAN NOT NULL DEFAULT FALSE;

-- The type that an issue had where it was, when an API key moved it to another project:
-- its rules go on for keys. Null when a person moved it.
ALTER TABLE issue_keys ADD COLUMN type_id TEXT REFERENCES issue_types (id) ON DELETE SET NULL;

-- An API key said that code belongs to an issue. That shows it there, but proves nothing.
ALTER TABLE issue_urls ADD COLUMN by_key BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE git_change_issues ADD COLUMN by_key BOOLEAN NOT NULL DEFAULT FALSE;
UPDATE issue_urls SET by_key = TRUE WHERE created_by IN (SELECT id FROM users WHERE kind = 'agent');
UPDATE git_change_issues SET by_key = TRUE WHERE found_in IN ('address', 'hand') AND created_by IN (SELECT id FROM users WHERE kind = 'agent');

-- When the duplicate was finished together with this link, as in resolved_at of the
-- issue. It is no longer the same once the issue was opened again.
ALTER TABLE issue_links ADD COLUMN resolved_at BIGINT;

-- The date of a release: the day of published_at where the person lives who connected the
-- repository. Kept, so that it does not move with that person. The server fills it in for
-- rows from before, because a time zone needs its rules.
ALTER TABLE git_releases ADD COLUMN published_day TEXT;
