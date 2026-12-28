import { type DragEvent, type ReactNode, useMemo, useState } from "react";
import { Actions } from "@/components/layout";
import { t } from "@/i18n";
import { persisted } from "@/lib/persisted";
import { cn } from "@/lib/utils";
import { TopBarContext } from "./top-bar";

export const sidebarOpen = persisted("sidebar", true);

/**
 * A sidebar is there to press, not to read: nothing in it can be marked, and a link or a picture that
 * is dragged leaves no ghost at the pointer. Moving pages and filters does not need the browser for it.
 */
export const sidebarSurface = {
  className: "select-none",
  onDragStart: (event: DragEvent) => event.preventDefault(),
};

interface FrameBoxProps {
  sidebar: ReactNode;
  /** The buttons that open and close the sidebar, at the start of the top bar. */
  menu: ReactNode;
  /** Before the buttons of the screen in the top bar. */
  tools?: ReactNode;
  /** Stands beside the content, such as the open issue. */
  aside?: ReactNode;
  /** Thin activity bar rendered at the top of the content area. */
  bar?: ReactNode;
  /** Marks the content area as busy for screen readers. */
  busy?: boolean;
  children: ReactNode;
}

/**
 * Sidebar, top bar and content, without what the buttons do. The window is the surface of the
 * sidebar, and the content lies on it as a panel with the same free room on all sides.
 */
export function FrameBox({ sidebar, menu, tools, aside, bar, busy, children }: FrameBoxProps) {
  const open = sidebarOpen.use();
  const [breadcrumb, setBreadcrumb] = useState<HTMLElement | null>(null);
  const [actions, setActions] = useState<HTMLElement | null>(null);
  const [howTo, setHowTo] = useState<HTMLElement | null>(null);
  const slots = useMemo(() => ({ breadcrumb, actions, howTo }), [breadcrumb, actions, howTo]);
  return (
    <TopBarContext value={slots}>
      <div className="flex h-full gap-(--frame) bg-sidebar p-(--frame) pb-(--frame-end)">
        <a
          href="#content"
          className="sr-only z-50 bg-background px-3 py-2 focus:not-sr-only focus:absolute focus-visible:ring-inset print:hidden"
        >
          {t("common.nav.skip")}
        </a>
        {open && (
          // Its rows bring the free room at both sides along, so its ends lie on the panel and the window.
          <div
            {...sidebarSurface}
            className={cn(
              sidebarSurface.className,
              "-mx-(--frame) flex w-60 shrink-0 flex-col max-md:hidden print:hidden",
            )}
          >
            {sidebar}
          </div>
        )}
        <div className="panel content-area flex min-w-0 flex-1 flex-col">
          <header
            data-edges=""
            // Narrow, a running timer leaves the title little room, so the parts stand closer.
            className="flex h-11 shrink-0 items-center gap-2 border-b px-(--gutter) @max-xl:has-data-[slot=running-timer]:gap-1 print:hidden"
          >
            {menu}
            <div ref={setBreadcrumb} className="flex min-w-0 flex-1 items-center gap-2" />
            {tools}
            <Actions ref={setActions} className="bar-buttons empty:hidden" />
          </header>
          <main
            id="content"
            tabIndex={-1}
            aria-busy={busy || undefined}
            // A column that never scrolls: the fixed parts of a screen, then its ScrollArea.
            className="relative flex min-h-0 flex-1 flex-col overflow-clip rounded-none outline-none"
          >
            {bar}
            {children}
          </main>
        </div>
        {aside}
        <div ref={setHowTo} className="contents" />
      </div>
    </TopBarContext>
  );
}
