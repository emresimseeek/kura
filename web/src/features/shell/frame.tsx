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
  children: ReactNode;
}

/** Sidebar, top bar and content. The workspace and the settings both use it. */
export function Frame({ sidebar, aside, children }: FrameProps) {
  const open = sidebarOpen.use();
  const path = useLocation({ select: (location) => location.pathname });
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
      <div className="flex h-full">
        <a
          href="#content"
          className="sr-only z-50 bg-background px-3 py-2 focus:not-sr-only focus:absolute"
        >
          {t("common.nav.skip")}
        </a>
        {open && (
          <div className="flex w-60 shrink-0 flex-col border-r bg-sidebar max-md:hidden">
            {sidebar}
          </div>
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
        <div className="content-area flex min-w-0 flex-1 flex-col">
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
            <RunningTimer />
            <Actions ref={setActions} />
          </header>
          <main
            id="content"
            tabIndex={-1}
            // Room below the last line, except where a screen fills the height and scrolls by itself.
            className="min-h-0 flex-1 overflow-y-auto outline-none not-has-[>.h-full]:pb-8"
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
