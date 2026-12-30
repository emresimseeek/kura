### Fixed

- Avoid opening a pull request or failing a job when no changes were made and the branch has no commits ahead of its base (including when stacked on an open blocker pull request), and include GitHub `errors[]` reasons in refusal messages with tokens and URLs redacted.
