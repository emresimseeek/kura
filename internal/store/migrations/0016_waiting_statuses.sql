-- When a status last stopped waiting for a person. Each look for silent agents asks this
-- for every issue, so it must not read the whole history.
CREATE INDEX events_waiting ON events (project_id, created_at) WHERE field = 'waits_for_person';
