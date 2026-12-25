-- Track hashes of the pull request title and body last written by Kura (KUR-192).

ALTER TABLE agent_pulls ADD COLUMN kura_title_hash TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_pulls ADD COLUMN kura_body_hash TEXT NOT NULL DEFAULT '';
