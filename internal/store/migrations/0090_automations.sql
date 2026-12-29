-- Rules of a project: when something happens and a condition holds, Kura acts with the
-- rights of whoever wrote the rule. Only new tables, so the previous release keeps
-- running during a changeover.

CREATE TABLE automation_rules (
  id TEXT PRIMARY KEY,
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  name TEXT NOT NULL,
  enabled BOOLEAN NOT NULL DEFAULT FALSE,
  -- What starts it. It is in trigger_spec too, and stands here to be found fast.
  trigger_on TEXT NOT NULL,
  -- JSON: the details of the trigger, the query of an issue list, and the actions in order.
  trigger_spec TEXT NOT NULL,
  condition_spec TEXT NOT NULL DEFAULT '{}',
  actions_spec TEXT NOT NULL,
  -- Whether changes that another rule made start it as well.
  after_rules BOOLEAN NOT NULL DEFAULT FALSE,
  max_per_hour BIGINT NOT NULL,
  -- Whose rights it uses: the last one who changed what it does. key_id is the API key a
  -- person used for that. It has no foreign key on purpose: when the key is gone the rule
  -- must end, and not go on with all rights of the person.
  runs_as TEXT REFERENCES users (id) ON DELETE SET NULL,
  key_id TEXT,
  created_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  -- Why Kura switched it off. NULL when a person or an agent did, or it is on.
  off_reason TEXT,
  failures BIGINT NOT NULL DEFAULT 0,
  -- For triggers that follow the clock. scan_from is the first due date not looked at yet.
  next_run_at BIGINT,
  next_run_date TEXT,
  recurrence_day BIGINT NOT NULL DEFAULT 0,
  scan_from TEXT,
  last_run_at BIGINT,
  revision BIGINT NOT NULL DEFAULT 1,
  created_at BIGINT NOT NULL,
  updated_at BIGINT NOT NULL
);
CREATE INDEX automation_rules_project ON automation_rules (project_id, id);
CREATE INDEX automation_rules_due ON automation_rules (next_run_at) WHERE enabled AND next_run_at IS NOT NULL;

CREATE TABLE automation_runs (
  id TEXT PRIMARY KEY,
  rule_id TEXT NOT NULL REFERENCES automation_rules (id) ON DELETE CASCADE,
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  issue_id TEXT REFERENCES issues (id) ON DELETE CASCADE,
  -- JSON: what happened, who did it.
  cause TEXT NOT NULL,
  -- 1 for a change by a person or program, and one more for each rule in between.
  depth BIGINT NOT NULL DEFAULT 1,
  state TEXT NOT NULL CHECK (state IN ('queued', 'done', 'skipped', 'failed')),
  attempts BIGINT NOT NULL DEFAULT 0,
  run_at BIGINT NOT NULL,
  -- Why it was skipped or failed, and JSON with what each action did.
  reason TEXT NOT NULL DEFAULT '',
  steps TEXT NOT NULL DEFAULT '[]',
  created_at BIGINT NOT NULL,
  finished_at BIGINT
);
CREATE INDEX automation_runs_queued ON automation_runs (run_at, id) WHERE state = 'queued';
CREATE INDEX automation_runs_rule ON automation_runs (rule_id, id);
CREATE INDEX automation_runs_waiting ON automation_runs (rule_id, issue_id) WHERE state = 'queued';
CREATE INDEX automation_runs_done ON automation_runs (rule_id, finished_at) WHERE state = 'done';
CREATE INDEX automation_runs_issue ON automation_runs (issue_id);
CREATE INDEX automation_runs_project ON automation_runs (project_id);

-- The issues on which a run started an agent. What that agent changes counts as one deeper
-- than the run.
CREATE TABLE automation_starts (
  run_id TEXT NOT NULL REFERENCES automation_runs (id) ON DELETE CASCADE,
  rule_id TEXT NOT NULL REFERENCES automation_rules (id) ON DELETE CASCADE,
  issue_id TEXT NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
  depth BIGINT NOT NULL,
  -- Whether it counts for the most starts of a day. An agent that hears of finished work
  -- below its issue has a limit of its own.
  counted BOOLEAN NOT NULL,
  started_at BIGINT NOT NULL,
  PRIMARY KEY (run_id, issue_id)
);
CREATE INDEX automation_starts_rule ON automation_starts (rule_id, started_at) WHERE counted;
CREATE INDEX automation_starts_issue ON automation_starts (issue_id, started_at);

-- Which entries of the history a rule made. The name stays when the rule is gone.
CREATE TABLE automation_events (
  event_id TEXT PRIMARY KEY REFERENCES events (id) ON DELETE CASCADE,
  rule_id TEXT NOT NULL,
  rule_name TEXT NOT NULL
);
