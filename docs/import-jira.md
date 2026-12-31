# Move a Jira project to Kura

One Jira project becomes one new **private** Kura project. Issue numbers stay: `OPS-12` stays
`OPS-12`. It works with Jira Cloud and with a self-hosted Jira (Data Center or Server). Kura only
reads from Jira, and an import sends no notifications and starts no agents, webhooks or
automations.

Start with a check: it reads the whole project, says what would come, and writes nothing into your
projects.

## Before you start

**Who can do it.** Somebody who can create projects in the workspace: an owner, an admin, or a
member who is not limited to some projects.

**A token of its own.** Make one only for the move, with an end date that is soon.

- Jira Cloud: an [API token](https://support.atlassian.com/atlassian-account/docs/manage-api-tokens-for-your-atlassian-account/)
  and the email address of its account. For a token with scopes, give the address as
  `https://api.atlassian.com/ex/jira/<cloud id>`.
- Self-hosted: a [personal access token](https://confluence.atlassian.com/enterprise/using-personal-access-tokens-1026032365.html).
  Kura takes no password.

Kura sees what the account of the token sees. Use an account that can see all of the project.

**The address.** Kura connects to public `https` addresses. For a Jira on a private network, or one
on plain `http`, whoever runs Kura lists its exact host and port and restarts:

```bash
KURA_IMPORT_PRIVATE_HOSTS=jira.example.internal:443,10.0.4.7:8080
```

There are no wildcards and no networks. Addresses of cloud metadata stay refused. Kura follows no
redirect, so enter the final address. A certificate of your own company has to be trusted by the
system that Kura runs on. See [configuration](configuration.md).

## Move a project

1. Open the settings of the workspace, **Import and export**, then **Import from Jira**.
2. Choose the kind of Jira, enter the address, the email address (Cloud) and the token.
3. Choose a project and **Run check**.
4. Read what the check found: the counts, what is left out, and what would be refused. Change what
   you want: the key, the level of each issue type, the category of each status, the priorities, the
   fields for story points and start date, and whether the change history is saved. **Save mapping**
   keeps it.
5. **Start import**. You can leave the screen. The import goes on, and the same screen lists it.
   **Stop** and **Resume** go on where it was, without copies.
6. Read the report. It compares the counts of both sides and names every difference.

When Jira asks Kura to slow down, the import waits and goes on by itself. It stops with a reason when
Jira refuses the token, when the server runs out of space, or after 24 hours without a new record.
Send a new token or make room, then resume. A single file that Jira refuses does not stop it, as long
as the token still reads the project.

### People

Nobody gets an account, an invitation or access by the import.

- Your own work in Jira can be credited to your account: Kura proposes it when your verified address
  is the one in Jira, and **This is me** says it by hand.
- Somebody who manages the workspace, signed in to the web app, can **Credit other people with their
  work**, choose their accounts, and tick **Add to project** for those who should be members from the
  start. Check the proposed accounts before you start.
- Everybody else stays a name. An assignee without access stands in the field "Assignee in Jira".

## What comes along

| Jira | Kura |
| --- | --- |
| Project name, key, description | The same, in a new private project |
| Issue types | The same names, as epic, standard or subtask |
| Statuses | The same names. A missing open or done status is added |
| Priorities | Highest, Blocker and Critical are urgent; High is high; Major and Medium are medium; Low, Lowest, Minor and Trivial are low; others none |
| Parents and epic links | Parents. An epic above an epic becomes `relates` |
| Links | Blocks and Duplicate keep their meaning, all others become `relates`. A link to another Jira project is a real link once that project is in the same workspace |
| Web links | Links of the issue, `http` and `https` |
| Comments and work logs | Comments and time entries. Internal comments of a service project on Jira Cloud start with "Internal comment in Jira"; a self-hosted Jira does not say which are internal |
| Versions | Releases |
| Sprints | Sprints. An issue keeps its active or else its last one. One sprint stays active |
| Components, resolution, original estimate | The fields "Components", "Resolution" and "Original estimate (hours)" |
| Story points, due and start date, labels | Estimate, dates, labels of the workspace |
| Custom fields with a value | Text, number, date, URL, single and multiple choice keep their kind. People, date with time and two-step choices become text |
| Files | Files of the issue, up to `KURA_MAX_UPLOAD_MB` each |
| Order of the backlog | From the rank of Jira, or else by number |
| Change history | Compressed files on the wiki page "Moved from Jira", without email addresses and without what could name something left out. Switch it off in the check |

## What stays behind

- Issues with a security level, and comments and work logs with a visibility, because Kura has no
  rights for single issues or comments. Files that only they use stay too. The numbers stay free, and
  the report names the left-out issues.
- Workflows: every change of status is allowed.
- Roles and permission schemes, the project lead, leads and descriptions of components.
- Archived issues, remaining estimates, other kinds of custom fields.
- Watchers and votes. The report has their number.
- Files over the upload limit, files that Jira no longer has or refuses, and files that fail after
  several tries. The report counts them, and the notes of the import (`GET /imports/{id}/notes`)
  name them with their size.
- Parts of the change history: every change of a comment or work log, every item that names the key
  of an issue that did not come with this project (another project's too), and items about issues or
  files that are not known to be visible. The report counts these items. It also counts the issues
  whose history Jira no longer returns, and the notes name their keys.
- More than 100,000 issues, or more than 1,000,000 comments, work logs, links and files together.

## Try it, then move for good

Run the import once as a trial and look at the project.

A second run of the same project (**Run again** on the report, with a new token) adds only what is
**new** in Jira. An issue that is already in Kura stays as it is: later changes and comments in Jira
do not reach it, and the report counts the issues that changed. What you deleted in Kura does not
come back.

So for the final move after a trial, when work went on in Jira:

1. Stop the work in Jira.
2. Delete the trial project in its settings (**Delete project**; this is for good and frees its key),
   or give the final project another key.
3. Run a new check and import.

## After the move

**The token.** Kura deletes it once every check and import of the connection is done, an import among
them, and at once when you remove the connection. Otherwise it goes after 7 days. A backup made in
between has it, encrypted. Revoke it in Jira.

**Rights to set again.** The project is private, and its lead is whoever started the import (for an
agent, its owner too).

- Add the others under **Access** in the settings of the project.
- Set up again what Jira did for you: allowed changes of status, automations, the code repository.
- Imported issues count as written outside: no agent takes one by itself, and a job on one has less
  internet and no build variables, until a person assigns or approves it. Somebody who manages the
  workspace can say before the start, in the web app, that **Only our own people wrote in this
  Jira**; issues of customers and of service projects stay marked.

## With an agent

The tool `jira_import` does the same: check, progress, start, stop, resume and report. See
[agents](agents.md#move-from-jira).

It takes no token, because a token would then stand in the talk of the agent. A connection belongs to
whoever made it: one made on the screen serves your own API key, but not the key of an agent. For an
agent, make the connection with its key, with the token in a file (here Jira Cloud; for a self-hosted
one use `"jira_server"` and leave out `account`):

```bash
jq -n --rawfile t jira-token.txt \
  '{kind:"jira_cloud",address:"https://NAME.atlassian.net",account:"EMAIL",token:$t}' |
curl -sS --fail-with-body -H "Authorization: Bearer $KURA_API_KEY" \
  -H "Content-Type: application/json" --data-binary @- \
  https://kura.example.com/api/v1/workspaces/WORKSPACE_ID/import-connections
```

Delete the file afterwards. An API key cannot credit other people, add members, or remove the mark
"outside".
