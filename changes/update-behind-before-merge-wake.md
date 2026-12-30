### Changed

- Queue a `before_merge` update merge instead of waking the top agent when an approved pull request is behind the default branch (`agents_follow` not `never`), and wake the lead once the updated head has green checks. Held pull requests are skipped without checking GitHub; `up_to_date`, `follow`, `auto`, refused, exhausted, or stopped rows, `agents_follow = never`, failed comparisons, and unqueueable updates wake the lead directly. Jobless update holds cleared on the same head wake the lead once instead of stalling.
