-- Decline metadata for reports and once-each delivery tracking for sender notices.
-- Open question state remains derived live from questions.
ALTER TABLE reports ADD COLUMN decline_kind TEXT CHECK (decline_kind IS NULL OR decline_kind IN ('declined', 'exists'));
ALTER TABLE reports ADD COLUMN decline_reason TEXT;
ALTER TABLE reports ADD COLUMN declined_at BIGINT;
ALTER TABLE reports ADD COLUMN declined_by TEXT REFERENCES users (id) ON DELETE SET NULL;

CREATE TABLE report_notices (
  id TEXT NOT NULL,
  report_id TEXT NOT NULL REFERENCES reports (id) ON DELETE CASCADE,
  kind TEXT NOT NULL,
  ref_key TEXT NOT NULL DEFAULT '',
  created_at BIGINT NOT NULL,
  PRIMARY KEY (report_id, kind, ref_key)
);
