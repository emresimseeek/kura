import { useQueryClient } from "@tanstack/react-query";
import { ChevronLeft, Ellipsis, Pencil, Pin, Plus, Trash2, Undo2 } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { keys } from "@/api/keys";
import {
  useAcceptBrainChange,
  useAgentBrain,
  useBrainChanges,
  useBrainNote,
  useCreateBrainNote,
  useDeleteBrainNote,
  usePinBrainRule,
  useRejectBrainChange,
  useSetBrainCore,
  useUndoBrainChange,
  useUnpinBrainRule,
  useUpdateBrainNote,
} from "@/api/runners";
import type { BrainChange, BrainScopeView, TeamNode } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { Markdown } from "@/components/editor";
import { ErrorState, FormError } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { ScrollArea } from "@/components/layout";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { Form, Modal } from "@/features/settings/components/form";
import { t } from "@/i18n";
import { formatClockTime } from "@/lib/format";
import { cn } from "@/lib/utils";
import { formatKB } from "./logic";

type BrainSelection =
  | { kind: "core"; scope: "common" | "project" }
  | { kind: "note"; noteId: string; scope: "common" | "project" }
  | { kind: "change"; changeId: string };

interface BrainViewProps {
  workspaceId: string;
  projectId: string;
  projectName: string;
  node: TeamNode;
  canReadCommon: boolean;
  canReadProject: boolean;
  canEdit: boolean;
  selectedNoteId?: string;
  onSelectNote: (noteId: string | undefined) => void;
}

