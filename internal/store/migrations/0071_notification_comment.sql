-- Record the comment ID on comment, mention-in-comment, and agent message notifications.
-- No foreign key so deleted comments keep their ID and show their deleted state in the inbox.
-- Add-only so previous releases keep running against this schema during changeover.
ALTER TABLE notifications ADD COLUMN comment_id TEXT;
