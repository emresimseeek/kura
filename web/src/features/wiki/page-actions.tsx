import {
  Archive,
  ArchiveRestore,
  Copy,
  FilePlus,
  FolderInput,
  MoreHorizontal,
  PencilLine,
  Trash2,
} from "lucide-react";
import { useState } from "react";
import { limits } from "@/api/limits";
import type { PageNode } from "@/api/types";
import { useDuplicatePage, useTrashPage, useUpdatePage } from "@/api/wiki";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { t } from "@/i18n";
import { MoveDialog } from "./move-dialog";
import { NewPageDialog } from "./new-page-dialog";
import { useOpenPage } from "./space";

interface PageActionsProps {
  page: PageNode;
  /** The page on screen. Trashing it goes back to the start of the wiki. */
  current: boolean;
  size?: "icon-xs" | "icon-sm";
  className?: string;
}

/** The menu of a page, in the tree and on the page itself. Only for writers. */
export function PageActions({ page, current, size = "icon-xs", className }: PageActionsProps) {
  const [dialog, setDialog] = useState<"new" | "move" | "archive" | "trash" | null>(null);
  const duplicate = useDuplicatePage();
  const update = useUpdatePage(page.id);
  const trash = useTrashPage();
  const openPage = useOpenPage();
  const close = () => setDialog(null);
  const archived = page.archived_at !== null;

  return (
    <>
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button
            variant="ghost"
            size={size}
            className={className}
            aria-label={t("wiki.page.actions", { title: page.title })}
          >
            <MoreHorizontal aria-hidden="true" />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end" className="w-48">
          <DropdownMenuItem onSelect={() => setDialog("new")}>
            <FilePlus aria-hidden="true" />
            {t("wiki.page.addBelow")}
          </DropdownMenuItem>
          <DropdownMenuItem onSelect={() => setDialog("move")}>
            <FolderInput aria-hidden="true" />
            {t("wiki.move.open")}
          </DropdownMenuItem>
          <DropdownMenuItem
            onSelect={() =>
              duplicate.mutate(
                {
                  id: page.id,
                  title: (title) => t("wiki.page.copyOf", { title }).slice(0, limits.title),
                },
                { onSuccess: (copy) => openPage(copy.id) },
              )
            }
          >
            <Copy aria-hidden="true" />
            {t("wiki.page.duplicate")}
          </DropdownMenuItem>
          <DropdownMenuSeparator />
          {page.state === "published" && (
            <DropdownMenuItem onSelect={() => update.mutate({ state: "draft" })}>
              <PencilLine aria-hidden="true" />
              {t("wiki.page.makeDraft")}
            </DropdownMenuItem>
          )}
          <DropdownMenuItem
            onSelect={() => (archived ? update.mutate({ archived: false }) : setDialog("archive"))}
          >
            {archived ? <ArchiveRestore aria-hidden="true" /> : <Archive aria-hidden="true" />}
            {t(archived ? "wiki.page.unarchive" : "wiki.page.archive")}
          </DropdownMenuItem>
          <DropdownMenuSeparator />
          <DropdownMenuItem variant="destructive" onSelect={() => setDialog("trash")}>
            <Trash2 aria-hidden="true" />
            {t("wiki.page.trash")}
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
      <NewPageDialog parentId={dialog === "new" ? page.id : null} onClose={close} />
      <MoveDialog page={dialog === "move" ? page : null} onClose={close} />
      <ConfirmDialog
        open={dialog === "archive"}
        onOpenChange={close}
        destructive={false}
        title={t("wiki.page.archiveTitle", { title: page.title })}
        description={t("wiki.page.archiveDescription")}
        confirmLabel={t("wiki.page.archive")}
        onConfirm={() => update.mutateAsync({ archived: true })}
      />
      <ConfirmDialog
        open={dialog === "trash"}
        onOpenChange={close}
        title={t("wiki.page.trashTitle", { title: page.title })}
        description={t("wiki.page.trashDescription")}
        confirmLabel={t("wiki.page.trash")}
        onConfirm={async () => {
          await trash.mutateAsync(page.id);
          if (current) openPage();
        }}
      />
    </>
  );
}
