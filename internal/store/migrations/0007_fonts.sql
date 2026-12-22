-- The fonts of a person, for texts and for code. The service knows the names, as for themes.
ALTER TABLE users ADD COLUMN theme_font TEXT NOT NULL DEFAULT 'geist';
ALTER TABLE users ADD COLUMN theme_code_font TEXT NOT NULL DEFAULT 'geist-mono';
