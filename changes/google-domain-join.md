### Added

- People with a verified Google Workspace account in an administrator-approved domain can sign in and get an account without an invitation and without a workspace, checked strictly against the verified ID token's `hd` claim and `email_verified` flag (never by email suffix or request parameter). Existing accounts are never linked by email.
- Documentation now explains how teams using SAML or LDAP connect to Kura through Keycloak or Authentik speaking OpenID Connect.
