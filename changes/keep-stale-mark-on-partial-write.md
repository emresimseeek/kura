### Fixed

- Keep issue lists, open issues, talks, projects, automations, notifications, pinned filters, and account data marked stale (and preserve their `dataUpdatedAt`) when a single live update, optimistic edit, rollback, or cancelled reload writes to or reverts part of the cached entry, so off-screen lists reload when opened instead of showing old data until the page is reloaded.