/** Brain view matching D-brain-dark.png / D-brain-light.png. */
export function BrainView({
  workspaceId,
  projectId,
  projectName,
  node,
  canReadCommon,
  canReadProject,
  canEdit,
  selectedNoteId,
  onSelectNote,
}: BrainViewProps) {
  const allowed = canReadCommon || canReadProject;
  const brainQuery = useAgentBrain(node.agent_id, projectId, allowed);
  const changesQuery = useBrainChanges(node.agent_id, { project_id: projectId }, allowed);
  const [selection, setSelection] = useState<BrainSelection>(
    selectedNoteId
      ? { kind: "note", noteId: selectedNoteId, scope: "project" }
      : { kind: "core", scope: canReadProject ? "project" : "common" },
  );
  const [mobileReading, setMobileReading] = useState(Boolean(selectedNoteId));
  const [newNoteScope, setNewNoteScope] = useState<"common" | "project" | null>(null);

  if (!allowed) {
    return (
      <div className="flex flex-1 items-center justify-center p-8 text-center text-muted-foreground text-sm">
        {t("agents.empty.brainDenied")}
      </div>
    );
  }

  if (brainQuery.isError) {
    return <ErrorState error={brainQuery.error} onRetry={() => void brainQuery.refetch()} />;
  }

  const brain = brainQuery.data;
  const allChanges = changesQuery.data ?? [];
  const pendingChanges = allChanges.filter((c) => c.status === "pending");
  const appliedChanges = allChanges.filter((c) => c.status !== "pending");

  const activeScope: "common" | "project" =
    selection.kind === "change"
      ? "project"
      : selection.scope === "common" && brain?.common
        ? "common"
        : brain?.project
          ? "project"
          : "common";
  const scopeView: BrainScopeView | null =
    activeScope === "common" ? (brain?.common ?? null) : (brain?.project ?? null);

  const select = (next: BrainSelection) => {
    setSelection(next);
    setMobileReading(true);
    onSelectNote(next.kind === "note" ? next.noteId : undefined);
  };

  return (
    <div className="flex min-h-0 flex-1">
      {/* Left notes list */}
      <aside
        className={cn(
          "flex w-[264px] shrink-0 flex-col border-r px-2.5 py-1.5 max-md:w-full max-md:border-r-0",
          mobileReading && "max-md:hidden",
        )}
      >
        <ScrollArea>
          <div className="grid gap-1 pb-4">
            {brain?.common && (
              <ScopeSection
                title={t("agents.brain.common")}
                scope="common"
                view={brain.common}
                selection={selection}
                canEdit={canEdit}
                onSelect={select}
                onNewNote={() => setNewNoteScope("common")}
              />
            )}
            {brain?.project && (
              <ScopeSection
                title={projectName}
                scope="project"
                view={brain.project}
                selection={selection}
                canEdit={canEdit}
                onSelect={select}
                onNewNote={() => setNewNoteScope("project")}
              />
            )}
            {pendingChanges.length > 0 && (
              <div>
                <div className="px-3 pt-3 pb-1.5 text-muted-foreground text-xs">
                  {t("agents.brain.pending")}
                </div>
                {pendingChanges.map((change) => (
                  <button
                    key={change.id}
                    type="button"
                    onClick={() => select({ kind: "change", changeId: change.id })}
                    className={cn(
                      "flex h-[34px] w-full items-center gap-2 rounded-lg px-3 text-left text-sm max-md:h-11",
                      selection.kind === "change" && selection.changeId === change.id
                        ? "bg-muted font-medium"
                        : "hover:bg-muted/50",
                    )}
                  >
                    <span className="min-w-0 flex-1 truncate">{change.title}</span>
                    <span
                      aria-hidden="true"
                      className="size-[7px] shrink-0 rounded-full bg-[var(--tag-amber)]"
                    />
                  </button>
                ))}
              </div>
            )}
          </div>
        </ScrollArea>
      </aside>

      {/* Right reader/editor */}
      <div className={cn("flex min-w-0 flex-1 flex-col", !mobileReading && "max-md:hidden")}>
        <div className="hidden h-12 shrink-0 items-center border-b px-2 md:hidden">
          <Button variant="ghost" size="sm" onClick={() => setMobileReading(false)}>
            <ChevronLeft aria-hidden="true" />
            {t("agents.tab.brain")}
          </Button>
        </div>
        <ScrollArea>
          <div className="px-8 py-4 pb-8 max-md:px-4">
            {selection.kind === "change" ? (
              <PendingChangePane
                key={selection.changeId}
                agentId={node.agent_id}
                change={allChanges.find((c) => c.id === selection.changeId) ?? null}
                canEdit={canEdit}
                onDone={() =>
                  select({ kind: "core", scope: brain?.project ? "project" : "common" })
                }
              />
            ) : selection.kind === "note" ? (
              <NotePane
                agentId={node.agent_id}
                workspaceId={workspaceId}
                noteId={selection.noteId}
                canEdit={canEdit}
                onDeleted={() =>
                  select({ kind: "core", scope: brain?.project ? "project" : "common" })
                }
              />
            ) : scopeView ? (
              <CorePane
                agentId={node.agent_id}
                workspaceId={workspaceId}
                scopeView={scopeView}
                changes={appliedChanges}
                canEdit={canEdit}
                onSelectChange={(changeId) => select({ kind: "change", changeId })}
              />
            ) : (
              <p className="py-8 text-muted-foreground text-sm">{t("common.loading")}</p>
            )}
          </div>
        </ScrollArea>
      </div>

      {newNoteScope && (
        <NewNoteDialog
          agentId={node.agent_id}
          projectId={newNoteScope === "project" ? projectId : null}
          onClose={() => setNewNoteScope(null)}
          onCreated={(noteId) => select({ kind: "note", noteId, scope: newNoteScope })}
        />
      )}
    </div>
  );
}

