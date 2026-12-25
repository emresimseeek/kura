-- Whether to show the "Star on GitHub" link at the foot of the sidebar.
ALTER TABLE users ADD COLUMN show_github_star BOOLEAN NOT NULL DEFAULT TRUE;
