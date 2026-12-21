import { CheckCircle2 } from "lucide-react";
import { useState } from "react";
import { useAccount } from "@/api/account";
import {
  type Owner,
  useAddComment,
  useAttach,
  useComments,
  useDeleteComment,
  useUpdateComment,
} from "@/api/discussion";
import { useFindUser } from "@/api/members";
import type { Comment } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { Editor, Markdown } from "@/components/editor";
import { ErrorState, FormError } from "@/components/error-state";
import { RelativeTime } from "@/components/relative-time";
import { ListSkeleton } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { UserAvatar } from "@/components/user-avatar";
import { useDraft } from "@/hooks/use-draft";
import { t } from "@/i18n";

interface CommentsProps {
  owner: Owner;
  workspaceId: string;
  /** Who can write may comment, reply and resolve threads. */
  editable: boolean;
  /** Who manages the project may delete the comments of others. */
  canModerate: boolean;
}

/** The comments of an issue or a wiki page, with their replies. */
export function Comments(props: CommentsProps) {
  const comments = useComments(props.owner);
  const all = comments.data ?? [];
  const threads = all.filter((comment) => comment.parent_id === null);

  if (comments.isPending) return <ListSkeleton rows={2} />;
  if (comments.isError) {
    return (
      <ErrorState error={comments.error} onRetry={() => void comments.refetch()} className="py-6" />
    );
  }
  return (
    <div className="grid gap-4">
      {threads.length === 0 && (
        <p className="text-muted-foreground">{t("common.comments.empty")}</p>
      )}
      {threads.length > 0 && (
        <ul className="grid gap-4">
          {threads.map((first) => (
            <Thread
              key={first.id}
              {...props}
              first={first}
              replies={all.filter((comment) => comment.parent_id === first.id)}
            />
          ))}
        </ul>
      )}
      {props.editable && <CommentForm {...props} />}
    </div>
  );
}

const replyDraft = (parentId: string) => `comment.${parentId}`;

function Thread({
  first,
  replies,
  ...props
}: CommentsProps & { first: Comment; replies: Comment[] }) {
  const update = useUpdateComment(props.owner);
  const resolved = first.resolved_at !== null;
  // A reply that was not sent is still there after coming back.
  const [reply] = useDraft<string>(replyDraft(first.id));
  const [open, setOpen] = useState(!resolved || reply !== null);
  const [answering, setAnswering] = useState(false);
  const replying = props.editable && (answering || reply !== null);

  const resolve = () => {
    update.mutate({ id: first.id, resolved: !resolved }, { onSuccess: () => setOpen(resolved) });
  };

  if (resolved && !open) {
    return (
      <li>
        <Button
          variant="outline"
          className="w-full min-w-0 justify-start font-normal text-muted-foreground"
          onClick={() => setOpen(true)}
        >
          <CheckCircle2 aria-hidden="true" />
          {t("common.comments.resolved", { count: replies.length + 1 })}
        </Button>
      </li>
    );
  }
  return (
    <li className="grid gap-3 rounded-lg border p-3">
      <CommentItem {...props} comment={first} />
      {(replies.length > 0 || replying) && (
        <ul className="ml-3 grid gap-3 border-l pl-4">
          {replies.map((reply) => (
            <li key={reply.id}>
              <CommentItem {...props} comment={reply} />
            </li>
          ))}
          {replying && (
            <li>
              <CommentForm
                {...props}
                parentId={first.id}
                autoFocus={answering}
                onDone={() => setAnswering(false)}
              />
            </li>
          )}
        </ul>
      )}
      {props.editable && !replying && (
        <div className="flex gap-1">
          <Button variant="ghost" size="sm" onClick={() => setAnswering(true)}>
            {t("common.comments.reply")}
          </Button>
          <Button variant="ghost" size="sm" pending={update.isPending} onClick={resolve}>
            {t(resolved ? "common.comments.reopen" : "common.comments.resolve")}
          </Button>
        </div>
      )}
    </li>
  );
}