function ScopeSection({
  title,
  scope,
  view,
  selection,
  canEdit,
  onSelect,
  onNewNote,
}: {
  title: string;
  scope: "common" | "project";
  view: BrainScopeView;
  selection: BrainSelection;
  canEdit: boolean;
  onSelect: (next: BrainSelection) => void;
  onNewNote: () => void;
}) {
  return (
    <div>
      <div className="flex items-center px-3 pt-3 pb-1.5">
        <span className="min-w-0 flex-1 truncate text-muted-foreground text-xs">{title}</span>
        {canEdit && (
          <IconButton
            label={t("agents.brain.newNote")}
            onClick={onNewNote}
            className="-mr-2 size-6 text-muted-foreground"
          >
            <Plus aria-hidden="true" className="size-3.5" />
          </IconButton>
        )}
      </div>
      <button
        type="button"
        onClick={() => onSelect({ kind: "core", scope })}
        className={cn(
          "flex h-[34px] w-full items-center gap-2 rounded-lg px-3 text-left text-sm max-md:h-11",
          selection.kind === "core" && selection.scope === scope
            ? "bg-muted font-medium"
            : "hover:bg-muted/50",
        )}
      >
        <span className="min-w-0 flex-1 truncate">{t("agents.brain.core")}</span>
        <span className="text-muted-foreground text-xs tabular-nums">
          {formatKB(view.core.bytes)}/{formatKB(view.core.limit)}
        </span>
      </button>
      {view.notes.map((note) => (
        <button
          key={note.id}
          type="button"
          onClick={() => onSelect({ kind: "note", noteId: note.id, scope })}
          className={cn(
            "flex h-[34px] w-full items-center gap-2 rounded-lg px-3 text-left text-sm max-md:h-11",
            selection.kind === "note" && selection.noteId === note.id
              ? "bg-muted font-medium"
              : "hover:bg-muted/50",
          )}
        >
          <span className="min-w-0 flex-1 truncate">{note.title}</span>
        </button>
      ))}
    </div>
  );
}

