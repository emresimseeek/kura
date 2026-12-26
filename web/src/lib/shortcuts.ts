import { persisted } from "@/lib/persisted";
import { isApple, modKey } from "@/lib/platform";

interface Shortcut {
  /**
   * What to press: "c", "shift+x", "mod+k" (Cmd on a Mac, Ctrl elsewhere) or "g b" for one key after
   * the other. Signs such as "?" are written without shift.
   */
  keys: string;
  group: ShortcutGroup;
  /** Runs again and again while the key is held down. */
  repeat?: boolean;
}

export const shortcutGroups = [
  "general",
  "go",
  "issues",
  "dates",
  "inbox",
  "conversations",
  "writing",
] as const;
export type ShortcutGroup = (typeof shortcutGroups)[number];

/**
 * Every keyboard shortcut of the app, in the order of the list on "?". The name of each one is the
 * text "shortcuts.ID". Plain keys never work while someone types or in an open menu or dialog.
 * Combinations that browsers, systems and screen readers use, such as Alt with arrows, stay free.
 */
const catalog = {
  palette: { keys: "mod+k", group: "general" },
  shortcuts: { keys: "?", group: "general" },
  newIssue: { keys: "c", group: "general" },
  sidebar: { keys: "[", group: "general" },
  close: { keys: "escape", group: "general" },
  undo: { keys: "mod+z", group: "general" },

  goHome: { keys: "g h", group: "go" },
  goProjects: { keys: "g p", group: "go" },
  goInbox: { keys: "g i", group: "go" },
  goNeedsYou: { keys: "g n", group: "go" },
  goConversations: { keys: "g d", group: "go" },
  goMyIssues: { keys: "g m", group: "go" },
  goAllIssues: { keys: "g e", group: "go" },
  goActivity: { keys: "g a", group: "go" },
  goBoard: { keys: "g b", group: "go" },
  goList: { keys: "g l", group: "go" },
  goBacklog: { keys: "g k", group: "go" },
  goCalendar: { keys: "g c", group: "go" },
  goAgents: { keys: "g j", group: "go" },
  goTimeline: { keys: "g t", group: "go" },
  goSprints: { keys: "g s", group: "go" },
  goReleases: { keys: "g v", group: "go" },
  goReports: { keys: "g r", group: "go" },
  goWiki: { keys: "g w", group: "go" },

  next: { keys: "j", group: "issues", repeat: true },
  previous: { keys: "k", group: "issues", repeat: true },
  // The browser and the drag and drop library answer these two.
  open: { keys: "enter", group: "issues" },
  pickUp: { keys: "space", group: "issues" },
  select: { keys: "x", group: "issues" },
  editTitle: { keys: "e", group: "issues" },
  status: { keys: "s", group: "issues" },
  priority: { keys: "p", group: "issues" },
  assignee: { keys: "a", group: "issues" },
  labels: { keys: "l", group: "issues" },
  due: { keys: "d", group: "issues" },
  issueMenu: { keys: ".", group: "issues" },
  moveUp: { keys: "shift+up", group: "issues", repeat: true },
  moveDown: { keys: "shift+down", group: "issues", repeat: true },
  moveLeft: { keys: "shift+left", group: "issues" },
  moveRight: { keys: "shift+right", group: "issues" },

  showToday: { keys: "t", group: "dates" },
  monthView: { keys: "m", group: "dates" },
  weekView: { keys: "w", group: "dates" },
  // The days of the calendar answer this one.
  otherDay: { keys: "arrows", group: "dates" },
  // The bars of the calendar and the timeline answer these.
  moveDates: { keys: "shift+arrows", group: "dates" },
  moveDue: { keys: "alt+shift+arrows", group: "dates" },
  moveStart: { keys: "ctrl+shift+arrows", group: "dates" },

  nextNotification: { keys: "j", group: "inbox", repeat: true },
  previousNotification: { keys: "k", group: "inbox", repeat: true },
  toggleRead: { keys: "u", group: "inbox" },
  readAll: { keys: "shift+u", group: "inbox" },
  deleteNotification: { keys: "delete", group: "inbox" },

  nextConversation: { keys: "j", group: "conversations", repeat: true },
  previousConversation: { keys: "k", group: "conversations", repeat: true },
  answerOption1: { keys: "1", group: "conversations" },
  answerOption2: { keys: "2", group: "conversations" },
  answerOption3: { keys: "3", group: "conversations" },
  answerOption4: { keys: "4", group: "conversations" },

  save: { keys: "mod+s", group: "writing" },
  // Each form answers this one itself.
  submit: { keys: "mod+enter", group: "writing" },
  // And the editor those for selected text.
  bold: { keys: "mod+b", group: "writing" },
  italic: { keys: "mod+i", group: "writing" },
  underline: { keys: "mod+u", group: "writing" },
  strike: { keys: "mod+shift+s", group: "writing" },
  code: { keys: "mod+e", group: "writing" },
  link: { keys: "mod+k", group: "writing" },
} as const satisfies Record<string, Shortcut>;

