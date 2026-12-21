import { Link2, Pencil, Plus, Trash2 } from "lucide-react";
import { type FormEvent, useId, useState } from "react";
import {
  useAddIssueUrl,
  useDeleteIssueUrl,
  useIssueUrls,
  useUpdateIssueUrl,
} from "@/api/issue-extras";
import { limits } from "@/api/limits";
import type { IssueUrl, IssueUrlKind, PullRequestState } from "@/api/types";
import { Choice } from "@/components/choice";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { ErrorState, FormError } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { ListSkeleton } from "@/components/skeletons";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import { t } from "@/i18n";
import { PullRequestStateMark } from "./pull-request-mark";

const states: readonly PullRequestState[] = ["open", "draft", "merged", "closed"];
const kinds: readonly IssueUrlKind[] = ["link", "pull_request"];
/** The usual paths of pull and merge requests. */
const pullRequestPath = /\/(pull|pulls|pull-requests|merge_requests)\/\d+/;

/** Web addresses and pull requests of one issue. Takes its ID. */
export function IssueUrls({ issueId, editable }: { issueId: string; editable: boolean }) {
  const urls = useIssueUrls(issueId);
  const remove = useDeleteIssueUrl();
  const [adding, setAdding] = useState(false);
  const [editing, setEditing] = useState<string | null>(null);
  const [deleting, setDeleting] = useState<IssueUrl | null>(null);
  const headingId = useId();

  return (
    <section aria-labelledby={headingId} className="grid gap-1.5">
      <div className="flex min-h-7 items-center gap-2">
        <h2 id={headingId} className="font-medium">
          {t("extras.urls.title")}
        </h2>
        {editable && (
          <IconButton
            className="ml-auto"
            label={t("extras.urls.add")}
            onClick={() => setAdding(true)}
          >
            <Plus aria-hidden="true" />
          </IconButton>
        )}
      </div>
      {adding && <AddForm issueId={issueId} onDone={() => setAdding(false)} />}
      {urls.isPending && <ListSkeleton rows={1} />}
      {urls.isError && (
        <ErrorState error={urls.error} onRetry={() => void urls.refetch()} className="py-4" />
      )}
      {urls.data?.length === 0 && !adding && (
        <p className="px-1.5 text-muted-foreground">{t("extras.urls.empty")}</p>
      )}
      {urls.data && urls.data.length > 0 && (
        <ul>
          {urls.data.map((item) =>
            editable && editing === item.id ? (
              <li key={item.id}>
                <EditForm item={item} onDone={() => setEditing(null)} />
              </li>
            ) : (
              <Row
                key={item.id}
                item={item}
                editable={editable}
                onEdit={() => setEditing(item.id)}
                onRemove={() => setDeleting(item)}
              />
            ),
          )}
        </ul>
      )}
      <ConfirmDialog
        open={deleting !== null}
        onOpenChange={(open) => !open && setDeleting(null)}
        title={t("extras.urls.remove")}
        description={t("extras.urls.removeDescription", { name: deleting ? nameOf(deleting) : "" })}
        confirmLabel={t("extras.urls.remove")}
        onConfirm={() => deleting && remove.mutateAsync(deleting.id)}
      />
    </section>
  );
}