function CorePane({
  agentId,
  workspaceId,
  scopeView,
  changes,
  canEdit,
  onSelectChange,
}: {
  agentId: string;
  workspaceId: string;
  scopeView: BrainScopeView;
  changes: readonly BrainChange[];
  canEdit: boolean;
  onSelectChange: (id: string) => void;
}) {
  const setCore = useSetBrainCore(agentId);
  const pin = usePinBrainRule(agentId);
  const unpin = useUnpinBrainRule(agentId);
  const undo = useUndoBrainChange(agentId);

  const [editing, setEditing] = useState(false);
  const [bodyDraft, setBodyDraft] = useState(scopeView.core.body);
  const bodyDraftRef = useRef(bodyDraft);
  const [addingPin, setAddingPin] = useState(false);
  const [pinText, setPinText] = useState("");
  const pinTextRef = useRef(pinText);
  const pinnedSet = new Set(scopeView.pins.map((item) => item.rule.trim()));
  const bodyWithoutPins = scopeView.core.body
    .split("\n")
    .filter((line) => !pinnedSet.has(line.trim()))
    .join("\n")
    .trim();

  const saveCore = async () => {
    const sent = bodyDraft;
    await setCore.mutateAsync({
      project_id: scopeView.project_id,
      body: sent,
      revision: scopeView.core.revision,
    });
    if (bodyDraftRef.current === sent) setEditing(false);
  };

  const submitPin = async () => {
    const sent = pinText;
    const rule = sent.trim();
    if (!rule) return;
    await pin.mutateAsync({ project_id: scopeView.project_id, rule });
    if (pinTextRef.current === sent) {
      pinTextRef.current = "";
      setPinText("");
      setAddingPin(false);
    }
  };

  return (
    <div>
      <div className="flex items-center gap-1">
        <h1 className="min-w-0 flex-1 font-semibold text-xl leading-7">{t("agents.brain.core")}</h1>
        {canEdit && (
          <>
            <IconButton
              label={t("common.edit")}
              onClick={() => {
                bodyDraftRef.current = scopeView.core.body;
                setBodyDraft(scopeView.core.body);
                setEditing((v) => !v);
              }}
            >
              <Pencil aria-hidden="true" />
            </IconButton>
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <IconButton
                  label={t("common.actionsFor", { name: t("agents.brain.core") })}
                  className="-mr-2"
                >
                  <Ellipsis aria-hidden="true" />
                </IconButton>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                <DropdownMenuItem onSelect={() => setAddingPin(true)}>
                  <Pin aria-hidden="true" />
                  {t("agents.brain.pin")}
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          </>
        )}
      </div>

      <p className="mt-0.5 text-muted-foreground text-[13px] tabular-nums">
        {t("agents.brain.sizeLine", {
          used: formatKB(scopeView.core.bytes),
          limit: formatKB(scopeView.core.limit),
        })}
      </p>

      {/* Pinned rules */}
      <div className="grid gap-1 pt-5 pb-4 text-[15px] leading-6">
        {scopeView.pins.map((item) => (
          <div key={item.id} className="group flex items-start gap-3 py-1.5">
            <Pin aria-hidden="true" className="mt-1 size-4 shrink-0 text-muted-foreground" />
            <span className="min-w-0 flex-1">{item.rule}</span>
            {canEdit && (
              <IconButton
                label={t("agents.brain.unpin")}
                pending={unpin.isPending && unpin.variables === item.id}
                onClick={() => unpin.mutate(item.id)}
                className="opacity-0 transition-opacity focus-visible:opacity-100 group-hover:opacity-100"
              >
                <Trash2 aria-hidden="true" className="size-3.5" />
              </IconButton>
            )}
          </div>
        ))}

        {addingPin && canEdit && (
          <div className="flex items-center gap-2 pt-2">
            <Input
              autoFocus
              value={pinText}
              placeholder={t("agents.brain.pinPlaceholder")}
              onChange={(event) => {
                pinTextRef.current = event.target.value;
                setPinText(event.target.value);
              }}
              onKeyDown={(event) => {
                if (event.key === "Enter") {
                  event.preventDefault();
                  void submitPin();
                } else if (event.key === "Escape") {
                  setAddingPin(false);
                }
              }}
            />
            <Button size="sm" pending={pin.isPending} onClick={() => void submitPin()}>
              {t("agents.brain.pin")}
            </Button>
          </div>
        )}

        {editing && canEdit ? (
          <div className="grid gap-2 pt-3">
            <Textarea
              value={bodyDraft}
              onChange={(event) => {
                bodyDraftRef.current = event.target.value;
                setBodyDraft(event.target.value);
              }}
              className="min-h-48 font-mono text-[13px]"
            />
            {Boolean(setCore.error) && <FormError error={setCore.error} />}
            <div className="flex justify-end gap-2">
              <Button variant="ghost" size="sm" onClick={() => setEditing(false)}>
                {t("common.cancel")}
              </Button>
              <Button size="sm" pending={setCore.isPending} onClick={() => void saveCore()}>
                {t("agents.brain.save")}
              </Button>
            </div>
          </div>
        ) : (
          bodyWithoutPins && (
            <div className="pt-2 pl-7">
              <Markdown value={bodyWithoutPins} workspaceId={workspaceId} />
            </div>
          )
        )}
      </div>

      {/* Changed by jobs */}
      <div className="pt-4">
        <h2 className="pb-2 text-muted-foreground text-[13px]">{t("agents.brain.changes")}</h2>
        {changes.length === 0 ? (
          <p className="border-t py-3 text-muted-foreground text-sm">
            {t("agents.empty.brainChanges")}
          </p>
        ) : (
          <ul className="border-t">
            {changes.map((change) => (
              <li key={change.id} className="flex h-11 items-center gap-3 border-b text-sm">
                <button
                  type="button"
                  onClick={() => onSelectChange(change.id)}
                  className="min-w-0 flex-1 truncate text-left hover:underline"
                >
                  {change.title}
                </button>
                {change.issue_key && (
                  <span className="shrink-0 text-muted-foreground text-[13px] tabular-nums">
                    {change.issue_key}
                  </span>
                )}
                <span className="shrink-0 whitespace-nowrap text-right text-muted-foreground text-[13px] tabular-nums">
                  {formatClockTime(change.created_at)}
                </span>
                {canEdit && change.status === "applied" && (
                  <IconButton
                    label={t("agents.brain.undo")}
                    pending={undo.isPending && undo.variables === change.id}
                    onClick={() => undo.mutate(change.id)}
                    className="-mr-2"
                  >
                    <Undo2 aria-hidden="true" />
                  </IconButton>
                )}
              </li>
            ))}
          </ul>
        )}
      </div>
    </div>
  );
}

