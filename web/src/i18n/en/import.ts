/** Markdown files as pages of a wiki. */
export const imports = {
  title: "Import Markdown",
  section: "Import a wiki",
  hint: "A Markdown file becomes a page. A ZIP with several becomes a tree of pages.",
  file: "Markdown or ZIP file",
  fileHint: "At most {size}.",
  wiki: "Wiki",
  place: "Place",
  "place.new": "Below a new page",
  "place.newNamed": "Below a new page: {name}",
  "place.top": "At the top level",
  "place.below": "Below {title}",
  preview: "Preview",
  back: "Back",
  tree: "Pages of the import",
  expand: "Pages below {title}",
  pages: { one: "{count} page", other: "{count} pages" },
  pagesAndFiles: "{pages}, {files}",
  files: { one: "{count} file", other: "{count} files" },
  missing: { one: "{count} link leads nowhere", other: "{count} links lead nowhere" },
  leftOut: { one: "{count} file is left out", other: "{count} files are left out" },
  more: { one: "and {count} more", other: "and {count} more" },
  wikiLinks: {
    one: "{count} link of the form [[Page]] stays text",
    other: "{count} links of the form [[Page]] stay text",
  },
  settings: {
    one: "{count} page has settings on top. Only its title, icon and state are kept",
    other: "{count} pages have settings on top. Only their title, icon and state are kept",
  },
  confirmed: {
    one: "{count} page was confirmed. Here nobody has confirmed it yet",
    other: "{count} pages were confirmed. Here nobody has confirmed them yet",
  },
  submit: { one: "Import {count} page", other: "Import {count} pages" },
  done: { one: "{count} page imported", other: "{count} pages imported" },
  "reason.unused": "No page uses it",
  "reason.hidden": "Hidden",
  "reason.too_large": "Too large",
  "reason.not_text": "Not UTF-8 text",
  "reason.name": "The path leads out of the ZIP",
  "reason.encoding": "The name is not UTF-8",
  "reason.deep": "Too deep or too long a path",
  "reason.twice": "Twice in the ZIP",
  "reason.link": "A link to another file",
  "reason.encrypted": "Encrypted",
  "reason.broken": "Damaged",

  // Jira import
  "jira.section": "Import from Jira",
  "jira.sectionHint":
    "Move a Jira project into a new private project in the background. Issue numbers, comments, sprints, work logs and links stay.",
  "jira.open": "Import from Jira",
  "jira.title": "Import from Jira",
  "jira.backToList": "All Jira imports",
  "jira.restricted":
    "You need permission to create projects in this workspace to import from Jira.",
  "jira.leaveNote": "You can leave this screen at any time. Progress continues in the background.",
  "jira.step.connect": "Connect",
  "jira.step.projects": "Project",
  "jira.step.check": "Check and map",
  "jira.step.run": "Progress",
  "jira.step.report": "Report",

  "jira.savedConnections": "Connections",
  "jira.recentRuns": "Recent checks and imports",
  "jira.noRuns": "No Jira imports yet.",
  "jira.newConnection": "Connect another Jira",
  "jira.useConnection": "Choose project",
  "jira.tokenSaved": "Token saved",
  "jira.tokenExpires": "Token ends {date}",
  "jira.tokenMissing": "No token saved",
  "jira.removeConnection": "Remove connection",
  "jira.removeConnectionTitle": "Remove this Jira connection?",
  "jira.removeConnectionHint":
    "The saved token is deleted at once and active imports on this connection stop. Finished reports and imported projects stay.",
  "jira.removeToken": "Remove token",
  "jira.deleteRun": "Delete",
  "jira.deleteRunTitle": "Delete this import record?",
  "jira.deleteRunHint":
    "The record and its notes are removed. Any project and issues already imported stay in Kura.",
  "jira.mode.dry_run": "Check",
  "jira.mode.import": "Import",
  "jira.openRun": "Open",
  "jira.openProject": "Open {key}",

  "jira.state.running": "Running",
  "jira.state.waiting": "Waiting",
  "jira.state.stopped": "Stopped",
  "jira.state.failed": "Failed",
  "jira.state.done": "Done",
  "jira.waitingUntil": "Jira asked to wait. Continues after {time}.",

  "jira.stopReason.user": "Stopped by a person.",
  "jira.stopReason.no_progress": "Stopped after 24 hours without a new record.",
  "jira.stopReason.auth_failed":
    "Jira rejected the token. Enter a new token below, then resume the import.",
  "jira.stopReason.no_access":
    "The caller no longer has access to this workspace or project. Restore access, then resume.",
  "jira.stopReason.access_lost":
    "The person who started this import no longer has access. Resume with an account that can create projects.",
  "jira.stopReason.token_missing":
    "No active token is saved for this connection. Enter a new token below, then resume.",
  "jira.stopReason.connection_deleted":
    "The connection was deleted. Connect to Jira again to run a new import.",
  "jira.stopReason.source_missing": "This import source is not available on this server.",
  "jira.stopReason.address_blocked":
    "The server refused this address. List exact host:port values in KURA_IMPORT_PRIVATE_HOSTS and restart Kura (cloud metadata addresses stay refused).",
  "jira.stopReason.redirect_refused":
    "Jira returned a redirect, which is not followed. Connect again using the final address.",
  "jira.stopReason.key_taken":
    "Another project took this key before the project was created. Run a new check and pick another key.",
  "jira.stopReason.too_large":
    "The project has more than 500 statuses, 200 issue types or 5,000 versions. Remove unused ones in Jira and run a new check.",
  "jira.stopReason.not_implemented": "This import step is not available on this server.",
  "jira.stopReason.failed": "The import stopped because of an error. You can resume to try again.",

  "jira.connect.title": "Connect to Jira",
  "jira.connect.hint":
    "Use a short-lived read-only token made for the move, and revoke it afterwards. The token is stored encrypted and never shown again.",
  "jira.connect.kind": "Jira type",
  "jira.connect.kind.jira_cloud": "Jira Cloud",
  "jira.connect.kind.jira_server": "Self-hosted Jira (Data Center / Server)",
  "jira.connect.address": "Jira address",
  "jira.connect.addressPlaceholder.cloud": "https://your-site.atlassian.net",
  "jira.connect.addressPlaceholder.server": "https://jira.example.com",
  "jira.connect.addressHint":
    "Public https addresses work by default. Private addresses or plain http need exact host:port entries in KURA_IMPORT_PRIVATE_HOSTS.",
  "jira.connect.account": "Email address",
  "jira.connect.accountHint": "Required for Jira Cloud basic authentication.",
  "jira.connect.token": "Token",
  "jira.connect.tokenLabel.cloud": "API token",
  "jira.connect.tokenLabel.server": "Personal access token",
  "jira.connect.tokenHint": "Never filled in again after sending.",
  "jira.connect.submit": "Connect and load projects",
  "jira.replaceToken.title": "Replace token",
  "jira.replaceToken.hint":
    "Enter a new token for {address}. The old value is replaced and never shown again.",
  "jira.replaceToken.submit": "Save token",
  "jira.replaceToken.saved": "New token saved.",

  "jira.projects.title": "Choose a Jira project",
  "jira.projects.hint": "The check reads the project without creating anything in Kura.",
  "jira.projects.empty": "No projects are visible to this token.",
  "jira.projects.archived": "Archived",
  "jira.projects.keyIssue.invalid":
    "The key {key} cannot be used in Kura. Use {suggested} or pick another key.",
  "jira.projects.keyIssue.taken":
    "Another project uses or used {key}. Use {suggested} or pick another key.",
  "jira.projects.targetKey": "Target project key",
  "jira.projects.targetKeyHint": "2 to 10 letters and digits, starting with a letter.",
  "jira.projects.check": "Run check",
  "jira.projects.checking": "Starting check…",
  "jira.projects.refresh": "Refresh projects",

  "jira.dryRun.checking": "Reading Jira and preparing the check result…",
  "jira.dryRun.ready": "Ready to import into a new private project.",
  "jira.dryRun.blocked": "Fix the blocked items below before starting the import.",
  "jira.dryRun.countsTitle": "What was found",
  "jira.dryRun.count.issues": "Issues",
  "jira.dryRun.count.restricted_issues": "Restricted issues (left out)",
  "jira.dryRun.count.comments": "Comments",
  "jira.dryRun.count.internal_comments": "Internal comments",
  "jira.dryRun.count.restricted_comments": "Restricted comments (left out)",
  "jira.dryRun.count.worklogs": "Work logs",
  "jira.dryRun.count.links": "Links",
  "jira.dryRun.count.cross_project_links": "Cross-project links",
  "jira.dryRun.count.files": "Files",
  "jira.dryRun.count.file_bytes": "File size",
  "jira.dryRun.count.disk_free": "Free disk space",
  "jira.dryRun.count.labels": "Labels",
  "jira.dryRun.count.components": "Components",
  "jira.dryRun.count.versions": "Versions",
  "jira.dryRun.count.sprints": "Sprints",
  "jira.dryRun.count.watchers": "Watchers (count only)",
  "jira.dryRun.count.votes": "Votes (count only)",

  "jira.dryRun.refused": {
    one: "{count} blocked or refused item",
    other: "{count} blocked or refused items",
  },
  "jira.dryRun.leftOut": { one: "{count} left-out item", other: "{count} left-out items" },
  "jira.dryRun.warnings": { one: "{count} warning", other: "{count} warnings" },
  "jira.dryRun.outsideSection": "Outside content",
  "jira.dryRun.outsideTitle": "Only our own people wrote in this Jira",
  "jira.dryRun.outsideHint":
    "Off, every imported issue is marked as from outside so no agent starts on it by itself. On, only issues of customers and service projects stay marked.",
  "jira.dryRun.creditOthersTitle": "Credit other people with their work",
  "jira.dryRun.creditOthersHint":
    "Off, only your own work is credited to your account and other names stay as imported text. On, matched people get credit for their issues, comments and work logs.",
  "jira.dryRun.addToProjectHint":
    "Adds matched people to the new private project so their assignments stay assigned. Off, their name is stored in Assignee in Jira.",
  "jira.dryRun.addToProjectLabel": "Add to project",
  "jira.dryRun.addToProjectViewer": "Viewers cannot be added for assignments.",
  "jira.dryRun.start": "Start import",
  "jira.dryRun.saveMapping": "Save mapping",
  "jira.dryRun.mappingSaved": "Mapping saved.",
  "jira.dryRun.unsaved": "Save or start to apply your mapping changes.",
  "jira.dryRun.targetKey": "Project key in Kura",
  "jira.dryRun.targetKeyHint":
    "Existing issue numbers stay the same. References to {source} are rewritten to the new key.",
  "jira.dryRun.includeHistory": "Save raw issue history as a compressed file",
  "jira.dryRun.includeHistoryHint":
    "Attached to the Moved from Jira wiki page without email addresses or restricted issues.",

  "jira.map.title": "Mapping",
  "jira.map.types": "Issue types",
  "jira.map.statuses": "Statuses",
  "jira.map.statusesAdded": "Added automatically",
  "jira.map.priorities": "Priorities",
  "jira.map.priorityMerged": "Merged into {priority}: {names}",
  "jira.map.fields": "Special fields",
  "jira.map.pointsField": "Story points field",
  "jira.map.startDateField": "Start date field",
  "jira.map.leaveEmpty": "Leave empty",
  "jira.map.customFields": "Custom fields",
  "jira.map.fieldMode.direct": "Imported",
  "jira.map.fieldMode.as_text": "Imported as text",
  "jira.map.fieldMode.unsupported": "Left out",
  "jira.map.level.epic": "Epic",
  "jira.map.level.standard": "Standard",
  "jira.map.level.subtask": "Subtask",
  "jira.map.levelHint": "At least one issue type must be Standard.",

  "jira.people.title": "People",
  "jira.people.empty": "No people appeared in the visible issues.",
  "jira.people.counts": "Issues: {issues} · Comments: {comments} · Work logs: {worklogs}",
  "jira.people.keepAsText": "Keep name as text",
  "jira.people.thisIsMe": "This is me",
  "jira.people.accountFor": "Kura account for {name}",
  "jira.people.emailMissing": "No email from Jira",
  "jira.people.emailMasked": "Masked email in Jira",
  "jira.people.reason.email_match": "Verified email matches",
  "jira.people.reason.own_account": "Matches your account",
  "jira.people.reason.email_unverified": "Email is not verified in Kura",
  "jira.people.reason.not_member": "Not an active member of this workspace",
  "jira.people.reason.disabled": "Account is disabled",
  "jira.people.reason.requires_browser_manager": "Needs a workspace manager in the browser",
  "jira.people.reason.manual": "Matched manually",
  "jira.people.reason.unmatched": "Kept as imported text",
  "jira.people.reason.email_missing": "Kept as imported text",
  "jira.people.reason.email_masked": "Kept as imported text",

  "jira.progress.title": "Import progress",
  "jira.progress.line": "{done} of {total}",
  "jira.progress.stop": "Stop",
  "jira.progress.resume": "Resume",
  "jira.progress.kind.issues": "Issues",
  "jira.progress.kind.comments": "Comments",
  "jira.progress.kind.worklogs": "Work logs",
  "jira.progress.kind.links": "Links",
  "jira.progress.kind.files": "Files",
  "jira.progress.kind.sprints": "Sprints",
  "jira.progress.kind.releases": "Releases",

  "jira.report.title": "Import report",
  "jira.report.secondRun": "Second run",
  "jira.report.summary": "Imported from {source} into {target}.",
  "jira.report.incomplete": {
    one: "{count} issue does not meet project standards yet.",
    other: "{count} issues do not meet project standards yet.",
  },
  "jira.report.vouched": "Only service project and customer issues were marked as from outside.",
  "jira.report.withheld":
    "Only a workspace manager in the browser can credit other people. Other names were kept as imported text.",
  "jira.report.col.kind": "Kind",
  "jira.report.col.jira": "Jira",
  "jira.report.col.imported": "Imported",
  "jira.report.col.existing": "Existing",
  "jira.report.col.skipped": "Skipped",
  "jira.report.col.difference": "Difference",
  "jira.report.row.issues": "Issues",
  "jira.report.row.comments": "Comments",
  "jira.report.row.worklogs": "Work logs",
  "jira.report.row.links": "Links",
  "jira.report.row.remote_links": "Web links",
  "jira.report.row.statuses": "Statuses",
  "jira.report.row.types": "Types",
  "jira.report.row.custom_fields": "Custom fields",
  "jira.report.row.labels": "Labels",
  "jira.report.row.releases": "Releases",
  "jira.report.row.sprints": "Sprints",
  "jira.report.row.files": "Files",
  "jira.report.row.history": "History changes",
  "jira.report.differences": "Differences and notes",
  "jira.report.noDifferences": "All counts match with no differences.",
  "jira.report.restrictedKeys": {
    one: "{count} restricted issue key left out",
    other: "{count} restricted issue keys left out",
  },
  "jira.report.restrictedHint":
    "Only visible to you and project managers. Titles and contents were never stored.",
  "jira.report.rerun": "Run again",
  "jira.report.rerunHint":
    "Adds what is new in Jira. Existing issues stay as they are, and deleted issues are not recreated.",
  "jira.report.relatesLinks": "Link types turned into relates",
  "jira.report.priorityMerges": "Merged priorities",

  "jira.error.keyTaken": "Another project uses or used this key. Choose a different project key.",
  "jira.error.keyTakenSuggested":
    "Another project uses or used this key. Use {key} or choose a different project key.",
  "jira.error.noStandardType":
    "A project needs at least one Standard issue type. Change one issue type to Standard and try again.",
  "jira.error.rateLimited": "Jira asked to wait before answering. Wait a moment and try again.",
  "jira.error.noSpace":
    "There is not enough free disk space on the server for the attachments in this project. Free up disk space and try again.",
  "jira.error.forbidden":
    "Only a workspace manager in the browser can use this option. Turn off manager-only options or ask a workspace manager.",
  "jira.error.sessionRequired": "This option requires a browser session from a workspace manager.",

  "jira.refusal.key_invalid":
    "The key {key} cannot be used. Use 2 to 10 letters and digits starting with a letter.",
  "jira.refusal.key_invalidSuggested":
    "The key {key} cannot be used. Use {suggested} or pick 2 to 10 letters and digits starting with a letter.",
  "jira.refusal.key_taken": "Another project uses or used {key}. Choose a different project key.",
  "jira.refusal.key_takenSuggested":
    "Another project uses or used {key}. Use {suggested} or choose a different project key.",
  "jira.refusal.no_standard_type":
    "A project needs at least one Standard issue type. Change one issue type to Standard below.",
  "jira.refusal.issues_limit": "This project exceeds the 100,000 issue import limit.",
  "jira.refusal.items_limit":
    "This project exceeds the 1,000,000 item limit for comments, work logs, links and files.",
  "jira.refusal.issue_too_large": "Issues that exceed the size or item limit will be skipped.",
  "jira.refusal.issue_too_largeCount": {
    one: "{count} issue exceeded the size or item limit and will be skipped.",
    other: "{count} issues exceeded the size or item limit and will be skipped.",
  },
  "jira.refusal.file_too_large":
    "File {target} exceeds the upload size limit and will be left out.",
  "jira.refusal.no_space":
    "Free disk space on the server is smaller than the total size of attachments to copy.",
  "jira.refusal.label_too_long": "Label {target} exceeds 80 characters and will be left out.",
  "jira.refusal.field_too_many_options":
    "Field {target} has more than 500 select options; extra options will be left out.",
  "jira.refusal.option_too_long": {
    one: "In {target}, {count} option exceeds 100 characters and will be shortened.",
    other: "In {target}, {count} options exceed 100 characters and will be shortened.",
  },
  "jira.refusal.estimate_out_of_range": {
    one: "{count} issue has a story points value below 0 or above 1,000,000.",
    other: "{count} issues have a story points value below 0 or above 1,000,000.",
  },
  "jira.refusal.start_after_due": {
    one: "{count} issue has a start date after the due date.",
    other: "{count} issues have a start date after the due date.",
  },

  "jira.dryRun.item.archived_issues": "Archived Jira issues are not read by the search endpoints.",
  "jira.dryRun.item.workflows": "Workflows are not imported; every status change is allowed.",
  "jira.dryRun.item.roles_and_permissions":
    "Project roles and permission schemes are not imported; the new project is private.",
  "jira.dryRun.item.project_lead": "Project lead is reported only and not imported.",
  "jira.dryRun.item.restricted_issues":
    "Issues with a security level are left out. Only their keys are kept in the import report.",
  "jira.dryRun.item.restricted_comments": "Comments with visibility restrictions are left out.",
  "jira.dryRun.item.restricted_worklogs": "Work logs with visibility restrictions are left out.",
  "jira.dryRun.item.restricted_files":
    "Files referenced only by restricted comments or work logs are left out.",
  "jira.dryRun.item.unmatched_restricted_files":
    "Files not proven visible alongside a restricted media reference were left out for safety.",
  "jira.dryRun.item.missing_issues": "Issues deleted or moved during the check were left out.",
  "jira.dryRun.item.links_to_left_out_issues":
    "Links to restricted, too-large, or deleted issues are left out.",
  "jira.dryRun.item.parent_left_out":
    "Parent or epic links to restricted, too-large, deleted, or external issues are left out.",
  "jira.dryRun.item.component_leads_descriptions":
    "Component leads and descriptions are reported only.",
  "jira.dryRun.item.remaining_estimate": "Remaining time estimates are not imported.",
  "jira.dryRun.item.earlier_sprints": "Earlier sprints on multi-sprint issues are reported only.",
  "jira.dryRun.item.remote_links_dropped":
    "Web links that are not http/https or exceed 2,000 bytes are left out.",
  "jira.dryRun.item.watchers": "Watchers are counted only and not subscribed.",
  "jira.dryRun.item.votes": "Votes are counted only.",
  "jira.dryRun.item.missing_sprints": "Sprints could not be found in Jira (404).",
  "jira.dryRun.item.unknown_text_node":
    "Unknown text node or macro ({name}) kept as readable text.",
  "jira.dryRun.item.resolution_date_not_done":
    "Finish dates on issues not in a done status are left out.",
  "jira.dryRun.item.unsupported_custom_field": "Custom field {name} ({schema}) is not imported.",
  "jira.dryRun.item.server_no_internal_comment_mark":
    "Self-hosted Jira does not mark internal service-project comments, so they cannot be distinguished.",
  "jira.dryRun.item.project_archived": "This Jira project is archived.",
  "jira.dryRun.item.multiple_active_sprints":
    "Only the most recently started active sprint stays active; others become planned.",
  "jira.dryRun.item.subtasks_promoted":
    "Subtasks whose parent was left out become the first standard type without a parent.",
  "jira.dryRun.item.text_truncated": "Texts exceeding 500,000 bytes were truncated.",
  "jira.dryRun.item.text_depth_exceeded": "Texts nested deeper than 100 levels were flattened.",
  "jira.dryRun.item.title_too_long": "Issue titles over 300 characters will be trimmed.",
  "jira.dryRun.item.worklog_duration":
    "Work logs outside 1 second to 31 days will be skipped or reported.",
  "jira.dryRun.item.no_rank_field":
    "No Jira rank values were found; backlog order will follow issue number.",
  "jira.dryRun.item.internal_comments":
    'Internal Jira service comments will start with "Internal comment in Jira".',
  "jira.dryRun.item.label_case_merged":
    "Labels differing only in letter case merge into one label in Kura.",
  "jira.dryRun.item.epic_above_epic": "Epic-to-epic parent links become relates links.",
  "jira.dryRun.item.field_text_overflow":
    "Custom field texts over 5,000 bytes move to a section at the end of the description.",

  "jira.report.diff.restricted_issues":
    "Issues with a security level were left out. Their keys are listed below.",
  "jira.report.diff.too_large_issues": "Issues exceeding size or item limits were left out.",
  "jira.report.diff.missing_issues": "Issues deleted or moved during the import were left out.",
  "jira.report.diff.issues_limit":
    "Import stopped at the 100,000 issue limit; remaining issues were left out.",
  "jira.report.diff.items_limit":
    "Import stopped at the 1,000,000 item limit; remaining issues were left out.",
  "jira.report.diff.deleted_here": "Previously imported issues deleted in Kura were not recreated.",
  "jira.report.diff.issue_changed_since":
    "Previously imported issues changed in Jira after the earlier run; Kura copies stayed unchanged.",
  "jira.report.diff.issue_renumbered":
    "Issues whose Jira number was already taken in Kura received the next free number.",
  "jira.report.diff.restricted_comments": "Comments with visibility restrictions were left out.",
  "jira.report.diff.internal_comments":
    'Internal Jira service comments start with "Internal comment in Jira".',
  "jira.report.diff.restricted_worklogs": "Work logs with visibility restrictions were left out.",
  "jira.report.diff.worklog_duration": "Work logs outside 1 second to 31 days were left out.",
  "jira.report.diff.epic_as_relates": "Epic-to-epic parent links became relates links.",
  "jira.report.diff.subtasks_promoted":
    "Subtasks whose parent was left out became standard issues without a parent.",
  "jira.report.diff.parent_left_out": "Parent links to left-out or cyclic issues were left out.",
  "jira.report.diff.links_left_out": "Links to left-out issues were left out.",
  "jira.report.diff.cross_project_links_waiting":
    "Cross-project links keep a Jira link placeholder until the other project is imported.",
  "jira.report.diff.cross_project_links_resolved":
    "Cross-project links connected to imported issues in the same workspace.",
  "jira.report.diff.remote_links_dropped":
    "Web links that were not http/https or exceeded 2,000 bytes were left out.",
  "jira.report.diff.demoted_sprints":
    "Extra active sprints were set to planned because Kura allows one active sprint.",
  "jira.report.diff.earlier_sprints": "Earlier sprints on multi-sprint issues were not assigned.",
  "jira.report.diff.resolution_date_not_done":
    "Finish dates on issues not in a done status were left out.",
  "jira.report.diff.field_text_overflow":
    "Custom field texts over 5,000 bytes moved to sections at the end of the description.",
  "jira.report.diff.estimate_out_of_range": "Story points outside 0 to 1,000,000 were left empty.",
  "jira.report.diff.start_after_due": "Start dates after due dates were left empty.",
  "jira.report.diff.title_too_long": "Issue titles over 300 characters were trimmed.",
  "jira.report.diff.text_truncated": "Texts over 500,000 bytes were truncated.",
  "jira.report.diff.text_depth_exceeded": "Deeply nested texts over 100 levels were flattened.",
  "jira.report.diff.label_too_long": "Labels over 80 characters were left out.",
  "jira.report.diff.assignees_as_text":
    'Unmatched assignees or assignees without project access were stored in "Assignee in Jira".',
  "jira.report.diff.watchers": "Watchers were counted only and not subscribed.",
  "jira.report.diff.votes": "Votes were counted only.",
  "jira.report.diff.credit_withheld":
    "Only someone who manages the workspace in the browser can credit work to other accounts; other names were kept as text.",
  "jira.report.diff.no_rank_field":
    "No Jira rank values were found; backlog order follows issue number.",
  "jira.report.diff.files_pending": "Attachment downloads are not included in this import step.",
  "jira.report.diff.restricted_files":
    "Files used only by restricted comments or work logs were left out.",
  "jira.report.diff.unmatched_restricted_files":
    "Files that could not be proven visible were left out for safety.",
  "jira.report.diff.file_too_large": "Files over the upload limit of this server were left out.",
  "jira.report.diff.file_missing": "Files that Jira no longer has were left out.",
  "jira.report.diff.file_refused":
    "Files with a refused address, a redirect or a refused download were left out.",
  "jira.report.diff.file_failed":
    "Files that failed to download after several tries were left out.",
  "jira.report.diff.history_line_too_large": "History entries over the upload limit were left out.",
  "jira.report.diff.history_items_left_out":
    "Changes in the history that could name something left out were not saved.",
  "jira.report.diff.history_missing":
    "Jira no longer returns the change history of these issues; their keys are in the import notes.",
  "jira.report.diff.priority_merged": "Priorities merged into {priority}: {names}",
  "jira.report.diff.relates_link_type": 'Jira link type "{name}" became relates.',
} as const;
