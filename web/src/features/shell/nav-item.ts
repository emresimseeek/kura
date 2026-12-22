import { cn } from "@/lib/utils";

/** The look of one row in a sidebar. The router marks the open page with data-status. */
export const navItem =
  "flex h-8 w-full min-w-0 items-center gap-2 rounded-md px-2 text-muted-foreground outline-none transition-colors hover:bg-sidebar-accent hover:text-foreground active:bg-foreground/10 focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset data-[status=active]:bg-sidebar-accent data-[status=active]:font-medium data-[status=active]:text-foreground [&>svg]:size-4 [&>svg]:shrink-0";

/** The row of a screen that a pinned filter can open. Only one row in the sidebar has a fill. */
export const besidePin = (isPinOpen: boolean) =>
  cn(navItem, isPinOpen && "data-[status=active]:bg-transparent");