function NotePane({
  agentId,
  workspaceId,
  noteId,
  canEdit,
  onDeleted,
}: {
  agentId: string;
  workspaceId: string;
  noteId: string;
  canEdit: boolean;
  onDeleted: () => void;
}) {
  const queryClient = useQueryClient();
  const noteQuery = useBrainNote(agentId, noteId);
  const update = useUpdateBrainNote(agentId);
  const remove = useDeleteBrainNote(agentId);
  const deletedNoteRef = useRef<string | null>(null);
  const [editing, setEditing] = useState(false);
  const [titleDraft, setTitleDraft] = useState("");
  const [bodyDraft, setBodyDraft] = useState("");
  const titleDraftRef = useRef(titleDraft);
  const bodyDraftRef = useRef(bodyDraft);
  const [confirmDelete, setConfirmDelete] = useState(false);

  // Drop the deleted note's cache entry only after NotePane unmounts or switches away.
  useEffect(() => {
    return () => {
      if (deletedNoteRef.current === noteId) {
        deletedNoteRef.current = null;
        queryClient.removeQueries({ queryKey: keys.agentBrainNote(agentId, noteId), exact: true });
      }
    };
  }, [agentId, noteId, queryClient]);

  if (noteQuery.isError) {
    return <ErrorState error={noteQuery.error} onRetry={() => void noteQuery.refetch()} />;
  }
  const note = noteQuery.data;
  if (!note) return <p className="text-muted-foreground text-sm">{t("common.loading")}</p>;

  const save = async () => {
    const sentTitle = titleDraft;
    const sentBody = bodyDraft;
    await update.mutateAsync({
      noteId: note.id,
      input: { title: sentTitle.trim(), body: sentBody, revision: note.revision },
    });
    if (titleDraftRef.current === sentTitle && bodyDraftRef.current === sentBody) setEditing(false);
  };

  return (
    <div>
      <div className="flex items-center gap-1">
        <h1 className="min-w-0 flex-1 truncate font-semibold text-xl leading-7">{note.title}</h1>
        {canEdit && (
          <>
            <IconButton
              label={t("common.edit")}
              onClick={() => {
                titleDraftRef.current = note.title;
                bodyDraftRef.current = note.body;
                setTitleDraft(note.title);
                setBodyDraft(note.body);
                setEditing((v) => !v);
              }}
            >
              <Pencil aria-hidden="true" />
            </IconButton>
            <IconButton
              label={t("agents.brain.deleteNote")}
              onClick={() => setConfirmDelete(true)}
              className="-mr-2"
            >
              <Trash2 aria-hidden="true" />
            </IconButton>
          </>
        )}
      </div>
      <p className="mt-0.5 text-muted-foreground text-[13px] tabular-nums">
        {t("agents.brain.noteSize", { size: formatKB(note.bytes) })}
      </p>

      {editing && canEdit ? (
        <div className="mt-5 grid gap-3">
          <Input
            value={titleDraft}
            onChange={(event) => {
              titleDraftRef.current = event.target.value;
              setTitleDraft(event.target.value);
            }}
            aria-label={t("agents.brain.noteTitle")}
          />
          <Textarea
            value={bodyDraft}
            onChange={(event) => {
              bodyDraftRef.current = event.target.value;
              setBodyDraft(event.target.value);
            }}
            className="min-h-60 font-mono text-[13px]"
            aria-label={t("agents.brain.noteBody")}
          />
          {Boolean(update.error) && <FormError error={update.error} />}
          <div className="flex justify-end gap-2">
            <Button variant="ghost" size="sm" onClick={() => setEditing(false)}>
              {t("common.cancel")}
            </Button>
            <Button size="sm" pending={update.isPending} onClick={() => void save()}>
              {t("agents.brain.save")}
            </Button>
          </div>
        </div>
      ) : (
        <div className="mt-5 text-[15px] leading-6">
          <Markdown value={note.body} workspaceId={workspaceId} />
        </div>
      )}

      <ConfirmDialog
        open={confirmDelete}
        onOpenChange={setConfirmDelete}
        title={t("agents.brain.deleteNoteTitle", { title: note.title })}
        description={t("agents.brain.deleteNoteDescription")}
        confirmLabel={t("agents.brain.deleteNote")}
        onConfirm={async () => {
          await remove.mutateAsync(note.id);
          deletedNoteRef.current = note.id;
          onDeleted();
        }}
      />
    </div>
  );
}

