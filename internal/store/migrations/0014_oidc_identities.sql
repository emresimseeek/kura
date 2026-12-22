-- Accounts at the OpenID Connect server that is set up for this installation. The
-- issuer is the address of that server: with another one no link counts any more.
CREATE TABLE oidc_identities (
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL UNIQUE REFERENCES users (id) ON DELETE CASCADE,
  issuer TEXT NOT NULL,
  subject TEXT NOT NULL,
  email TEXT,
  created_at BIGINT NOT NULL,
  UNIQUE (issuer, subject)
);
