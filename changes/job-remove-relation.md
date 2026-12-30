### Fixed

- Active non-outside runner job keys are now offered `delete_task_relation` (as a change rather than a deletion, without granting the `delete` scope) and can remove relations set by their own agent or an agent below them in the same project team tree. Relations set by a person, a program outside the team, another agent outside or above the team, or an unknown creator remain refused with a message explaining who can remove them, and removing the last open blocker wakes waiting jobs immediately.
- Removing a relation now records its kind from each issue's perspective alongside the other issue ID in history (shown in MCP `list_task_activity` with the readable issue key when visible, and with the relation kind on the issue history screen in English and Turkish).
