import { useLocation } from "@tanstack/react-router";
import { PanelLeft } from "lucide-react";
import { type ReactNode, useEffect, useMemo, useState } from "react";
import { IconButton } from "@/components/icon-button";
import { Actions } from "@/components/layout";
import { Button } from "@/components/ui/button";
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from "@/components/ui/sheet";
import { RunningTimer } from "@/features/issue-extras/running-timer";
import { useShortcut } from "@/hooks/use-shortcut";
import { t } from "@/i18n";
import { persisted } from "@/lib/persisted";
import { ShortcutList, serveShortcuts } from "./shortcut-list";
import { TopBarContext } from "./top-bar";

const sidebarOpen = persisted("sidebar", true);

interface FrameProps {
  sidebar: ReactNode;
  /** Stands beside the content, such as the open issue. */
  aside?: ReactNode;
  /** Only a picture of the frame, before anybody is known to be signed in. */
  loading?: boolean;
  children: ReactNode;
}

/**
 * Sidebar, top bar and content. The workspace and the settings both use it. The window is the surface
 * of the sidebar, and the content lies on it as a panel with the same free room on all sides.
 */
export function Frame({ sidebar, aside, loading = false, children }: FrameProps) {
  const open = sidebarOpen.use();
  // Pinned filters of the same screen differ in their filters only.
  const path = useLocation({
    select: ({ pathname, search }) => `${pathname}?${"filters" in search ? search.filters : ""}`,
  });
  // The drawer belongs to the path it was opened on, so following a link closes it.
  const [drawerPath, setDrawerPath] = useState<string | null>(null);
  const [breadcrumb, setBreadcrumb] = useState<HTMLElement | null>(null);
  const [actions, setActions] = useState<HTMLElement | null>(null);
  const slots = useMemo(() => ({ breadcrumb, actions }), [breadcrumb, actions]);
  const toggle = () => sidebarOpen.set(!open);

  const [listing, setListing] = useState(false);
  useEffect(() => serveShortcuts(() => setListing(true)), []);

  useShortcut("sidebar", toggle);
  useShortcut("shortcuts", () => setListing(true));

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
        <Sheet
          open={drawerPath === path}
          onOpenChange={(next) => setDrawerPath(next ? path : null)}
        >
          <SheetContent side="left" showCloseButton={false} className="w-72 gap-0 bg-sidebar p-0">
            <SheetHeader className="sr-only">
              <SheetTitle>{t("common.nav.main")}</SheetTitle>
              <SheetDescription>{t("common.nav.main")}</SheetDescription>
            </SheetHeader>
            {sidebar}
          </SheetContent>
        </Sheet>
        <div className="panel content-area flex min-w-0 flex-1 flex-col">
          <header
            data-edges=""
            className="flex h-11 shrink-0 items-center gap-2 border-b px-(--gutter)"
          >
            <Button
              variant="ghost"
              size="icon-sm"
              edge="start"
              className="md:hidden"
              aria-label={t("common.nav.openSidebar")}
              onClick={() => setDrawerPath(path)}
            >
              <PanelLeft aria-hidden="true" />
            </Button>
            <IconButton
              edge="start"
              className="max-md:hidden"
              label={t(open ? "common.nav.closeSidebar" : "common.nav.openSidebar")}
              shortcut="sidebar"
              onClick={toggle}
            >
              <PanelLeft aria-hidden="true" />
            </IconButton>
            <div ref={setBreadcrumb} className="flex min-w-0 flex-1 items-center" />
            {!loading && <RunningTimer />}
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
      <ShortcutList open={listing} onOpenChange={setListing} />
    </TopBarContext>
  );
}
