import { useState } from "react";
import { useAccount } from "@/api/account";
import { useFindUser } from "@/api/members";
import type { Comment } from "@/api/types";
import { usePageCommentChanges, usePageComments } from "@/api/wiki";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { Editor, Markdown } from "@/components/editor";
import { ErrorState, FormError } from "@/components/error-state";
import { RelativeTime } from "@/components/relative-time";
import { ListSkeleton } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { UserAvatar } from "@/components/user-avatar";
import { useDraft } from "@/hooks/use-draft";
import { t } from "@/i18n";
import { Section } from "./page-meta";
import { useWiki } from "./space";

export function PageComments({ pageId }: { pageId: string }) {
  const wiki = useWiki();
  const comments = usePageComments(pageId);
  const roots = comments.data?.filter((comment) => comment.parent_id === null) ?? [];
  return (
    <Section title={t("wiki.comments.title")}>
      {comments.isPending && <ListSkeleton rows={2} />}
      {comments.isError && (
        <ErrorState error={comments.error} onRetry={() => void comments.refetch()} />
      )}
      {comments.data?.length === 0 && (
        <p className="text-muted-foreground">{t("wiki.comments.empty")}</p>
      )}
      <ul className="grid gap-4">
        {roots.map((root) => (
          <li key={root.id} className="grid gap-3">
            <Thread
              pageId={pageId}
              root={root}
              replies={comments.data?.filter((item) => item.parent_id === root.id) ?? []}
            />
          </li>
        ))}
      </ul>
      {wiki.canWrite && <CommentForm pageId={pageId} />}
    </Section>
  );
}

function Thread({ pageId, root, replies }: { pageId: string; root: Comment; replies: Comment[] }) {
  const wiki = useWiki();
  const [replying, setReplying] = useState(false);
  return (
    <>
      <CommentItem pageId={pageId} comment={root} />
      {(replies.length > 0 || replying) && (
        <div className="ml-7 grid gap-3">
          {replies.map((reply) => (
            <CommentItem key={reply.id} pageId={pageId} comment={reply} />
          ))}
          {replying && (
            <CommentForm pageId={pageId} parentId={root.id} onDone={() => setReplying(false)} />
          )}
        </div>
      )}
      {wiki.canWrite && !replying && (
        <Button variant="ghost" size="xs" className="ml-7 w-fit" onClick={() => setReplying(true)}>
          {t("wiki.comments.reply")}
        </Button>
      )}
    </>
  );
}

function CommentForm({
  pageId,
  parentId,
  onDone,
}: {
  pageId: string;
  parentId?: string;
  onDone?: () => void;
}) {
  const wiki = useWiki();
  const { add } = usePageCommentChanges(pageId);
  const [draft, setDraft] = useDraft<string>(`page-comment.${parentId ?? pageId}`);
  const body = draft ?? "";
  const [generation, setGeneration] = useState(0);
  const change = (next: string) => setDraft(next || null);
  const submit = () => {
    if (!body.trim() || add.isPending) return;
    add.mutate(
      { body, parent_id: parentId },
      {
        onSuccess: () => {
          change("");
          setGeneration((value) => value + 1);
          onDone?.();
        },
      },
    );
  };
  return (
    <div className="grid gap-1.5">
      <Editor
        key={generation}
        compact
        value={body}
        onChange={change}
        onSubmit={submit}
        workspaceId={wiki.workspaceId}
        placeholder={t(parentId ? "wiki.comments.replyPlaceholder" : "wiki.comments.placeholder")}
      />
      <FormError error={add.error} />
      <div className="flex gap-1.5">
        <Button
          variant="outline"
          size="sm"
          pending={add.isPending}
          disabled={!body.trim()}
          onClick={submit}
        >
          {t(parentId ? "wiki.comments.reply" : "wiki.comments.add")}
        </Button>
        {onDone && (
          <Button
            variant="ghost"
            size="sm"
            onClick={() => {
              setDraft(null);
              onDone();
            }}
          >
            {t("common.cancel")}
          </Button>
        )}
      </div>
    </div>
  );
}

function CommentItem({ pageId, comment }: { pageId: string; comment: Comment }) {
  const wiki = useWiki();
  const me = useAccount();
  const author = useFindUser(wiki.workspaceId)(comment.author_id);
  const { update, remove } = usePageCommentChanges(pageId);
  const [editing, setEditing] = useState<string | null>(null);
  const [removing, setRemoving] = useState(false);
  const own = comment.author_id === me.id;
  const deleted = comment.author_id === null && comment.body === "";
  const resolved = comment.resolved_at !== null;

  if (deleted) return <p className="text-muted-foreground">{t("wiki.comments.deleted")}</p>;
  return (
    <article className="flex gap-2">
      {author && <UserAvatar user={author} size="sm" decorative />}
      <div className="grid min-w-0 flex-1 gap-1">
        <p className="flex flex-wrap items-baseline gap-x-2 text-xs">
          <span className="font-medium text-sm">{author?.name ?? t("common.unknownUser")}</span>
          <RelativeTime value={comment.created_at} className="text-muted-foreground" />
          {comment.edited_at !== null && (
            <span className="text-muted-foreground">{t("wiki.comments.edited")}</span>
          )}
          {resolved && <span className="text-muted-foreground">{t("wiki.comments.resolved")}</span>}
        </p>
        {editing === null ? (
          <Markdown value={comment.body} workspaceId={wiki.workspaceId} />
        ) : (
          <>
            <Editor
              compact
              value={editing}
              onChange={setEditing}
              workspaceId={wiki.workspaceId}
              placeholder={t("wiki.comments.edit")}
            />
            <div className="flex gap-1.5">
              <Button
                variant="outline"
                size="sm"
                pending={update.isPending}
                disabled={!editing.trim()}
                onClick={() =>
                  update.mutate(
                    { id: comment.id, body: editing },
                    { onSuccess: () => setEditing(null) },
                  )
                }
              >
                {t("common.save")}
              </Button>
              <Button variant="ghost" size="sm" onClick={() => setEditing(null)}>
                {t("common.cancel")}
              </Button>
            </div>
          </>
        )}
        {wiki.canWrite && editing === null && (
          <div className="-ml-2 flex gap-1">
            {comment.parent_id === null && (
              <Button
                variant="ghost"
                size="xs"
                onClick={() => update.mutate({ id: comment.id, resolved: !resolved })}
              >
                {t(resolved ? "wiki.comments.reopen" : "wiki.comments.resolve")}
              </Button>
            )}
            {own && (
              <Button variant="ghost" size="xs" onClick={() => setEditing(comment.body)}>
                {t("common.edit")}
              </Button>
            )}
            {(own || wiki.canManage) && (
              <Button variant="ghost" size="xs" onClick={() => setRemoving(true)}>
                {t("common.delete")}
              </Button>
            )}
          </div>
        )}
      </div>
      <ConfirmDialog
        open={removing}
        onOpenChange={setRemoving}
        title={t("wiki.comments.removeTitle")}
        description={t("wiki.comments.removeDescription")}
        confirmLabel={t("common.delete")}
        onConfirm={() => remove.mutateAsync(comment.id)}
      />
    </article>
  );
}
