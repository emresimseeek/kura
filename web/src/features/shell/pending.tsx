import { useLocation, useRouter, useSearch } from "@tanstack/react-router";
import { PanelLeft, SquarePen } from "lucide-react";
import { type ComponentType, use } from "react";
import { markedAccount } from "@/api/session";
import { canWriteWorkspace } from "@/api/workspaces";
import { Allowed } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { Spinner } from "@/components/ui/spinner";
import { IssuePanelSkeleton } from "@/features/issues/skeletons";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import { useRegisterPendingScreen } from "./activity-bar";
import { FrameBox, sidebarOpen } from "./frame-box";
import { useKnownWorkspace } from "./scope";
import { LoadingContext, noTopBar, TopBarContext } from "./top-bar";

declare module "@tanstack/react-router" {
  interface StaticDataRouteOption {
    /** How the screen of this address looks while it loads. */
    skeleton?: ComponentType;
    /** How the sidebar beside this screen and those below it looks while it loads. */
    sidebar?: ComponentType;
  }
}

/**
 * The screen of the address while it loads, whatever it waits for: the session, its code, the
 * workspace or the project. It brings the sidebar and the top bar along where they are not there yet.
 */
export function PendingScreen() {
  useRegisterPendingScreen();
  const router = useRouter();
  const path = useLocation({ select: (location) => location.pathname });
  const { issue } = useSearch({ strict: false });
  const workspace = useKnownWorkspace();
  const open = sidebarOpen.use();
  const framed = use(TopBarContext) !== noTopBar;
  const [routes] = router.getMatchedRoutes(path);
  const last = <Key extends "skeleton" | "sidebar">(key: Key) =>
    routes.findLast((route) => route.options.staticData?.[key])?.options.staticData?.[key];
  const Screen = last("skeleton");
  const Sidebar = last("sidebar");

  // Without a known session it may as well be the sign-in that opens.
  if (!Screen || (Sidebar && !framed && !markedAccount())) {
    return (
      <div className="flex min-h-40 items-center justify-center">
        <Spinner className="text-muted-foreground" />
      </div>
    );
  }
  return (
    <LoadingContext value={true}>
      <p role="status" className="sr-only">
        {t("common.loading")}
      </p>
      {/* Only a picture of the screen. What can be used comes with the screen itself. */}
      <div inert aria-hidden="true" className="contents">
        {Sidebar && !framed ? (
          <FrameBox
            sidebar={<Sidebar />}
            menu={
              <>
                <Button variant="ghost" size="icon-sm" edge="start">
                  <PanelLeft aria-hidden="true" />
                </Button>
                {path.startsWith("/w/") && (
                  <span className={cn("contents", open && "md:hidden")}>
                    <Allowed when={workspace && canWriteWorkspace(workspace)}>
                      <Button variant="ghost" size="icon-sm">
                        <SquarePen aria-hidden="true" />
                      </Button>
                    </Allowed>
                  </span>
                )}
              </>
            }
            aside={issue && <IssuePanelSkeleton issueRef={issue} exit={false} />}
          >
            <Screen />
          </FrameBox>
        ) : (
          <Screen />
        )}
      </div>
    </LoadingContext>
  );
}
