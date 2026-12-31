### Added

- Projects can opt in to public release notes (`public_release_notes`, off by default, changeable only by a signed-in person who manages the project). Released versions are served without sign-in as JSON and plain Markdown with `Cache-Control: no-store`, `X-Robots-Tag: noindex`, neutral link cards, per-address rate limiting, and visitor filtering that replaces links, images, short links, reference links, HTML tags, and bare references to non-public issues, pages, or files with a sign-in notice.
