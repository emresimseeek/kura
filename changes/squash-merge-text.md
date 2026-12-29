### Fixed

- Squash merges made by Kura now send the pull request title with its number as `commit_title` and the cleaned pull request description as `commit_message` (removing checklists, images, links into the board, and trailer lines, cutting at whole UTF-8 characters within 4,000 characters, and explicitly sending `""` when nothing remains instead of omitting the field). A program's documented `Co-authored-by` line is appended once only when `agents_coauthor` is turned on for the project; `merge` and `rebase` keep sending no custom title or message.
