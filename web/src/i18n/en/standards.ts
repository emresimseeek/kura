export const standards = {
  // Marks and lists of what is missing
  "check.label": "What the standard asks for",
  "check.missing": "Still missing:",
  "check.complete": "Everything the standard asks for is there.",
  "check.jump": "Go to {name}",
  "field.unknown": "A field",
  "filter.pages": "Only incomplete pages",
  "filter.noPages": "Every page is complete",

  // The dialog after a refused change
  "complete.issue": "Complete {key}",
  "complete.page": "Complete this page",
  "complete.step": "{step} of {count}",
  "complete.forStatus": "The status changes to {status} once this is filled in.",
  "complete.forAgent": "{name} is assigned once this is filled in.",
  "complete.forPublish": "The page is published once this is filled in.",
  "complete.forText": "Your text is saved once this is filled in.",
  "complete.forOther": "The standard asks for this first.",
  "complete.fromDraft": "Your unsaved text already has the rest. It is saved with it.",
  "complete.sectionEmpty": "Write something in this section.",
  "complete.fieldEmpty": "Choose a value.",
  "complete.submit": "Save and continue",
  "complete.skip": "Skip",
  "complete.due": "When is {key} due?",
  "complete.forDue":
    "Work on it has begun, and this project wants a due date. An honest estimate is enough.",
  "complete.later": "Not now",

  // Before an issue is done
  "done.title": "Finish {key}",
  "done.missing": "This is still missing before it is done:",
  // Exactly this heading or its translation. The server looks for it.
  "done.heading": "How it was checked",
  "done.gap.checked": "It does not say how it was checked.",
  "done.gap.boxes": { one: "{count} box is still open.", other: "{count} boxes are still open." },
  "done.gap.unmerged": "No code for it is merged yet.",
  "done.gap.failed": "The build of {change} failed.",
  "done.gap.other": "Somebody other than the agent that did the work has to finish it.",
  "done.reason": "Finish anyway, because",
  "done.reasonHint": "The reason stays in the history.",
  "done.reasonEmpty": "Give a reason.",
  "done.eitherEmpty": "Say how it was checked, or give a reason.",
  "done.submit": "Finish",

  // New issue
  "new.offer": "Your text is kept. Do you want the sections for {type} as well?",
  "new.adopt": "Add sections",
  "new.keep": "Keep my text",
  "new.adopted": "The sections for {type} are in the text.",
  "new.putBack": "Undo",
  "new.createInBacklog": "Create in {status}",
  "new.pageDraft": "The page starts as a draft until its required sections are filled in.",
  "transfer.toBacklog": "Move to {status}",

  // Counts elsewhere
  "sprint.incomplete": {
    one: "{count} issue in this sprint is incomplete. Complete it before its status changes.",
    other:
      "{count} issues in this sprint are incomplete. Complete them before their status changes.",
  },
  "import.incomplete": {
    one: "{count} item is incomplete and marked.",
    other: "{count} items are incomplete and marked.",
  },

  // Settings: the switch
  "switch.workspace": "Check standards",
  "switch.workspaceHint":
    "An issue has to be complete before it leaves the backlog or goes to an agent, and a wiki page before it is published.",
  "switch.projectHint":
    "When it is on, an issue has to be complete before it leaves the backlog or goes to an agent, and a wiki page before it is published.",
  "switch.project": "Check standards in this project",
  "switch.inheritOn": "Follow the workspace (on)",
  "switch.inheritOff": "Follow the workspace (off)",
  "switch.on": "On",
  "switch.off": "Off",
  "switch.offNote": "Standards are off here: nothing is asked for, and new issues start empty.",
  "switch.offNoteDates":
    "Standards are off here: only the dates are asked for, and new issues start empty.",
  "switch.confirmTitle": "Turn on standards?",
  "switch.confirm": "Turn on standards",
  "switch.counting": "Counting what is incomplete",
  "switch.none": "Nothing is incomplete right now.",
  "switch.issues": { one: "{count} issue is incomplete", other: "{count} issues are incomplete" },
  "switch.pages": { one: "{count} page is incomplete", other: "{count} pages are incomplete" },
  "switch.keeps":
    "They keep their status and are marked. Each one needs completing at its next status change.",

  // Settings: dates of new issues
  "dates.label": "New issues need a start and a due date",
  "dates.hint":
    "Without them a new issue waits in the backlog. Issues that are there already stay as they are, but an agent has to give a due date when it begins one. Subtasks are left out.",
  "dates.confirm": "Ask for dates",
  "dates.shared": "Set for the whole workspace. Turn it off to leave this project out.",
  "dates.left": "The workspace asks for this. This project is left out.",
  "dates.every":
    "It holds for every project, also for new ones. A project can be left out in its own settings.",
  "dates.leftOut": "Left out: {names}.",
  "dates.everyTitle": "Ask for dates in every project?",
  "dates.newly":
    "It will newly hold for {names}, and for every project made later. Only issues created from now on need dates, and nothing else is asked for.",
  "dates.newlyNone":
    "The projects that are there ask for dates already or are left out, so it will newly hold only for those made later.",
  "dates.stopTitle": "Stop asking for dates in every project?",
  "dates.stops":
    "New issues no longer need dates, and marks for missing ones go away. Projects that ask for dates by their own settings keep doing so.",
  "dates.stop": "Turn off",

  // Settings: the list
  "list.title": "Issue standards",
  "list.workspaceHint":
    "A standard holds for every issue type with its name, in every project without a standard of its own.",
  "list.projectHint": "What a new issue of each type starts with, and what it needs.",
  "list.templates": "Page templates have required sections of their own.",
  "list.openTemplates": "Open page templates",
  "list.empty": "No standards yet",
  "list.emptyHint":
    "Create a standard to define which sections or fields an issue type needs before leaving backlog.",
  "list.add": "New standard",
  "list.sections": { one: "{count} required section", other: "{count} required sections" },
  "list.fields": "Required fields: {names}",
  "list.done": { one: "{count} rule before done", other: "{count} rules before done" },
  "list.newOnly": "New issues only",
  "list.nothing": "Nothing required",
  "source.workspace": "Workspace standard",
  "source.project": "Own standard",
  "source.none": "No standard",
  "source.replace": "Give {name} its own standard",
  "source.follow": "Use the workspace standard",
  "source.followTitle": "Use the workspace standard for {name}?",
  "source.followHint": "The project's own standard for this type is deleted.",
  "delete.title": "Delete the standard for {name}?",
  "delete.hint": "Issues keep their text. Nothing is asked for this type any more.",

  // Settings: the form
  "form.title": "Standard for {name}",
  "form.description":
    "New issues start with this text. The text below a heading explains what belongs there.",
  "form.type": "Issue type",
  "form.typeHint": "The name of the type, as it is in the projects.",
  "form.body": "Text",
  "form.edit": "Edit",
  "form.preview": "Preview",
  "form.previewItem": "Show the standard for {name}",
  "form.previewEmpty": "The text is empty.",
  "form.sections": "Required sections",
  "form.sectionsHint":
    "The headings of the text. Only the guidance in a section does not count as filled in.",
  "form.noSections": "Add a heading to the text to make it a section.",
  "form.twice": "This heading is in the text twice.",
  "form.fields": "Required fields",
  "form.done": "Before it is done",
  "form.doneHint":
    "Kura holds back the status until then. Whether something was really checked, it cannot see.",
  "form.done.checked": "A section says how it was checked",
  "form.done.boxes": "All boxes are ticked",
  "form.done.code": "The code is merged and its build did not fail",
  "form.done.codeHint": "Only in projects with a repository",
  "form.done.other": "Not finished by the agent that did the work",
  "form.newOnly": "Only issues created from now on",
  "form.newOnlyHint": "Older issues are never marked or held back.",
  "form.newOnlySince":
    "It holds for issues created since {date}. When you require more, it starts again from now.",
  "form.save": "Save standard",
  "form.manage": "Only people who manage it can change a template with required sections.",
} as const;