function PendingChangePane({
  agentId,
  change,
  canEdit,
  onDone,
}: {
  agentId: string;
  change: BrainChange | null;
  canEdit: boolean;
  onDone: () => void;
}) {
  const accept = useAcceptBrainChange(agentId);
  const reject = useRejectBrainChange(agentId);
  const undo = useUndoBrainChange(agentId);

  if (!change) {
    return <p className="text-muted-foreground text-sm">{t("agents.empty.brainChanges")}</p>;
  }

  return (
    <div className="grid gap-4">
      <div>
        <h1 className="font-semibold text-xl leading-7">{change.title}</h1>
        <p className="mt-1 text-muted-foreground text-[13px] tabular-nums">
          {[
            t(`agents.brain.status.${change.status}`),
            change.issue_key,
            formatClockTime(change.created_at),
          ]
            .filter(Boolean)
            .join(" · ")}
        </p>
      </div>

      {change.reason && <p className="text-[15px] leading-6">{change.reason}</p>}

      <pre className="overflow-x-auto whitespace-pre-wrap break-words rounded-[10px] border bg-[color-mix(in_oklab,var(--muted)_45%,var(--background))] p-4 font-mono text-[12.5px] leading-5">
        {change.diff || change.after_body || change.before_body}
      </pre>

      {Boolean(accept.error || reject.error || undo.error) && (
        <FormError error={accept.error ?? reject.error ?? undo.error} />
      )}

      {canEdit && change.status === "pending" && (
        <div className="flex gap-2">
          <Button
            pending={accept.isPending}
            onClick={() => accept.mutate(change.id, { onSuccess: onDone })}
          >
            {t("agents.brain.accept")}
          </Button>
          <Button
            variant="outline"
            pending={reject.isPending}
            onClick={() => reject.mutate(change.id, { onSuccess: onDone })}
          >
            {t("agents.brain.refuse")}
          </Button>
        </div>
      )}

      {canEdit && change.status === "applied" && (
        <div>
          <Button variant="outline" pending={undo.isPending} onClick={() => undo.mutate(change.id)}>
            <Undo2 aria-hidden="true" />
            {t("agents.brain.undo")}
          </Button>
        </div>
      )}
    </div>
  );
}

function NewNoteDialog({
  agentId,
  projectId,
  onClose,
  onCreated,
}: {
  agentId: string;
  projectId: string | null;
  onClose: () => void;
  onCreated: (noteId: string) => void;
}) {
  const create = useCreateBrainNote(agentId);
  const [title, setTitle] = useState("");
  const [body, setBody] = useState("");

  return (
    <Modal open onOpenChange={(open) => !open && onClose()} title={t("agents.brain.newNote")}>
      <Form
        submitLabel={t("agents.brain.createNote")}
        pending={create.isPending}
        error={create.error}
        disabled={!title.trim()}
        onSubmit={async () => {
          const note = await create.mutateAsync({
            project_id: projectId,
            title: title.trim(),
            body,
          });
          onClose();
          onCreated(note.id);
        }}
      >
        <Input
          value={title}
          placeholder={t("agents.brain.noteTitle")}
          onChange={(event) => setTitle(event.target.value)}
        />
        <Textarea
          value={body}
          placeholder={t("agents.brain.noteBody")}
          onChange={(event) => setBody(event.target.value)}
          className="min-h-40 font-mono text-[13px]"
        />
      </Form>
    </Modal>
  );
}
