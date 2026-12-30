### Fixed

- Server messages for automations now say "automation" instead of "rule" in English (while Turkish keeps translating older stored runs).
- The automations list shows the key of parent issues referenced in triggers and conditions (keeping "unknown" for missing or inaccessible issues).
- Missing-field and missing-section messages keep `$` sequences such as `$$`, `$&`, and `$'` verbatim in custom field names and section headings.
