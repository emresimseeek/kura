import { t } from "@/i18n";

/* What the wiki and its skeletons share. */

/** The name of a wiki, as in the sidebar. */
export const wikiName = (inProject: boolean) =>
  t(inProject ? "common.nav.wiki" : "common.nav.workspaceWiki");

/** The list of pages. Beside a page on a wide screen, alone on a phone. */
export const treeColumnClass = (withPage: boolean) =>
  `flex w-[calc(14rem+2*var(--gutter))] shrink-0 flex-col border-r ${
    withPage ? "max-lg:hidden" : "max-lg:w-full max-lg:border-r-0"
  }`;
export const pageColumnClass = (withPage: boolean) =>
  `flex min-w-0 flex-1 flex-col ${withPage ? "" : "max-lg:hidden"}`;

export const treeHeadClass = "flex h-9 shrink-0 items-center gap-2 border-b px-(--gutter)";
export const treeNavClass = "flex grow flex-col px-(--gutter) py-2 *:[--gutter:0px]";
/** The arrows stand on the edge, the fill of the open page 8 px outside. */
export const treeListClass = "-mx-2 grid grid-cols-1 gap-px";
export const treeRowClass = "flex h-8 items-center rounded-md px-1";
export const treeNameClass = "ml-1 flex h-full min-w-0 flex-1 items-center gap-2 rounded-md";
export const treeOptionsClass = "grid shrink-0 gap-2 border-t px-(--gutter) py-2";

/** Who changed a page last, below its title. */
export const statusLineClass = "mb-2 grid grid-cols-1 gap-2 border-transparent border-b py-2";
export const statusTextClass = "flex h-8 min-w-0 items-center gap-2 text-muted-foreground text-xs";
/** What is said about the page. On a narrow screen it goes on below, two lines in the same height. */
export const statusWrapClass =
  "gap-x-4 @max-xl:h-auto @max-xl:min-h-8 @max-xl:flex-wrap @max-xl:content-center @max-xl:gap-y-0";
/** Without its text the button of the list is as wide as the icons beside it. */
export const treeButtonClass = "lg:hidden @max-xl:w-7 @max-xl:px-0 @max-xl:[--pull:6px]";
