import { useLocation } from "@tanstack/react-router";
import { PanelLeft, SquarePen } from "lucide-react";
import { type ReactNode, useEffect, useState } from "react";
import { IconButton } from "@/components/icon-button";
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
import { cn } from "@/lib/utils";
import { ActivityBar, useActivityBusy } from "./activity-bar";
import { FrameBox, sidebarOpen, sidebarSurface } from "./frame-box";
import { ShortcutList, serveShortcuts } from "./shortcut-list";

interface FrameProps {
  sidebar: ReactNode;
  /** The sidebar has a button for it. While it is hidden, that button stands beside the one that opens it. */
  onNewIssue?: () => void;
  /** Stands beside the content, such as the open issue. */
  aside?: ReactNode;
  children: ReactNode;
}

/** What lies around every screen. The workspace and the settings both use it. */
export function Frame({ sidebar, onNewIssue, aside, children }: FrameProps) {
  const open = sidebarOpen.use();
  const busy = useActivityBusy();
  // Pinned filters of the same screen differ in their filters only.
  const path = useLocation({
    select: ({ pathname, search }) => `${pathname}?${"filters" in search ? search.filters : ""}`,
  });
  // The drawer belongs to the path it was opened on, so following a link closes it.
  const [drawerPath, setDrawerPath] = useState<string | null>(null);
  const toggle = () => sidebarOpen.set(!open);

  const [listing, setListing] = useState(false);
  useEffect(() => serveShortcuts(() => setListing(true)), []);

  useShortcut("sidebar", toggle);
  useShortcut("shortcuts", () => setListing(true));

  return (
    <>
      <FrameBox
        sidebar={sidebar}
        menu={
          <>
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
            {onNewIssue && (
              <IconButton
                className={cn(open && "md:hidden")}
                label={t("common.palette.newIssue")}
                shortcut="newIssue"
                onClick={onNewIssue}
              >
                <SquarePen aria-hidden="true" />
              </IconButton>
            )}
          </>
        }
        tools={<RunningTimer />}
        aside={aside}
        busy={busy}
        bar={<ActivityBar busy={busy} />}
      >
        {children}
      </FrameBox>
      <Sheet open={drawerPath === path} onOpenChange={(next) => setDrawerPath(next ? path : null)}>
        <SheetContent
          {...sidebarSurface}
          side="left"
          showCloseButton={false}
          className={cn(sidebarSurface.className, "w-72 gap-0 bg-sidebar p-0")}
        >
          <SheetHeader className="sr-only">
            <SheetTitle>{t("common.nav.main")}</SheetTitle>
            <SheetDescription>{t("common.nav.main")}</SheetDescription>
          </SheetHeader>
          {sidebar}
        </SheetContent>
      </Sheet>
      <ShortcutList open={listing} onOpenChange={setListing} />
    </>
  );
}
