# Security

## Reporting a vulnerability

Please do not open a public issue. Use "Report a vulnerability" on the
repository's Security tab, which opens a private report to the maintainers.

Include the version, the database (SQLite or PostgreSQL), the steps to
reproduce and what an attacker gains. Use made-up data and remove tokens, keys
and passwords.

## Supported versions

Fixes go into the latest release. Update before reporting if you can.

## Running Kura safely

- Serve it over HTTPS, and set `KURA_BASE_URL` to that address.
- Set `KURA_TRUST_PROXY=true` only if every request comes through a reverse
  proxy that sets or appends to `X-Forwarded-For`.
- Create the first account right after starting. It becomes the administrator.
- Give API keys only the scopes and projects they need.
- Protect the data folder and backups. Both hold your content, and backups are
  not encrypted, so a bucket for them must be private. The data folder
  also holds `secret.key`, which encrypts two-factor and webhook secrets;
  backups do not include it, so keep it separately.
- After restoring a backup, revoke again the API keys and invitations that were
  revoked since it was made. The backup brings them back.
- Check the signature of every webhook, and rotate the secret if it may have
  leaked.
- Treat calendar feed addresses as secrets: anyone who has one can read it.
- Whoever may create projects learns from the answer "taken" that a project key
  is in use, also by a private project. Its name and content stay hidden.
- With open registration, the answer to a sign-up tells whether an address has an
  account. The attempts are limited; close registration if that matters to you.
- A mail about wrong two-factor codes means that somebody knows your password.
  Choose a new one.
- Before making a project public, read
  [what that reveals](docs/install.md#public-projects).
- Treat issue and page text as untrusted input to any agent that reads it. See
  [docs/agents.md](docs/agents.md).
- Release archives include `SHA256SUMS.sig`, an Ed25519 signature over the
  release version and `SHA256SUMS` created by the release workflow with
  `UPDATE_SIGNING_KEY` in the `release` GitHub environment. `kura update`
  verifies the signature, SHA-256 checksum, extracted binary and `version`
  output before replacing the executable, and builds without a compiled-in
  public key refuse to update. The signature protects against exchanged release
  files and a bad download or mirror, not against someone who controls the
  GitHub repository, its workflow or that secret.
