### When you update

- Migration `0105` is new. It only adds a table, so on PostgreSQL `deploy/changeover.sh` can change over while the old version keeps serving. No page becomes public by the update.

### Added

- Single wiki pages can be read without sign-in, with or without their sub-pages: **Public page** in the menu of a page, for those who manage the wiki, with a preview of what visitors get. The switch of a whole wiki stays as it is.
