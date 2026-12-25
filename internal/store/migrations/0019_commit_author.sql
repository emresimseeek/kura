-- GitHub App bot user ID for commit attribution and project co-author switch (KUR-153).
ALTER TABLE git_accounts ADD COLUMN bot_user_id BIGINT;
ALTER TABLE projects ADD COLUMN agents_coauthor BOOLEAN NOT NULL DEFAULT FALSE;
