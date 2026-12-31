### Fixed

- After an update from a version that did not load PostgreSQL dumps during backup checks, wait for the next nightly check (up to 36 hours after server start or after that check) before warning administrators about the old check, and show it as waiting instead of red under Settings, Administration, System.
