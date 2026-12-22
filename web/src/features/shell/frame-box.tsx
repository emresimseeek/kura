import { type ReactNode, useMemo, useState } from "react";
import { Actions } from "@/components/layout";
import { t } from "@/i18n";
import { persisted } from "@/lib/persisted";
import { TopBarContext } from "./top-bar";

export const sidebarOpen = persisted("sidebar", true);

interface FrameBoxProps {
  sidebar: ReactNode;
  /** The buttons that open and close the sidebar, at the start of the top bar. */
  menu: ReactNode;
  /** Before the buttons of the screen in the top bar. */
  tools?: ReactNode;
  /** Stands beside the content, such as the open issue. */
  aside?: ReactNode;
  children: ReactNode;
}

/**
 * Sidebar, top bar and content, without what the buttons do. The window is the surface of the
 * sidebar, and the content lies on it as a panel with the same free room on all sides.
 */
export function FrameBox({ sidebar, menu, tools, aside, children }: FrameBoxProps) {
  const open = sidebarOpen.use();
  const [breadcrumb, setBreadcrumb] = useState<HTMLElement | null>(null);
  const [actions, setActions] = useState<HTMLElement | null>(null);
  const slots = useMemo(() => ({ breadcrumb, actions }), [breadcrumb, actions]);
  return (
    <TopBarContext value={slots}>
      <div className="flex h-full gap-(--frame) bg-sidebar p-(--frame)">
        <a
          href="#content"
          className="sr-only z-50 bg-background px-3 py-2 focus:not-sr-only focus:absolute"
        >
          {t("common.nav.skip")}
        </a>
        {open && (
          // Its rows bring the free room at both sides along, so its ends lie on the panel and the window.
          <div className="-mx-(--frame) flex w-60 shrink-0 flex-col max-md:hidden">{sidebar}</div>
        )}
        <div className="panel content-area flex min-w-0 flex-1 flex-col">
          <header
            data-edges=""
            className="flex h-11 shrink-0 items-center gap-2 border-b px-(--gutter)"
          >
            {menu}
            <div ref={setBreadcrumb} className="flex min-w-0 flex-1 items-center" />
            {tools}
            <Actions ref={setActions} />
          </header>
          <main
            id="content"
            tabIndex={-1}
            // A column that never scrolls: the fixed parts of a screen, then its ScrollArea.
            className="relative flex min-h-0 flex-1 flex-col overflow-clip rounded-none outline-none"
          >
            {children}
          </main>
        </div>
        {aside}
      </div>
    </TopBarContext>
  );
}
