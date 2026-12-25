import { Link, useNavigate } from "@tanstack/react-router";
import { ChevronsUpDown, Plus, Settings } from "lucide-react";
import { useState } from "react";
import { useUnreadCounts } from "@/api/notifications";
import { useCanCreateWorkspace, useWorkspaces } from "@/api/workspaces";
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import { CreateWorkspaceDialog } from "./create-dialogs";
import { navItem } from "./nav-item";
import { useWorkspace } from "./scope";

export function WorkspaceSwitcher() {
  const navigate = useNavigate();
  const current = useWorkspace();
  const workspaces = useWorkspaces();
  const { byWorkspace } = useUnreadCounts();
  const canCreate = useCanCreateWorkspace();
  const [creating, setCreating] = useState(false);

  const list = workspaces.data ?? [];
  const unreadElsewhere = list.reduce(
    (sum, workspace) => sum + (workspace.id === current.id ? 0 : (byWorkspace[workspace.id] ?? 0)),
    0,
  );
  const triggerLabel =
    unreadElsewhere > 0
      ? `${t("common.workspace.switch")}: ${current.name}, ${t("common.workspace.unreadElsewhere", { count: unreadElsewhere })}`
      : `${t("common.workspace.switch")}: ${current.name}`;

  return (
    <>
      <DropdownMenu>
        <DropdownMenuTrigger aria-label={triggerLabel} className={cn(navItem, "text-foreground")}>
          <span
            aria-hidden="true"
            className="flex size-5 shrink-0 items-center justify-center rounded-sm bg-foreground/10 font-semibold text-xs"
          >
            {current.name.slice(0, 1).toLocaleUpperCase()}
          </span>
          <span className="truncate font-medium">{current.name}</span>
          {unreadElsewhere > 0 && (
            <span aria-hidden="true" className="ml-auto size-2 shrink-0 rounded-full bg-primary" />
          )}
          <ChevronsUpDown
            aria-hidden="true"
            className={cn("size-3.5! text-muted-foreground", unreadElsewhere === 0 && "ml-auto")}
          />
        </DropdownMenuTrigger>
        <DropdownMenuContent align="start" className="w-60">
          <DropdownMenuLabel>{t("common.workspace.switch")}</DropdownMenuLabel>
          {list.map((workspace) => {
            const isCurrent = workspace.id === current.id;
            const count = isCurrent ? 0 : (byWorkspace[workspace.id] ?? 0);
            const itemLabel =
              count > 0 ? `${workspace.name}, ${t("common.nav.unread", { count })}` : undefined;
            return (
              <DropdownMenuCheckboxItem
                key={workspace.id}
                checked={isCurrent}
                aria-label={itemLabel}
                onSelect={() => void navigate({ to: "/w/$slug", params: { slug: workspace.slug } })}
              >
                <span className="truncate">{workspace.name}</span>
                {count > 0 && (
                  <span
                    aria-hidden="true"
                    className="ml-auto text-muted-foreground text-xs tabular-nums"
                  >
                    {count > 99 ? "99+" : count}
                  </span>
                )}
              </DropdownMenuCheckboxItem>
            );
          })}
          <DropdownMenuSeparator />
          <DropdownMenuItem asChild>
            <Link to="/settings/w/$slug/general" params={{ slug: current.slug }}>
              <Settings aria-hidden="true" />
              {t("common.workspace.settings")}
            </Link>
          </DropdownMenuItem>
          {canCreate && (
            <DropdownMenuItem onSelect={() => setCreating(true)}>
              <Plus aria-hidden="true" />
              {t("common.workspace.new")}
            </DropdownMenuItem>
          )}
        </DropdownMenuContent>
      </DropdownMenu>
      <CreateWorkspaceDialog open={creating} onOpenChange={setCreating} />
    </>
  );
}
