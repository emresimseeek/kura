### Fixed

- Keep issue lists, open issues, talks, projects, notifications, pinned filters, and account data marked stale (and preserve their `dataUpdatedAt`) when a single live update, optimistic edit, or rollback writes part of the cached entry, so off-screen lists reload when opened instead of showing old statuses until the page is reloaded.
