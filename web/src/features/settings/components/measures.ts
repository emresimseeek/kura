/* What the settings and their skeletons share. */

/** Things that count on the instance, in the order they are shown. */
export const counts = ["users", "agents", "workspaces", "projects", "issues", "pages"] as const;

/** What people can be told about. */
export const kinds = ["assigned", "mentioned", "commented", "status", "due"] as const;

export const switchRowClass = "flex items-start justify-between gap-4";
export const checkRowClass = "flex items-start gap-2";
/** As wide in every row, so that the roles of a list stand below each other. */
export const roleWidth = "w-28 shrink-0";

/** An entry of the log: when, who and what. In a narrow column what happened comes first. */
export const entryClass = "flex min-h-9 flex-wrap gap-x-3 py-2 @xl:flex-nowrap";
export const entryTimeClass =
  "order-2 shrink-0 text-muted-foreground tabular-nums @max-xl:text-xs @xl:order-none @xl:w-40";
export const entryActorClass =
  "order-3 flex min-w-0 items-start text-muted-foreground @max-xl:flex-1 @max-xl:text-xs @xl:order-none @xl:w-36 @xl:shrink-0 @xl:text-foreground";
export const entryTextClass = "min-w-0 @max-xl:w-full @xl:flex-1";

/** The choices of the look, each with a picture above its name. */
export const tileGrids = {
  mode: "grid-cols-3 @7xl:grid-cols-6",
  ground: "grid-cols-4 @7xl:grid-cols-8",
  accent: "grid-cols-2 @xl:grid-cols-7 @7xl:grid-cols-14",
  font: "grid-cols-3 @7xl:grid-cols-9",
  codeFont: "grid-cols-2 @xl:grid-cols-4 @7xl:grid-cols-6",
};
export const tileClass = "grid min-w-0 grid-cols-1 gap-1 rounded-lg border p-1";
export const accentTileClass =
  "grid-cols-[3.75rem_1fr] items-center gap-2 text-left @xl:grid-cols-1 @xl:gap-1 @xl:text-center";
export const tilePictureClass = "flex h-12 min-w-0 overflow-hidden rounded-md";
export const tileNameClass = "min-w-0 truncate text-xs leading-5";

/** Lines to copy. They break where they do not fit, or with codeLinesClass the box scrolls. */
export const codeClass = "rounded-lg border bg-muted/50 px-3 py-2 font-mono text-xs";
export const codeLinesClass =
  "overflow-x-auto overscroll-x-contain outline-none focus-visible:ring-2 focus-visible:ring-ring";
