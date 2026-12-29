### Fixed

- An issue's `blocked` state (in lists, on the board, in `blocked` and `ready` filters, and over MCP) now follows the same rule as runner jobs from one shared SQL predicate: a blocker stops holding once all of its linked pull requests (excluding removed or mention-only links) are merged into their repositories' default branches, while blockers without a pull request or with only closed ones continue to block until done.
