-- How Kura looks for a person, on every device.

-- Null until the person chose one. The app then takes over what the browser kept before.
ALTER TABLE users ADD COLUMN theme_mode TEXT CHECK (theme_mode IN ('system', 'light', 'dark'));
-- The service knows the names, so that a new theme needs no migration.
ALTER TABLE users ADD COLUMN theme_ground TEXT NOT NULL DEFAULT 'kura';
ALTER TABLE users ADD COLUMN theme_accent TEXT NOT NULL DEFAULT 'none';