/** The title, or else the address without its scheme. */
const nameOf = (item: IssueUrl) => item.title || item.url.replace(/^https?:\/\//, "");

function Row({
  item,
  editable,
  onEdit,
  onRemove,
}: {
  item: IssueUrl;
  editable: boolean;
  onEdit: () => void;
  onRemove: () => void;
}) {
  const name = nameOf(item);
  return (
    <li className="flex min-h-8 items-center gap-2 px-1.5">
      {item.state ? (
        <PullRequestStateMark state={item.state} className="w-20" />
      ) : (
        <span className="inline-flex w-20 shrink-0 items-center gap-1 text-muted-foreground text-xs">
          <Link2 aria-hidden="true" className="size-3.5" />
          {t(`extras.kind.${item.kind}`)}
        </span>
      )}
      <a
        href={item.url}
        target="_blank"
        rel="noreferrer"
        title={item.url}
        className="min-w-0 flex-1 truncate rounded-sm underline decoration-foreground/30 underline-offset-4 outline-none hover:decoration-foreground focus-visible:ring-2 focus-visible:ring-ring"
      >
        {name}
      </a>
      {editable && (
        <span className="flex shrink-0 text-muted-foreground">
          <IconButton size="icon-xs" label={t("extras.urls.edit", { name })} onClick={onEdit}>
            <Pencil aria-hidden="true" />
          </IconButton>
          <IconButton
            size="icon-xs"
            label={t("extras.urls.removeNamed", { name })}
            onClick={onRemove}
          >
            <Trash2 aria-hidden="true" />
          </IconButton>
        </span>
      )}
    </li>
  );
}

function StateChoice({
  value,
  onChange,
}: {
  value: PullRequestState;
  onChange: (value: PullRequestState) => void;
}) {
  return (
    <Choice
      label={t("extras.urls.state")}
      value={value}
      onChange={onChange}
      options={states.map((state) => ({ value: state, label: t(`extras.pr.${state}`) }))}
    />
  );
}

function AddForm({ issueId, onDone }: { issueId: string; onDone: () => void }) {
  const add = useAddIssueUrl(issueId);
  const [url, setUrl] = useState("");
  const [title, setTitle] = useState("");
  // Follows the address until the person picks one.
  const [picked, setPicked] = useState<IssueUrlKind | null>(null);
  const [state, setState] = useState<PullRequestState>("open");
  const kind = picked ?? (pullRequestPath.test(url) ? "pull_request" : "link");

  const submit = (event: FormEvent) => {
    event.preventDefault();
    add.mutate(
      {
        url: url.trim(),
        title: title.trim(),
        kind,
        state: kind === "pull_request" ? state : undefined,
      },
      { onSuccess: onDone },
    );
  };

  return (
    <form
      onSubmit={submit}
      onKeyDown={(event) => {
        if (event.key !== "Escape") return;
        // Keeps the panel around the form open.
        event.stopPropagation();
        onDone();
      }}
      className="grid gap-3 rounded-lg border p-3"
    >
      <div className="grid gap-3 sm:grid-cols-2">
        <TextField
          autoFocus
          required
          type="url"
          maxLength={2000}
          label={t("extras.urls.address")}
          placeholder="https://"
          value={url}
          onChange={(event) => setUrl(event.target.value)}
        />
        <TextField
          maxLength={limits.title}
          label={t("extras.urls.name")}
          value={title}
          onChange={(event) => setTitle(event.target.value)}
        />
      </div>
      <FormError error={add.error} />
      <div className="flex flex-wrap items-center gap-2">
        <Choice
          label={t("extras.urls.kind")}
          value={kind}
          onChange={setPicked}
          options={kinds.map((item) => ({ value: item, label: t(`extras.kind.${item}`) }))}
        />
        {kind === "pull_request" && <StateChoice value={state} onChange={setState} />}
        <Button type="button" variant="ghost" className="ml-auto" onClick={onDone}>
          {t("common.cancel")}
        </Button>
        <Button type="submit" variant="outline" pending={add.isPending}>
          {t("extras.urls.add")}
        </Button>
      </div>
    </form>
  );
}

/** The server lets the title and the state change, not the address. */
function EditForm({ item, onDone }: { item: IssueUrl; onDone: () => void }) {
  const update = useUpdateIssueUrl();
  const [title, setTitle] = useState(item.title);
  const [state, setState] = useState<PullRequestState>(item.state ?? "open");

  const submit = (event: FormEvent) => {
    event.preventDefault();
    update.mutate(
      {
        id: item.id,
        title: title.trim(),
        state: item.kind === "pull_request" ? state : undefined,
      },
      { onSuccess: onDone },
    );
  };

  return (
    <form
      onSubmit={submit}
      onKeyDown={(event) => {
        if (event.key !== "Escape") return;
        event.stopPropagation();
        onDone();
      }}
      className="grid gap-3 rounded-lg border p-3"
    >
      <p className="truncate text-muted-foreground text-xs">{item.url}</p>
      <TextField
        autoFocus
        maxLength={limits.title}
        label={t("extras.urls.name")}
        value={title}
        onChange={(event) => setTitle(event.target.value)}
      />
      <FormError error={update.error} />
      <div className="flex flex-wrap items-center gap-2">
        {item.kind === "pull_request" && <StateChoice value={state} onChange={setState} />}
        <Button type="button" variant="ghost" className="ml-auto" onClick={onDone}>
          {t("common.cancel")}
        </Button>
        <Button type="submit" variant="outline" pending={update.isPending}>
          {t("common.save")}
        </Button>
      </div>
    </form>
  );
}
