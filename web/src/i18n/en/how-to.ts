export const howTo = {
  button: "How it works",
  steps: "Steps",
  example: "Example",
  next: "Next",

  "runners.title": "How runners work",
  "runners.summary":
    "A runner runs your Kura agents on a computer or server container you control. It connects outward to Kura over HTTPS, runs only agents you own, and keeps your sign-in files on that machine.",
  "runners.step1":
    "Install an agent program with `kura runner install claude` (also `codex`, `antigravity`, or `opencode`), then sign in there (for example `claude auth login`).",
  "runners.step2":
    "Select Connect a runner to get a one-time pairing command (valid for 10 minutes), and run it on that machine.",
  "runners.step3":
    "Run `kura runner status`, then start `kura runner` (or `kura runner autostart on`). Use Check again after signing in on a running runner.",
  "runners.example": "kura runner pair https://kura.example CODE",
  "runners.exampleNote": "Add `--name` before the address to pick a custom name.",
  "runners.next":
    "Select Connect a runner, run the command it shows, then add an agent on the Agents page of a project.",

  "team.title": "How your team of agents works",
  "team.summary":
    "Your agents work here on their own: the one on top divides an issue, the ones below write the code. Each person has an own team in a project, and it runs on that person's runner.",
  "team.step1":
    "Select Add agent, choose a program that is signed in on your runner, and if you like a model. The first agent stands on top.",
  "team.step2":
    "Use the plus below an agent to add the ones that work for it. The settings that let the upper one lead are switched on by themselves.",
  "team.step3":
    "Give an issue to the agent on top, or select it and write in its chat. It hands out the work and reports back there.",
  "team.example": "Lead -> Coder, Coder, Reviewer",
  "team.exampleNote":
    "One agent alone is enough to begin. More work at the same time costs more tokens.",
  "team.next": "Add your first agent, then assign it a small issue and watch it work in the chat.",

  "docsServers.title": "How documentation servers work",
  "docsServers.summary":
    "Documentation servers give agents you own read access to external library and framework docs whenever a project's Internet setting is Docs, Read, or Open.",
  "docsServers.step1":
    "Keep the built-in context7 server enabled, or select Add server to register another public HTTPS documentation server.",
  "docsServers.step2":
    "Add an optional bearer key if the server requires authentication. Keys stay stored privately and are sent only to your own runner.",
  "docsServers.step3":
    "Toggle a server off at any time to stop passing it to all agents you own on future jobs.",
  "docsServers.example": "https://docs.example.com/mcp",
  "docsServers.exampleNote": "Must use https and a public address. Name cannot be kura.",
  "docsServers.next":
    "Confirm the server is switched on, then choose Docs, Read, or Open under a project's For agents settings.",

  "apiKeys.title": "How API keys work",
  "apiKeys.summary":
    "API keys let scripts, CI workflows, and agents call the Kura API directly. Programs that connect on your behalf use browser sign-in on their own page instead.",
  "apiKeys.step1":
    "Select Create API key and choose whether it acts as you or as one of your agents.",
  "apiKeys.step2":
    "Pick only the scopes (Read, Write, Delete) and projects it needs, plus an optional expiry date.",
  "apiKeys.step3":
    "Copy the key immediately when created (it is shown once). Revoke it here anytime to stop access.",
  "apiKeys.example": "Authorization: Bearer kura_...",
  "apiKeys.exampleNote": "Pass the key as a bearer token in API or CI requests.",
  "apiKeys.next":
    "Select Create API key for automation or an agent, and keep the secret in your CI or script vault.",

  "members.title": "How inviting people works",
  "members.summary":
    "Members share access to this workspace by role: Owner and Admin manage settings and people, Member creates and edits issues and pages, and Viewer has read-only access.",
  "members.step1": "Select Invite person and enter their email address.",
  "members.step2":
    "Choose their role. Members and viewers can also be limited to selected projects only.",
  "members.step3":
    "Copy the one-time invitation link and send it to them, or renew or withdraw open invitations below.",
  "members.example": "Member · Limited to Mobile App, Web App",
  "members.exampleNote": "Limited members cannot see workspace templates or other projects.",
  "members.next":
    "Select Invite person to generate the first invitation link and share it with your teammate.",

  "workspaceStandards.title": "How workspace standards work",
  "workspaceStandards.summary":
    "Standards are optional checks that keep issues complete before leaving the backlog or going to an agent, and wiki pages before publishing. They are off by default.",
  "workspaceStandards.step1":
    "Edit or create a standard for an issue type (like Bug or Story) to require headings, fields, or done rules.",
  "workspaceStandards.step2":
    "Toggle Check standards on to enforce them across projects that follow the workspace. Existing issues keep their status and get marked if incomplete.",
  "workspaceStandards.step3":
    "Use New issues need a start and a due date independently if you only want dates for calendar and timeline views.",
  "workspaceStandards.example": "Bug: Steps to reproduce + Priority",
  "workspaceStandards.exampleNote": "Tick Only issues created from now on to skip older issues.",
  "workspaceStandards.next":
    "Review the Bug, Epic, Story, and Task standards below, then turn on Check standards when ready.",

  "projectStandards.title": "How project standards work",
  "projectStandards.summary":
    "Project standards control whether this project follows the workspace switch, turns checks on or off for itself, or replaces an issue type's workspace standard with its own.",
  "projectStandards.step1":
    "Choose Follow the workspace, On, or Off in Check standards in this project.",
  "projectStandards.step2":
    "Open any issue type to replace the workspace standard with a project-specific one, or revert back to the workspace version.",
  "projectStandards.step3":
    "Toggle New issues need a start and a due date here if you want dates enforced (or opted out) for this project alone.",
  "projectStandards.example": "Bug: Own standard · 3 sections",
  "projectStandards.exampleNote":
    "Done rules like merged code apply only in projects with a repository.",
  "projectStandards.next":
    "Pick the project switch setting above, then customize any issue type that needs different rules.",

  "github.title": "How GitHub connections work",
  "github.summary":
    "Connecting GitHub to the workspace lets projects link repositories for pull requests, commits, releases, GitHub issues, and agent branches.",
  "github.step1":
    "Select Connect GitHub and choose your account or organization. Creating a GitHub App is recommended.",
  "github.step2":
    "Apps deliver webhooks immediately, show build results, and let agents push pull requests. Fine-grained tokens are read-only and poll every 5 minutes.",
  "github.step3": "Pick which repositories the app or token can read on GitHub.",
  "github.example": "github.com/example-org (GitHub App)",
  "github.exampleNote":
    "If GitHub cannot reach this server, Kura falls back to checking every 5 minutes.",
  "github.next":
    "Select Connect GitHub, then open a project's Code settings to attach a repository.",

  "code.title": "How connecting a repository works",
  "code.summary":
    "Attaching a GitHub repository links its pull requests, commits, builds, and releases directly to issues in this project, and enables agent code work.",
  "code.step1": "Connect a GitHub account in workspace settings first if none is available yet.",
  "code.step2":
    "Select Connect repository, pick the repository, and choose optional status moves for opened and merged pull requests.",
  "code.step3":
    "Turn on Follow releases to mirror GitHub releases or tags, and Take over issues to import GitHub issues into this project.",
  "code.example": "PR opened -> In Review · PR merged -> Done",
  "code.exampleNote":
    "Issues opened by outside contributors wait under From GitHub until accepted.",
  "code.next":
    "Connect a repository above, or open workspace GitHub settings first to link an account.",

  "errorSources.title": "How error sources work",
  "errorSources.summary":
    "Error sources create a private webhook endpoint so uptime and monitoring tools can report errors directly as issues in this project, with automatic deduplication.",
  "errorSources.step1":
    "Select Add source, give it a name, and set a maximum number of new issues per hour (1 to 100, default 10).",
  "errorSources.step2":
    "Copy the webhook URL and kura_err_ token once when created. Send the token as a Bearer header or in the URL path.",
  "errorSources.step3":
    "New error issues stay marked outside until a writer accepts them, so untrusted payloads never trigger agents automatically.",
  "errorSources.example": "POST /api/v1/errors (Bearer kura_err_...)",
  "errorSources.exampleNote":
    "Default webhooks from Uptime Kuma and Better Stack are also accepted.",
  "errorSources.next":
    "Select Add source, copy the generated URL and token, and paste them into your monitoring tool.",

  "forAgents.title": "How project agent settings work",
  "forAgents.summary":
    "This page controls what agents know about the project, when they need human approval, and whether paired runners can execute jobs here.",
  "forAgents.step1":
    "Write shared project guidance in What agents have to know here (repository, checks, rules). Never put passwords or keys there.",
  "forAgents.step2":
    "Set Plan first for issue types that need approval before coding, and adjust quiet timers for unresponsive runs.",
  "forAgents.step3":
    "Turn on Run agents here after connecting a runner and repository, then review Git rights, Internet mode, builds, and secret guard rules.",
  "forAgents.example": "Rights: Pull request · Internet: Docs",
  "forAgents.exampleNote":
    "Docs allows web search and documentation servers while keeping page fetch and shell network closed.",
  "forAgents.next":
    "Save project instructions above, then turn on Run agents here once a runner and repository are ready.",

  "transitions.title": "How status transitions work",
  "transitions.summary":
    "Transitions restrict who can move an issue from one status to another. By default every move is open to everyone.",
  "transitions.step1":
    "Leave all cells unset to keep every move open, or pick Member or Manager on any cell to restrict it.",
  "transitions.step2":
    "Once you set even one rule, every unset move becomes Nobody unless matched by the Any status row for that target column.",
  "transitions.step3": "Select Save transitions to apply, or Allow every move to clear all rules.",
  "transitions.example": "In Review -> Done: Managers",
  "transitions.exampleNote": "Always verify no needed move is left as Nobody before saving.",
  "transitions.next":
    "Set only the moves you want to allow, double-check each row, and select Save transitions.",

  "releasesSettings.title": "How release automation works",
  "releasesSettings.summary":
    "Releases can be managed by hand, synced from a connected GitHub repository, or published automatically when you push a version tag from GitHub Actions.",
  "releasesSettings.step1":
    "Turn on Finished issues join the next release by themselves to collect newly finished issues into the next planned version.",
  "releasesSettings.step2":
    "If you follow releases on GitHub (under Code settings), releases and tags sync automatically and the workflow below is not needed.",
  "releasesSettings.step3":
    "Otherwise, create an API key with write access, save it as KURA_KEY in GitHub Actions secrets, and add the workflow file below.",
  "releasesSettings.example": "git tag v1.4.0 && git push origin v1.4.0",
  "releasesSettings.exampleNote":
    "GitHub must be able to reach this server for the Actions workflow to publish.",
  "releasesSettings.next":
    "Select Open releases to plan your first version, or configure tag publishing using the steps below.",

  "releases.title": "How releases work",
  "releases.summary":
    "Releases group finished issues into versions with dates and notes. When a version ships, release notes can be drafted from its finished issues or synced from GitHub.",
  "releases.step1":
    "Name the next version (for example v1.0.0), set an optional target date, and select Create to plan it.",
  "releases.step2":
    "Add issues manually, or turn on automatic joining in Release settings so finished issues join the next planned version.",
  "releases.step3":
    "When the version is out, select Release to record the date, write or keep the notes, and notify webhooks.",
  "releases.example": "v1.0.0 · 2026-12-31 · 8 finished issues",
  "releases.exampleNote":
    "If the project follows a GitHub repository, releases and tags appear here automatically.",
  "releases.next":
    "Finish an issue or enter a version name above to create your first planned release.",

  "webhooks.title": "How webhooks work",
  "webhooks.summary":
    "Webhooks send signed HTTPS POST events to another service when changes happen in Kura. Payloads carry IDs, keys, and field names, never text that people wrote.",
  "webhooks.step1":
    "Select Create webhook, enter a target HTTPS URL, and pick a workspace, project, or single agent scope.",
  "webhooks.step2":
    "Choose the events to send, then copy the signing secret once when created to verify X-Kura-Signature headers.",
  "webhooks.step3":
    "Use Send test from the row menu and inspect Deliveries to check responses or retry failed sends.",
  "webhooks.example": "X-Kura-Signature: sha256=<hmac-sha256>",
  "webhooks.exampleNote": "Choosing an agent limits events to what wakes or stops that agent.",
  "webhooks.next":
    "Select Create webhook, save the signing secret in your receiver, and run Send test.",

  "automations.title": "How automations work",
  "automations.summary":
    "Automations run actions when something changes in this project, when an issue becomes overdue, when a release is published, or on a schedule. Each automation acts for the person who created or last changed its behavior, and stops if it runs too often or fails repeatedly.",
  "automations.step1":
    "Select New automation and pick when it runs: an issue or pull request event, a published release, or a schedule.",
  "automations.step2":
    "Add optional conditions to narrow which issues match, then add one or more actions (set fields, comment, create an issue, link, notify, or start an agent).",
  "automations.step3":
    "Use Try to test against recent history without changing anything, save it, and switch it on when you are ready.",
  "automations.example": "Urgent Bug -> Start agent",
  "automations.exampleNote":
    "One run applies all actions together in a single step, and a chain stops after 3 automations.",
  "automations.next":
    "Select New automation to add a rule, or open an existing automation to inspect its setup, runs, and trial.",
} as const;
