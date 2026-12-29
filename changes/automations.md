### When you update

- Migration `0090_automations.sql` only adds tables, so a change over with `deploy/changeover.sh` fails no request.

### Added

- **Automations.** A project can have rules that do what repeats: when a task is created, changed, commented, finished or overdue, when a pull request is merged or its checks turn red, when a release is out, or by a schedule, Kura sets fields, comments, creates or links tasks, tells people or starts an agent. Agents write and switch on rules by themselves (`list_automations`, `save_automation`), people do the same under **Automations** in the project settings. A rule acts with the rights of whoever changed it last, can be tried against the last 7 days first, names itself in the history, and is switched off by itself when it keeps failing or runs too often.