function CommentItem({
  owner,
  workspaceId,
  editable,
  canModerate,
  comment,
}: CommentsProps & { comment: Comment }) {
  const account = useAccount();
  const author = useFindUser(workspaceId)(comment.author_id);
  const update = useUpdateComment(owner);
  const remove = useDeleteComment(owner);
  const upload = useAttach(owner);
  const [editing, setEditing, editSent] = useDraft<string>(`comment-edit.${comment.id}`);
  /** Edit was just pressed. An edit that waited from an earlier visit leaves the focus alone. */
  const [started, setStarted] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const own = comment.author_id === account.id;

  if (comment.author_id === null && comment.body === "") {
    return <p className="text-muted-foreground">{t("common.comments.deleted")}</p>;
  }

  const save = () => {
    if (!editing?.trim()) return;
    update.mutate({ id: comment.id, body: editing }, { onSuccess: () => editSent(editing) });
  };

  return (
    <article className="grid gap-1.5">
      <div className="flex min-h-6 items-center gap-2">
        <UserAvatar user={author} size="sm" decorative />
        <span className="truncate font-medium">{author?.name ?? t("common.unknownUser")}</span>
        <RelativeTime
          value={comment.created_at}
          className="shrink-0 text-muted-foreground text-xs"
        />
        {comment.edited_at !== null && (
          <span className="shrink-0 text-muted-foreground text-xs">
            {t("common.comments.edited")}
          </span>
        )}
        {editable && editing === null && (own || canModerate) && (
          <span className="ml-auto flex">
            {own && (
              <Button
                variant="ghost"
                size="xs"
                onClick={() => {
                  setStarted(true);
                  setEditing(comment.body);
                }}
              >
                {t("common.edit")}
              </Button>
            )}
            <Button variant="ghost" size="xs" onClick={() => setDeleting(true)}>
              {t("common.delete")}
            </Button>
          </span>
        )}
      </div>
      {editing === null || !editable ? (
        <Markdown value={comment.body} workspaceId={workspaceId} />
      ) : (
        <div className="grid gap-2">
          <Editor
            compact
            autoFocus={started}
            value={editing}
            onChange={setEditing}
            onSubmit={save}
            onUpload={upload}
            workspaceId={workspaceId}
            placeholder={t("common.comments.edit")}
          />
          <div className="flex justify-end gap-2">
            <Button variant="ghost" size="sm" onClick={() => setEditing(null)}>
              {t("common.cancel")}
            </Button>
            <Button
              variant="outline"
              size="sm"
              pending={update.isPending}
              disabled={!editing.trim()}
              onClick={save}
            >
              {t("common.comments.save")}
            </Button>
          </div>
        </div>
      )}
      <ConfirmDialog
        open={deleting}
        onOpenChange={setDeleting}
        title={t("common.comments.delete")}
        description={t("common.comments.deleteDescription")}
        confirmLabel={t("common.comments.delete")}
        onConfirm={() => remove.mutateAsync(comment.id)}
      />
    </article>
  );
}

function CommentForm({
  owner,
  workspaceId,
  parentId,
  autoFocus,
  onDone,
}: CommentsProps & { parentId?: string; autoFocus?: boolean; onDone?: () => void }) {
  const add = useAddComment(owner);
  const upload = useAttach(owner);
  const [draft, setDraft, draftSent] = useDraft<string>(replyDraft(parentId ?? owner.id));
  // The editor starts again after sending.
  const [sent, setSent] = useState(0);
  const body = draft ?? "";

  const send = () => {
    if (!body.trim() || add.isPending) return;
    add.mutate(
      { body, parent_id: parentId },
      {
        onSuccess: () => {
          draftSent(body);
          setSent((count) => count + 1);
          onDone?.();
        },
      },
    );
  };

  return (
    <div className="grid gap-2">
      <Editor
        key={sent}
        compact
        autoFocus={autoFocus || sent > 0}
        value={body}
        onChange={(next) => setDraft(next || null)}
        onSubmit={send}
        onUpload={upload}
        workspaceId={workspaceId}
        placeholder={t(parentId ? "common.comments.replyHint" : "common.comments.hint")}
      />
      <FormError error={add.error} />
      <div className="flex justify-end gap-2">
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
        <Button
          variant="outline"
          size="sm"
          pending={add.isPending}
          disabled={!body.trim()}
          onClick={send}
        >
          {t(parentId ? "common.comments.reply" : "common.comments.add")}
        </Button>
      </div>
    </div>
  );
}
