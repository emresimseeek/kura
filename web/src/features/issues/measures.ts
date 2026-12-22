// The outer form of rows and cards. The real ones and those that stand while they load share it.

/** The height of a row in pixels. Fingers need more room than a pointer. */
export const rowHeight = window.matchMedia("(pointer: coarse)").matches ? 44 : 36;

export const issueRowClass =
  "flex h-9 items-center gap-4 border-b px-(--gutter) pointer-coarse:h-11";
/** What stands on the left of a row, up to the title. */
export const rowLeadClass = "flex min-w-0 flex-1 items-center gap-2";
export const rowKeyClass = "min-w-16 shrink-0 @max-xl:hidden";
export const rowDueClass = "w-22 justify-end @max-xl:hidden";

/** An issue that waits for the person, with what is said about it in a second line. */
export const needRowClass = "flex items-center gap-2 px-(--gutter) py-2 @max-xl:flex-wrap";

/** On touch a button of 28 px in such a row answers to 44, and an answer of 32 px with 12 between them too. */
export const touchRowClass =
  "pointer-coarse:[&>button]:relative pointer-coarse:[&>button]:after:absolute pointer-coarse:[&>button]:after:inset-x-0 pointer-coarse:[&>button]:after:-inset-y-2";
export const touchAnswerClass =
  "pointer-coarse:[&>button]:relative pointer-coarse:[&>button]:after:absolute pointer-coarse:[&>button]:after:inset-x-0 pointer-coarse:[&>button]:after:-inset-y-1.5";

/** The usual height of a card in pixels, used until it is measured. */
export const cardHeight = 98;

export const issueCardClass = "grid gap-2 rounded-lg border bg-card p-3";
export const cardHeadClass = "flex h-5 items-center gap-2";

/** The groups of facts beside an issue. */
export const factsClass = "grid grid-cols-1 content-start gap-4";
/** Two columns where the facts stand above the text and there is room, one beside it. */
export const factGroupClass = "grid grid-cols-1 gap-x-8 gap-y-0.5 @lg:grid-cols-2 @4xl:grid-cols-1";
export const factClass = "flex min-h-8 items-start gap-2";
export const factLabelClass = "w-28 shrink-0 truncate pt-1.5 text-muted-foreground";
/** Beside another screen, as wide as its content needs for a gutter of 24 px, and its own lines. */
export const issuePanelClass =
  "panel content-area fixed top-(--frame) bottom-[calc(var(--frame-end)+var(--line))] right-(--frame) z-40 flex w-full flex-col shadow-lg focus-visible:ring-0 md:w-[calc(36rem+2px)] min-[1420px]:static min-[1420px]:z-auto min-[1420px]:shrink-0 min-[1420px]:shadow-none";
export const issuePanelHeadClass = "flex h-11 shrink-0 items-center gap-2 border-b px-(--gutter)";
