-- Summary table and indexes for the Conversations screen and cursor-paginated queries.
CREATE TABLE agent_conversations (
  issue_id TEXT NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
  agent_a TEXT NOT NULL,
  agent_b TEXT NOT NULL,
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  last_comment_id TEXT NOT NULL,
  last_from_id TEXT,
  last_to_id TEXT,
  last_at BIGINT NOT NULL,
  waits_since BIGINT,
  PRIMARY KEY (issue_id, agent_a, agent_b)
);

-- Backfill existing agent-to-agent conversations from comments.
INSERT INTO agent_conversations (
  issue_id, agent_a, agent_b, project_id, last_comment_id, last_from_id, last_to_id, last_at, waits_since
)
SELECT
  pairs.issue_id,
  pairs.agent_a,
  pairs.agent_b,
  i.project_id,
  lc.id,
  lc.author_id,
  lc.to_agent_id,
  lc.created_at,
  (
    SELECT MIN(w.created_at)
    FROM comments w
    WHERE w.issue_id = pairs.issue_id
      AND w.agent_message = TRUE
      AND w.message_waits = TRUE
      AND (CASE WHEN COALESCE(w.author_id, '') <= COALESCE(w.to_agent_id, '') THEN COALESCE(w.author_id, '') ELSE COALESCE(w.to_agent_id, '') END) = pairs.agent_a
      AND (CASE WHEN COALESCE(w.author_id, '') <= COALESCE(w.to_agent_id, '') THEN COALESCE(w.to_agent_id, '') ELSE COALESCE(w.author_id, '') END) = pairs.agent_b
      AND NOT EXISTS (
        SELECT 1 FROM comments r
        WHERE r.issue_id = w.issue_id
          AND r.agent_message = TRUE
          AND COALESCE(r.author_id, '') = COALESCE(w.to_agent_id, '')
          AND COALESCE(r.to_agent_id, '') = COALESCE(w.author_id, '')
          AND (r.created_at > w.created_at OR (r.created_at = w.created_at AND r.id > w.id))
      )
  )
FROM (
  SELECT DISTINCT
    c.issue_id,
    CASE WHEN COALESCE(c.author_id, '') <= COALESCE(c.to_agent_id, '') THEN COALESCE(c.author_id, '') ELSE COALESCE(c.to_agent_id, '') END AS agent_a,
    CASE WHEN COALESCE(c.author_id, '') <= COALESCE(c.to_agent_id, '') THEN COALESCE(c.to_agent_id, '') ELSE COALESCE(c.author_id, '') END AS agent_b
  FROM comments c
  WHERE c.agent_message = TRUE AND c.issue_id IS NOT NULL
) pairs
JOIN issues i ON i.id = pairs.issue_id
JOIN comments lc ON lc.id = (
  SELECT l.id FROM comments l
  WHERE l.issue_id = pairs.issue_id
    AND l.agent_message = TRUE
    AND (CASE WHEN COALESCE(l.author_id, '') <= COALESCE(l.to_agent_id, '') THEN COALESCE(l.author_id, '') ELSE COALESCE(l.to_agent_id, '') END) = pairs.agent_a
    AND (CASE WHEN COALESCE(l.author_id, '') <= COALESCE(l.to_agent_id, '') THEN COALESCE(l.to_agent_id, '') ELSE COALESCE(l.author_id, '') END) = pairs.agent_b
  ORDER BY l.created_at DESC, l.id DESC
  LIMIT 1
);

CREATE INDEX agent_conversations_waiting_a ON agent_conversations (agent_a, waits_since, issue_id, agent_b) WHERE waits_since IS NOT NULL;
CREATE INDEX agent_conversations_waiting_b ON agent_conversations (agent_b, waits_since, issue_id, agent_a) WHERE waits_since IS NOT NULL;
CREATE INDEX agent_conversations_finished_a ON agent_conversations (agent_a, last_at DESC, last_comment_id DESC) WHERE waits_since IS NULL;
CREATE INDEX agent_conversations_finished_b ON agent_conversations (agent_b, last_at DESC, last_comment_id DESC) WHERE waits_since IS NULL;
CREATE INDEX agent_conversations_project_finished ON agent_conversations (project_id, last_at DESC, last_comment_id DESC) WHERE waits_since IS NULL;
CREATE INDEX agent_conversations_project_waiting ON agent_conversations (project_id, waits_since, issue_id, agent_a, agent_b) WHERE waits_since IS NOT NULL;

CREATE INDEX questions_open_state ON questions (created_at, id) WHERE state = 'open';
CREATE INDEX questions_asked_by_closed ON questions (asked_by, closed_at DESC, id DESC) WHERE state <> 'open' AND asked_by IS NOT NULL;
CREATE INDEX questions_to_user_closed ON questions (to_user, closed_at DESC, id DESC) WHERE state <> 'open' AND to_user IS NOT NULL;
CREATE INDEX questions_answered_by_closed ON questions (answered_by, closed_at DESC, id DESC) WHERE state <> 'open' AND answered_by IS NOT NULL AND issue_id IS NOT NULL;
CREATE INDEX questions_closed_time ON questions (closed_at DESC, id DESC) WHERE state <> 'open';

CREATE INDEX issues_reporter ON issues (reporter_id) WHERE reporter_id IS NOT NULL;
CREATE INDEX users_owner ON users (owner_id) WHERE owner_id IS NOT NULL;
CREATE INDEX comments_agent_msg_issue_time ON comments (issue_id, created_at DESC, id DESC) WHERE agent_message;
