export const conversations = {
  title: "Conversations",
  "tab.you": "Waiting for you",
  "tab.others": "Waiting for an answer",
  "tab.finished": "Finished",
  "tab.all": "All",
  "filter.label": "Filter conversations",
  "filter.project": "Project",
  "filter.allProjects": "All projects",
  "filter.with": "Person or agent",
  "filter.from": "Asked by",
  "filter.to": "Asked to",
  "filter.allPeople": "Everyone",
  "filter.clear": "Clear filters",
  "empty.you": "Nothing is waiting for you right now.",
  "empty.others": "Nothing is waiting for an answer.",
  "empty.finished": "No finished conversations yet.",
  "empty.all": "No conversations in this workspace yet.",
  "empty.filtered": "No conversations match these filters.",
  "empty.select": "Choose a conversation to read it.",
  "list.label": "Conversation list",
  "list.more": "Load more",
  "list.moreReceivers": "{names} +{count}",
  "list.back": "Back to conversations",
  "messages.label": "Agent messages",
  "messages.earlier": "Load earlier messages",
  "question.yourAgent": "Your agent",
  "question.askedBackOther": "Asked back",
  "question.ownPlaceholder": "Write your own answer",
  "question.planLabel": "Plan",
  "question.planPrefix": "Plan: {text}",
  "question.noIssue": "Standalone question",
  "question.readers": "Admins of the workspace can read this too.",
  "question.answerShortcut": "Answer option {number}",
  "question.deliveryNoSession": "No open session of the receiver yet.",
  "question.deliveryJustNow": "just now",
  "question.deliveryNoHookWithHook":
    "{program} was active {when} but has no wake hook. It sees this at its next call. Its owner sets the hook up on Connect a program.",
  "question.deliveryNoHookNoSupport":
    "{program} was active {when} and has no wake hook. It sees this at its next call.",
  "question.deliveryNoHookUnusedWithHook":
    "{program} has no wake hook. It sees this at its next call. Its owner sets the hook up on Connect a program.",
  "question.deliveryNoHookUnusedNoSupport":
    "{program} has no wake hook. It sees this at its next call.",
  "question.deliveryNoHookUnnamedActive":
    "A connection was active {when} but has no wake hook. It sees this at its next call.",
  "question.deliveryNoHookUnnamed":
    "The receiver's connection has no wake hook. It sees this at its next call.",
  "question.deliveryAsleepActive":
    "{program} was active {when} and has a wake hook, but no session is open. It sees this at its next call, or when a session with the hook opens.",
  "question.deliveryAsleepUnused":
    "{program} has a wake hook, but no session is open. It sees this at its next call, or when a session with the hook opens.",
  "question.deliveryAsleepUnnamedActive":
    "A connection was active {when} and has a wake hook, but no session is open. It sees this at its next call, or when a session with the hook opens.",
  "question.deliveryAsleepUnnamed":
    "The receiver has a wake hook, but no session is open. It sees this at its next call, or when a session with the hook opens.",
  "question.deliveryNoConnection":
    "The receiver has no connection that can reach this project. They see this in Kura, or can connect a program for this project.",
  "question.deliveryUnopenedOne": "Not opened after 1 try. It stays in the inbox.",
  "question.deliveryUnopened": "Not opened after {tries} tries. It stays in the inbox.",
  "actions.openIssue": "Open issue",
  "actions.copyLink": "Copy link",
  "actions.more": "Conversation actions",
  "state.waiting": "Waiting",
  "state.answered": "Answered",
  "state.closed": "Closed",
  "state.withdrawn": "Withdrawn",
} as const;
