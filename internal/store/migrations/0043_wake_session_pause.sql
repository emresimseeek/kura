-- Pause a wake hook session after a wake until a call arrives on the same connection.
ALTER TABLE wake_sessions ADD COLUMN last_woken_at BIGINT;
