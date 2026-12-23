-- Reminders, templates for issues, and what people say about pages: that one is right, or
-- that another one took its place.

-- What a person wants to see again. It stands in the inbox from told_at on and has a new ID
-- then, because the inbox is ordered by it. Only the person reads it: it is no event, and no
-- key and no export gets it. The workspace follows from the issue or page, which can move.
CREATE TABLE reminders (
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  issue_id TEXT REFERENCES issues (id) ON DELETE CASCADE,
  page_id TEXT REFERENCES pages (id) ON DELETE CASCADE,
  note TEXT NOT NULL DEFAULT '',
  remind_at BIGINT NOT NULL,
  told_at BIGINT,
  read_at BIGINT,
  created_at BIGINT NOT NULL,
  CHECK ((issue_id IS NULL) <> (page_id IS NULL)),
  CHECK (read_at IS NULL OR told_at IS NOT NULL)
);
CREATE INDEX reminders_user ON reminders (user_id, id);
CREATE INDEX reminders_issue ON reminders (issue_id);
CREATE INDEX reminders_page ON reminders (page_id);
CREATE INDEX reminders_next ON reminders (remind_at) WHERE told_at IS NULL;
-- One to come for each person and issue or page.
CREATE UNIQUE INDEX reminders_one_issue ON reminders (user_id, issue_id) WHERE told_at IS NULL;
CREATE UNIQUE INDEX reminders_one_page ON reminders (user_id, page_id) WHERE told_at IS NULL;

CREATE TABLE issue_templates (
  id TEXT PRIMARY KEY,
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  name TEXT NOT NULL,
  -- name in the form in which names are compared.
  name_key TEXT NOT NULL,
  title TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  -- JSON, because nothing searches in it: the other fields of the issue, and the issues
  -- below it with theirs. What they point at can be gone.
  fields TEXT NOT NULL DEFAULT '{}',
  children TEXT NOT NULL DEFAULT '[]',
  is_default BOOLEAN NOT NULL DEFAULT FALSE,
  rank TEXT {bytewise} NOT NULL,
  created_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  created_at BIGINT NOT NULL,
  updated_at BIGINT NOT NULL,
  UNIQUE (project_id, name_key),
  -- Or every quick note would bring more issues along.
  CHECK (NOT is_default OR children = '[]')
);
CREATE UNIQUE INDEX issue_templates_default ON issue_templates (project_id) WHERE is_default;

-- Who read the page and calls it right, and which version that was. It has changed since
-- when revision is higher.
ALTER TABLE pages ADD COLUMN confirmed_at BIGINT;
ALTER TABLE pages ADD COLUMN confirmed_by TEXT REFERENCES users (id) ON DELETE SET NULL;
ALTER TABLE pages ADD COLUMN confirmed_revision BIGINT CHECK ((confirmed_revision IS NULL) = (confirmed_at IS NULL));
-- The page that people should read instead.
ALTER TABLE pages ADD COLUMN replaced_by TEXT REFERENCES pages (id) ON DELETE SET NULL CHECK (replaced_by <> id);
CREATE INDEX pages_replaced ON pages (replaced_by) WHERE replaced_by IS NOT NULL;
