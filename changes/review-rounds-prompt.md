### Changed

- Review job prompts now ask reviewers on a first round (or after a newer `ok` verdict) to name every finding at once, check other paths into each fault, and note what was not checked. When the newest verdict is `changes`, later-round prompts instead point to `list_task_comments` and that verdict's `head_sha` (without copying findings into the prompt), ask to check only the repairs and what they changed, and treat unrelated issues as blocking only for data loss, access errors, or missed "done when" requirements.
