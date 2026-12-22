import { Archive, ArchiveRestore, ArrowDown, ArrowUp, Pencil, Trash2, Undo2 } from "lucide-react";
import { useState } from "react";
import { useReorder, useSaveRelease } from "@/api/planning";
import type { Release, ReleaseState } from "@/api/types";
import { RowMenu } from "@/components/row-menu";
import { DropdownMenuItem, DropdownMenuSeparator } from "@/components/ui/dropdown-menu";
import { useProject } from "@/features/shell";
import { t } from "@/i18n";
import { DeleteReleaseDialog, ReleaseDialog } from "./release-dialogs";

/** What can be done with a release besides releasing it. The same in the table and on its page. */
export function ReleaseMenu({
  release,
  releases,
  onDeleted,
  className,
}: {
  release: Release;
  /** All of the project, in their own order. */
  releases: Release[];
  onDeleted?: () => unknown;
  className?: string;
}) {
  const project = useProject();
  const save = useSaveRelease(project.workspace_id, project.id);
  const reorder = useReorder(project.workspace_id, project.id, "releases");
  const [open, setOpen] = useState<"edit" | "delete" | null>(null);
  const close = () => setOpen(null);
  const setState = (state: ReleaseState) => save.mutate({ id: release.id, input: { state } });

  // The order only decides between planned releases with the same date, or without one.
  const equals = releases.filter(
    (item) => item.state === "planned" && item.release_date === release.release_date,
  );
  const place = equals.findIndex((item) => item.id === release.id);
  const before = equals[place - 1];
  const after = place < 0 ? undefined : equals[place + 1];
  const moveUp = () => {
    const above = releases[releases.findIndex((item) => item.id === before?.id) - 1];
    reorder.mutate({ id: release.id, afterId: above?.id ?? "" });
  };

  return (
    <>
      <RowMenu label={t("common.actionsFor", { name: release.name })} className={className}>
        <DropdownMenuItem onSelect={() => setOpen("edit")}>
          <Pencil aria-hidden="true" />
          {t("common.edit")}
        </DropdownMenuItem>
        {before && (
          <DropdownMenuItem onSelect={moveUp}>
            <ArrowUp aria-hidden="true" />
            {t("planning.release.up")}
          </DropdownMenuItem>
        )}
        {after && (
          <DropdownMenuItem onSelect={() => reorder.mutate({ id: release.id, afterId: after.id })}>
            <ArrowDown aria-hidden="true" />
            {t("planning.release.down")}
          </DropdownMenuItem>
        )}
        {release.state === "released" && (
          <DropdownMenuItem onSelect={() => setState("planned")}>
            <Undo2 aria-hidden="true" />
            {t("planning.release.replan")}
          </DropdownMenuItem>
        )}
        {release.state === "archived" ? (
          <DropdownMenuItem
            onSelect={() => setState(release.released_at === null ? "planned" : "released")}
          >
            <ArchiveRestore aria-hidden="true" />
            {t("planning.release.restore")}
          </DropdownMenuItem>
        ) : (
          <DropdownMenuItem onSelect={() => setState("archived")}>
            <Archive aria-hidden="true" />
            {t("planning.release.archive")}
          </DropdownMenuItem>
        )}
        <DropdownMenuSeparator />
        <DropdownMenuItem variant="destructive" onSelect={() => setOpen("delete")}>
          <Trash2 aria-hidden="true" />
          {t("common.delete")}
        </DropdownMenuItem>
      </RowMenu>
      {open === "edit" && <ReleaseDialog release={release} onClose={close} />}
      {open === "delete" && (
        <DeleteReleaseDialog release={release} onDeleted={onDeleted} onClose={close} />
      )}
    </>
  );
}
