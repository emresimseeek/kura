-- Track questions asked from a project talk via message_agent so answers return to that talk (KUR-190).
CREATE TABLE talk_waiters (
  id TEXT PRIMARY KEY,
  talk_id TEXT NOT NULL REFERENCES project_talks (id) ON DELETE CASCADE,
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  issue_id TEXT NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
  asker_agent_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  asked_agent_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  target_job_id TEXT REFERENCES agent_jobs (id) ON DELETE SET NULL DEFERRABLE INITIALLY DEFERRED,
  question_input_id TEXT REFERENCES agent_job_inputs (id) ON DELETE SET NULL DEFERRABLE INITIALLY DEFERRED,
  comment_id TEXT REFERENCES comments (id) ON DELETE SET NULL,
  state TEXT NOT NULL DEFAULT 'waiting' CHECK (state IN ('waiting', 'answered', 'no_answer')),
  reason TEXT NOT NULL DEFAULT '' CHECK (reason IN ('', 'paused', 'no_runner', 'runner_away', 'job_ended', 'timeout')),
  created_at BIGINT NOT NULL,
  closed_at BIGINT,
  deadline_at BIGINT NOT NULL,
  notice_sent_at BIGINT
);
CREATE UNIQUE INDEX talk_waiters_one_open ON talk_waiters (talk_id, issue_id, asked_agent_id) WHERE state = 'waiting';
CREATE INDEX talk_waiters_talk_open ON talk_waiters (talk_id, created_at, id) WHERE state = 'waiting';
CREATE INDEX talk_waiters_match ON talk_waiters (issue_id, asked_agent_id, asker_agent_id, created_at, id);
CREATE INDEX talk_waiters_deadline ON talk_waiters (deadline_at) WHERE state = 'waiting';
CREATE INDEX talk_waiters_target_job ON talk_waiters (target_job_id) WHERE state = 'waiting' AND target_job_id IS NOT NULL;
CREATE INDEX talk_waiters_unsent ON talk_waiters (talk_id, created_at, id) WHERE state = 'no_answer' AND notice_sent_at IS NULL;
