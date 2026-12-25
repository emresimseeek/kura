-- Allow questions and plans to name the person who has to answer.
ALTER TABLE questions ADD COLUMN to_user TEXT REFERENCES users (id) ON DELETE SET NULL;
