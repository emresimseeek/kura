import {
  Archive,
  ArchiveRestore,
  BadgeCheck,
  Copy,
  FilePlus,
  FolderInput,
  Globe,
  Link2,
  MoreHorizontal,
  PencilLine,
  Replace,
  Trash2,
  Undo2,
} from "lucide-react";
import { useState } from "react";
import { toast } from "sonner";
import { limits } from "@/api/limits";
import type { PageNode } from "@/api/types";
import {
  useConfirmPage,
  useDuplicatePage,
  usePage,
  useTrashPage,
  useUnconfirmPage,
  useUpdatePage,
} from "@/api/wiki";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { RemindDialog, RemindMenu } from "@/features/planning/remind";
import { type TextChange, useDraft } from "@/hooks/use-draft";
import { t } from "@/i18n";
import { errorMessage } from "@/lib/errors";
import { copyShortLink } from "@/lib/short-link";
import { MoveDialog } from "./move-dialog";
import { NewPageDialog } from "./new-page-dialog";
import { PublicPageDialog } from "./public-page-dialog";
import { ReplaceDialog } from "./replace-dialog";
import { useCanEdit, useOpenPage, useWiki } from "./space";

interface PageActionsProps {
  page: PageNode;
  /** The page on screen. Trashing it goes back to the start of the wiki. */
  current: boolean;
  size?: "icon-xs" | "icon-sm";
  className?: string;
}

/** The menu of a page, in the tree and on the page itself. Readers can copy its link or be reminded of it. */
export function PageActions({ page, current, size = "icon-xs", className }: PageActionsProps) {
  const [dialog, setDialog] = useState<
    "new" | "move" | "replace" | "public" | "remind" | "archive" | "trash" | null
  >(null);
  const editable = useCanEdit(page);
  const wiki = useWiki();
  // What everybody can read is for those who manage the wiki to decide, and not in an archived project.
  const mayPublish = editable && wiki.canManage;
  const duplicate = useDuplicatePage();
  const update = useUpdatePage(page.id);
  const trash = useTrashPage();
  // Not in the menu, which is gone when the answer comes.
  const confirm = useConfirmPage(page.id);
  const unconfirm = useUnconfirmPage(page.id);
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
        <DropdownMenuContent align="end" className="w-56">
          {editable && (
            <>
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
            </>
          )}
          <DropdownMenuItem
            onSelect={() => {
              void copyShortLink(`/p/${page.id}`).then((copied) => {
                if (copied) toast.success(t("issues.action.linkCopied"));
                else toast.error(t("common.copyFailed"));
              });
            }}
          >
            <Link2 aria-hidden="true" />
            {t("issues.action.copyLink")}
          </DropdownMenuItem>
          {mayPublish && (
            <DropdownMenuItem onSelect={() => setDialog("public")}>
              <Globe aria-hidden="true" />
              {t("wiki.public.page.open")}
            </DropdownMenuItem>
          )}
          <RemindMenu about={{ kind: "page", id: page.id }} onOther={() => setDialog("remind")} />
          {editable && (
            <>
              <DropdownMenuSeparator />
              {current && (
                <ConfirmItems
                  pageId={page.id}
                  onConfirm={(revision) =>
                    confirm.mutate(revision, {
                      onError: (error) =>
                        toast.error(errorMessage(error, { stale: t("wiki.state.stale") })),
                    })
                  }
                  onUnconfirm={() => unconfirm.mutate()}
                />
              )}
              <DropdownMenuItem onSelect={() => setDialog("replace")}>
                <Replace aria-hidden="true" />
                {t("wiki.state.replacedBy")}
              </DropdownMenuItem>
              {page.state === "published" && (
                <DropdownMenuItem onSelect={() => update.mutate({ state: "draft" })}>
                  <PencilLine aria-hidden="true" />
                  {t("wiki.page.makeDraft")}
                </DropdownMenuItem>
              )}
              <DropdownMenuItem
                onSelect={() =>
                  archived ? update.mutate({ archived: false }) : setDialog("archive")
                }
              >
                {archived ? <ArchiveRestore aria-hidden="true" /> : <Archive aria-hidden="true" />}
                {t(archived ? "wiki.page.unarchive" : "wiki.page.archive")}
              </DropdownMenuItem>
              <DropdownMenuSeparator />
              <DropdownMenuItem variant="destructive" onSelect={() => setDialog("trash")}>
                <Trash2 aria-hidden="true" />
                {t("wiki.page.trash")}
              </DropdownMenuItem>
            </>
          )}
        </DropdownMenuContent>
      </DropdownMenu>
      <NewPageDialog parentId={dialog === "new" ? page.id : null} onClose={close} />
      <MoveDialog page={dialog === "move" ? page : null} onClose={close} />
      <ReplaceDialog page={dialog === "replace" ? page : null} onClose={close} />
      <PublicPageDialog page={dialog === "public" ? page : null} onClose={close} />
      <RemindDialog
        about={{ kind: "page", id: page.id }}
        open={dialog === "remind"}
        onOpenChange={close}
      />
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

/**
 * Saying that the page is right, about the version on screen. Unsaved text belongs to no version, so it
 * has to be saved or discarded first.
 */
function ConfirmItems({
  pageId,
  onConfirm,
  onUnconfirm,
}: {
  pageId: string;
  onConfirm: (revision: number) => void;
  onUnconfirm: () => void;
}) {
  const { data: page } = usePage(pageId);
  const [unsaved] = useDraft<TextChange>(`page.${pageId}`);
  if (!page) return null;
  return (
    <>
      {(!page.confirmed || page.confirmed.changed) && (
        <DropdownMenuItem disabled={unsaved !== null} onSelect={() => onConfirm(page.revision)}>
          <BadgeCheck aria-hidden="true" />
          {t("wiki.state.confirm")}
        </DropdownMenuItem>
      )}
      {page.confirmed && (
        <DropdownMenuItem onSelect={onUnconfirm}>
          <Undo2 aria-hidden="true" />
          {t("wiki.state.unconfirm")}
        </DropdownMenuItem>
      )}
    </>
  );
}
