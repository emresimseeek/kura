-- Record when a runner last checked its agent programs and track one-shot "Check again" requests.

ALTER TABLE runners ADD COLUMN programs_checked_at BIGINT;
ALTER TABLE runners ADD COLUMN check_request_id TEXT NOT NULL DEFAULT '';
ALTER TABLE runners ADD COLUMN check_requested_at BIGINT;
ALTER TABLE runners ADD COLUMN check_sent_seq BIGINT NOT NULL DEFAULT 0;