export type ShortcutId = keyof typeof catalog;

export const shortcuts: Record<ShortcutId, Shortcut> = catalog;
export const shortcutIds = Object.keys(catalog) as ShortcutId[];

/**
 * Shortcuts of a single character get in the way of speech input and of some screen readers, so
 * the list on "?" can switch them off.
 */
export const characterKeys = persisted("character-keys", true);

/** Whether the shortcut is, or starts with, one character without Cmd or Ctrl. */
export function isCharacterKey(id: ShortcutId): boolean {
  return /^(shift\+)?.( |$)/.test(shortcuts[id].keys);
}

const names: Record<string, string> = {
  mod: modKey,
  shift: isApple ? "⇧" : "Shift",
  alt: isApple ? "⌥" : "Alt",
  ctrl: isApple ? "⌃" : "Ctrl",
  escape: "Esc",
  enter: "↵",
  delete: isApple ? "⌫" : "Del",
  up: "↑",
  down: "↓",
  left: "←",
  right: "→",
  arrows: "← →",
};

/** The keys as they are shown, one text for each press: ["⌘ K"] or ["G", "B"]. */
export function shownKeys(id: ShortcutId, space: string): string[] {
  const name = (key: string) => (key === "space" ? space : (names[key] ?? key.toUpperCase()));
  return shortcuts[id].keys.split(" ").map((press) => press.split("+").map(name).join(" "));
}

const ariaNames: Record<string, string> = {
  mod: isApple ? "Meta" : "Control",
  shift: "Shift",
  escape: "Escape",
  enter: "Enter",
  space: "Space",
  delete: "Delete",
  up: "ArrowUp",
  down: "ArrowDown",
  left: "ArrowLeft",
  right: "ArrowRight",
};

/** The value of aria-keyshortcuts, which has no way to write one key after the other. */
export function ariaKeys(id: ShortcutId): string | undefined {
  const { keys } = shortcuts[id];
  if (keys.includes(" ")) return undefined;
  return keys
    .split("+")
    .map((key) => ariaNames[key] ?? key.toUpperCase())
    .join("+");
}

const codes: Record<string, string> = {
  Escape: "escape",
  Enter: "enter",
  " ": "space",
  Delete: "delete",
  // The key a Mac calls "delete".
  Backspace: "delete",
  ArrowUp: "up",
  ArrowDown: "down",
  ArrowLeft: "left",
  ArrowRight: "right",
};

/** What was pressed, written as in the catalog. Null for a key that no shortcut can have. */
export function pressedKeys(event: KeyboardEvent): string | null {
  let key = event.key;
  let { altKey: alt, ctrlKey: control } = event;
  const named = codes[key];
  if (named) {
    key = named;
  } else {
    if (key.length !== 1) return null;
    // Other alphabets, and the dotless i, count as the Latin letter of the same key.
    if (key > "\x7f" && /^Key[A-Z]$/.test(event.code)) key = event.code.slice(3);
    key = key === "İ" ? "i" : key.toLowerCase();
  }
  const sign = !named && !/^[a-z0-9]$/.test(key);
  // Many keyboards need Option, or AltGr, which Windows reports as Ctrl and Alt, for a sign.
  if (sign && alt) {
    alt = false;
    control = false;
  }
  const mod = isApple ? event.metaKey : control;
  const other = isApple ? control : event.metaKey;
  if (alt || other) return null;
  return [mod && "mod", event.shiftKey && !sign && "shift", key].filter(Boolean).join("+");
}
