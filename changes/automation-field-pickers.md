### Changed

- In automation rules, trigger `From` and `To` fields now use field-specific pickers (options, people, issues, dates, numbers, and an explicit `Empty` choice instead of typing `none`), `Title`, `Description`, and `Links` explain that any change triggers the rule, and `Link issue` shows the issue title with a clear button.
- Extra stored conditions now display human-readable field names and resolved values (including custom fields, sprints, releases, people, and parent issues) and offer Undo after removal.
- Label pickers in `Set fields` now show `No change` (and `None` in `Create issue`) with matching removable label badges; condition match operators clearly distinguish `Is` and `Is not` for both sight and screen readers.
- Automation actions now label every control with its position, use `UserPicker` for `Set fields` assignee (with `No change` and `Unassigned`), filter disabled users from lists, mark agents without a runner, show a limit notice at 10 actions, hide disabled reorder/remove buttons on a single action, and move focus to newly added or reordered actions.
- Scheduled automations now use 24-hour hour and minute selectors with the actor's time zone name when known, and the repeat picker shows automation wording without `Stop repeating`.
