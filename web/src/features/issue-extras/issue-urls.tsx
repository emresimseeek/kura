import { Link2, Pencil, Plus, Trash2, X } from "lucide-react";
import { type FormEvent, useState } from "react";
import { toast } from "sonner";
import { useLinkChange, useUnlinkChange } from "@/api/git";
import {
  useAddIssueUrl,
  useDeleteIssueUrl,
  useIssueUrls,
  useUpdateIssueUrl,
} from "@/api/issue-extras";
import { limits } from "@/api/limits";
import type { IssueCode, IssueUrl, IssueUrlKind, PullRequestState } from "@/api/types";
import { Choice } from "@/components/choice";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { ErrorState, FormError } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { Actions, Section } from "@/components/layout";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import { addFirstUrl, addUrl, issueChange, useFocusNext } from "@/hooks/use-focus-next";
import { t, translateDetail } from "@/i18n";
import { useUnsaved } from "@/lib/drafts";
import { BuildMark, ChangeIcon, changeName } from "./change";
import { AddButton, type IssuePart, PartRow } from "./part-row";
import { PullRequestIcon } from "./pull-request-mark";

const states: readonly PullRequestState[] = ["open", "draft", "merged", "closed"];
const kinds: readonly IssueUrlKind[] = ["link", "pull_request"];
/** The usual paths of pull and merge requests. */
const pullRequestPath = /\/(pull|pulls|pull-requests|merge_requests)\/\d+/;

/**
 * Web addresses, pull requests and commits of one issue. Those of connected repositories come from
 * there and stand first. The entries that say the same are left out.
 */
export function useUrlsPart(issueId: string, code: IssueCode[], editable: boolean): IssuePart {
  const urls = useIssueUrls(issueId);
  const known = new Set(code.map((change) => change.url_id));
  const others = urls.data?.filter((item) => !known.has(item.id));
  const remove = useDeleteIssueUrl();
  const [adding, setAdding] = useState(false);
  const [editing, setEditing] = useState<string | null>(null);
  const [deleting, setDeleting] = useState<IssueUrl | null>(null);

  const focusNext = useFocusNext();

  const start = () => setAdding(true);
  if (!adding && !urls.isError && !others?.length && code.length === 0) {
    const add = editable && (
      <AddButton data-add-first-url="" onClick={start}>
        {t("extras.urls.add")}
      </AddButton>
    );
    return { add, section: null };
  }
  const section = (
    <Section
      title={t(code.length > 0 ? "extras.code.title" : "extras.urls.title")}
      actions={
        editable && (
          <IconButton data-add-url="" label={t("extras.urls.add")} onClick={start}>
            <Plus aria-hidden="true" />
          </IconButton>
        )
      }
    >
      {adding && <AddForm issueId={issueId} onDone={() => setAdding(false)} />}
      {urls.isError && (
        <ErrorState error={urls.error} onRetry={() => void urls.refetch()} className="py-4" />
      )}
      {(code.length > 0 || (others && others.length > 0)) && (
        <ul>
          {code.map((change, at) => (
            <CodeRow
              key={change.id}
              change={change}
              issueId={issueId}
              editable={editable}
              onUnlink={() => {
                const next = code[at + 1] ?? code[at - 1];
                // With the last of all the section goes away too, and its button with it.
                const stays = adding || urls.isError || others?.length;
                focusNext(next ? issueChange(next.id) : stays ? addUrl : addFirstUrl);
              }}
            />
          ))}
          {others?.map((item) =>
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
    </Section>
  );
  return { add: null, section };
}

/** A pull request or commit as GitHub has it. Only where it belongs can be changed here. */
function CodeRow({
  change,
  issueId,
  editable,
  onUnlink,
}: {
  change: IssueCode;
  issueId: string;
  editable: boolean;
  /** The row goes away with the button that had the focus. */
  onUnlink: () => void;
}) {
  const link = useLinkChange();
  const removal = useUnlinkChange();
  const at = { change: change.id, issue: issueId };
  const name = changeName(change);
  const { state, build_state: build } = change;
  // How it was built counts until it is merged. After that the branch and the release say it.
  const shown = state === "open" || state === "draft" ? build : null;
  const unlink = () => {
    onUnlink();
    removal.mutate(at, {
      onSuccess: () =>
        toast.success(t("extras.code.unlinked", { name }), {
          action: { label: t("issues.action.undo"), onClick: () => link.mutate(at) },
        }),
    });
  };
  return (
    <PartRow
      icon={<ChangeIcon change={change} />}
      kind={change.number === null ? t("extras.code.commit") : t(`extras.pr.${state}`)}
      note={change.refused && (translateDetail(change.refused) ?? change.refused)}
      end={
        (shown || editable) && (
          <Actions className="gap-2 text-muted-foreground">
            {shown && <BuildMark state={shown} url={change.build_url} />}
            {editable && (
              <IconButton
                size="icon-xs"
                label={t("extras.code.unlink", { name })}
                pending={removal.isPending}
                onClick={unlink}
              >
                <X aria-hidden="true" />
              </IconButton>
            )}
          </Actions>
        )
      }
    >
      <a
        href={change.url}
        target="_blank"
        rel="noreferrer"
        title={change.title}
        data-issue-change={change.id}
        className="flex min-w-0 gap-2 rounded-sm underline-offset-4 outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring"
      >
        <span className="shrink-0 text-muted-foreground tabular-nums">{name}</span>
        <span className="truncate">{change.title}</span>
      </a>
    </PartRow>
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
    <PartRow
      icon={item.state ? <PullRequestIcon state={item.state} /> : <Link2 aria-hidden="true" />}
      kind={item.state ? t(`extras.pr.${item.state}`) : t(`extras.kind.${item.kind}`)}
      end={
        editable && (
          <Actions className="gap-0 text-muted-foreground">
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
          </Actions>
        )
      }
    >
      <a
        href={item.url}
        target="_blank"
        rel="noreferrer"
        title={item.url}
        className="truncate rounded-sm underline decoration-foreground/30 underline-offset-4 outline-none hover:decoration-foreground focus-visible:ring-2 focus-visible:ring-ring"
      >
        {name}
      </a>
    </PartRow>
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
  const [pickedState, setPickedState] = useState<PullRequestState | null>(null);
  const state = pickedState ?? "open";
  const kind = picked ?? (pullRequestPath.test(url) ? "pull_request" : "link");
  useUnsaved(url !== "" || title !== "");

  const submit = (event: FormEvent) => {
    event.preventDefault();
    add.mutate(
      {
        url: url.trim(),
        title: title.trim(),
        kind,
        state: kind === "pull_request" ? (pickedState ?? undefined) : undefined,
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
      <div className="grid gap-3 @lg:grid-cols-2">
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
        {kind === "pull_request" && <StateChoice value={state} onChange={setPickedState} />}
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
  useUnsaved(title !== item.title || state !== (item.state ?? "open"));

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
