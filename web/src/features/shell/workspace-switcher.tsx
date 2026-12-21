import { Link, useNavigate } from "@tanstack/react-router";
import { ChevronsUpDown, Plus, Settings } from "lucide-react";
import { useState } from "react";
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
  const canCreate = useCanCreateWorkspace();
  const [creating, setCreating] = useState(false);

  return (
    <>
      <DropdownMenu>
        <DropdownMenuTrigger
          aria-label={`${t("common.workspace.switch")}: ${current.name}`}
          className={cn(navItem, "text-foreground")}
        >
          <span
            aria-hidden="true"
            className="flex size-5 shrink-0 items-center justify-center rounded-sm bg-foreground/10 font-semibold text-xs"
          >
            {current.name.slice(0, 1).toLocaleUpperCase()}
          </span>
          <span className="truncate font-medium">{current.name}</span>
          <ChevronsUpDown aria-hidden="true" className="ml-auto size-3.5! text-muted-foreground" />
        </DropdownMenuTrigger>
        <DropdownMenuContent align="start" className="w-60">
          <DropdownMenuLabel>{t("common.workspace.switch")}</DropdownMenuLabel>
          {(workspaces.data ?? []).map((workspace) => (
            <DropdownMenuCheckboxItem
              key={workspace.id}
              checked={workspace.id === current.id}
              onSelect={() => void navigate({ to: "/w/$slug", params: { slug: workspace.slug } })}
            >
              <span className="truncate">{workspace.name}</span>
            </DropdownMenuCheckboxItem>
          ))}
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
