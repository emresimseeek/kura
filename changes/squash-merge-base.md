### Added

- Use the recorded final head of a squash-merged pull request as `--merge-base` when merging the default branch into a branch that carries that complete head hits a conflict, keeping clean merges, merge parents, and checks unchanged (including for `retarget`, never for partially carried pull requests, branches carrying newer target commits not in that head, multiple natural merge bases, merge commits, rebases, or Git older than 2.40).
