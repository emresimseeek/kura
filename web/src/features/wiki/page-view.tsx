import { Navigate, useNavigate } from "@tanstack/react-router";
import { Bell, BellOff, History } from "lucide-react";
import { type ReactNode, useRef, useState } from "react";
import { useAttach } from "@/api/discussion";
import { limits } from "@/api/limits";
import { useFindUser } from "@/api/members";
import { usePurge } from "@/api/planning";
import type { Page } from "@/api/types";
import { usePage, useRestorePage, useUpdatePage, useWatchPage } from "@/api/wiki";
import { Comments } from "@/components/comments";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { Editor, type EditorSelection, Markdown } from "@/components/editor";
import { ErrorState, FormError } from "@/components/error-state";
import { RelativeTime } from "@/components/relative-time";
import { ShortcutKeys } from "@/components/shortcut-keys";
import { TextSkeleton } from "@/components/skeletons";
import { TextConflict } from "@/components/text-conflict";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { openNewIssue } from "@/features/issues";
import { type TextChange, useDraft } from "@/hooks/use-draft";
import { useShortcut } from "@/hooks/use-shortcut";
import { t } from "@/i18n";
import { creditName } from "@/lib/credit";
import { HistoryDialog } from "./history-dialog";
import { outline } from "./outline";
import { PageActions } from "./page-actions";
import { PageCheck } from "./page-check";
import { IconPicker, PageIcon } from "./page-icon";
import { LinkedFrom, LinkedIssues, PageFiles, PageLabels, Section } from "./page-meta";
import { useCanEdit, useWiki } from "./space";
import { type PageDraft, usePageDraft } from "./use-page-draft";

export function PageView({ pageId }: { pageId: string }) {
  const wiki = useWiki();
  const page = usePage(pageId);
  // Text that was never saved stays reachable, even when the page is gone.
  const [lost] = useDraft<TextChange>(`page.${pageId}`);

  if (page.data) {
    // The address names another wiki, for example after the page was moved.
    if (page.data.space_id !== wiki.spaceId) {
      return <Navigate to="/p/$id" params={{ id: pageId }} replace />;
    }
    return <LoadedPage key={pageId} page={page.data} />;
  }
  if (page.isError) {
    return (
      <div className="mx-auto max-w-[calc(72ch+2*var(--gutter))] px-(--gutter) py-6 *:[--gutter:0px]">
        <ErrorState
          error={page.error}
          onRetry={() => void page.refetch()}
          missing={t("common.notFound.title")}
        />
        {lost && (
          <LostText
            value={[lost.title, lost.text].filter((part) => part !== undefined).join("\n\n")}
          />
        )}
      </div>
    );
  }
  return <TextSkeleton lines={10} className="mx-auto max-w-[calc(72ch+2*var(--gutter))]" />;
}

/** Text that was typed here and cannot be saved, for copying it. */
function LostText({ value }: { value: string }) {
  return (
    <div className="grid gap-1.5">
      <p>{t("wiki.save.lost")}</p>
      <Textarea readOnly rows={10} aria-label={t("wiki.save.lost")} value={value} />
    </div>
  );
}

/** The first line of the selection without Markdown marks. */
function issueTitle(text: string): string {
  const line = text.split("\n").find((item) => item.trim()) ?? "";
  return line
    .replace(/^\s*(#{1,6}|[-*+]|\d+\.|>)\s+/, "")
    .replace(/\[([^\]]*)\]\([^)]*\)/g, "$1")
    .replace(/[*_`~]/g, "")
    .trim()
    .slice(0, limits.title);
}

function LoadedPage({ page }: { page: Page }) {
  const wiki = useWiki();
  const draft = usePageDraft(page);
  const update = useUpdatePage(page.id);
  const restore = useRestorePage(page.id);
  const watch = useWatchPage(page.id);
  const attach = useAttach({ kind: "page", id: page.id });
  const [history, setHistory] = useState(false);
  const [purging, setPurging] = useState(false);
  const purge = usePurge(wiki.workspaceId);
  const navigate = useNavigate();
  const content = useRef<HTMLDivElement>(null);
  const trashed = page.deleted_at !== null;
  const editable = useCanEdit(page);
  const headings = outline(draft.text);

  const save = () => void draft.save();
  useShortcut("save", save, { enabled: editable });

  /** Readers get the text that is on the screen, so it is saved first. */
  const publish = async () => {
    if (await draft.save()) update.mutate({ state: "published" });
  };

  const createIssue = async ({ text, replace }: EditorSelection) => {
    const issue = await openNewIssue({
      projectId: wiki.projectId,
      title: issueTitle(text),
      description: text,
      pageId: page.id,
    });
    if (issue) replace(issue.key);
  };

  const jumpTo = (index: number) => {
    content.current
      ?.querySelectorAll("h1, h2, h3, h4, h5, h6")
      [index]?.scrollIntoView({ block: "start" });
  };

  return (
    <div className="flex flex-col gap-6 px-(--gutter) py-6 xl:flex-row xl:items-start">
      <article className="grid min-w-0 flex-1 grid-cols-1 gap-4">
        <div className="mx-auto grid w-full max-w-[72ch] grid-cols-1 gap-4">
          {trashed && (
            <Notice>
              <p>{t("wiki.page.inTrash")}</p>
              <span className="flex gap-1">
                {wiki.canWrite && (
                  <Button
                    variant="outline"
                    size="sm"
                    pending={restore.isPending}
                    onClick={() => restore.mutate(undefined)}
                  >
                    {t("wiki.page.restore")}
                  </Button>
                )}
                {wiki.canManage && (
                  <Button variant="ghost" size="sm" onClick={() => setPurging(true)}>
                    {t("planning.trash.purge")}
                  </Button>
                )}
              </span>
            </Notice>
          )}
          {page.archived_at !== null && !trashed && (
            <Notice>
              <p>{t("wiki.page.isArchived")}</p>
              {wiki.canWrite && (
                <Button
                  variant="outline"
                  size="sm"
                  onClick={() => update.mutate({ archived: false })}
                >
                  {t("wiki.page.unarchive")}
                </Button>
              )}
            </Notice>
          )}

          <header className="grid gap-2">
            <div className="flex items-start gap-2">
              {editable ? (
                <IconPicker value={page.icon} onChange={(icon) => update.mutate({ icon })} />
              ) : (
                <PageIcon icon={page.icon} className="mt-1 size-5" />
              )}
              <h1 className="min-w-0 flex-1 font-semibold text-lg">
                {editable ? (
                  <textarea
                    aria-label={t("wiki.page.title")}
                    aria-invalid={draft.titleMissing}
                    rows={1}
                    maxLength={limits.title}
                    value={draft.title}
                    onChange={(event) => draft.setTitle(event.target.value.replace(/\n/g, " "))}
                    onKeyDown={(event) => {
                      if (event.key !== "Enter") return;
                      event.preventDefault();
                      save();
                    }}
                    className="field-sizing-content block w-full resize-none rounded-sm bg-transparent py-0.5 outline-none focus-visible:ring-2 focus-visible:ring-ring"
                  />
                ) : (
                  <span className="break-words">{page.title}</span>
                )}
              </h1>
            </div>
            <div className="flex flex-wrap items-center gap-2 text-muted-foreground text-xs">
              <PageByline page={page} />
              {page.state === "draft" && (
                <span className="rounded-md border px-1.5 text-foreground">
                  {t("wiki.state.draft")}
                </span>
              )}
              {editable && (
                <Button
                  variant="outline"
                  size="xs"
                  pending={update.isPending}
                  onClick={() =>
                    page.state === "draft" ? void publish() : update.mutate({ state: "draft" })
                  }
                >
                  {t(page.state === "draft" ? "wiki.page.publish" : "wiki.page.makeDraft")}
                </Button>
              )}
              <span className="ml-auto flex items-center gap-1 *:last:pull-end">
                <Button
                  variant="ghost"
                  size="xs"
                  aria-pressed={page.watching}
                  pending={watch.isPending}
                  onClick={() => watch.mutate(!page.watching)}
                >
                  {page.watching ? <BellOff aria-hidden="true" /> : <Bell aria-hidden="true" />}
                  {t(page.watching ? "wiki.page.unwatch" : "wiki.page.watch")}
                </Button>
                <Button variant="ghost" size="xs" onClick={() => setHistory(true)}>
                  <History aria-hidden="true" />
                  {t("wiki.history.open")}
                </Button>
                {editable && <PageActions page={page} current />}
              </span>
            </div>
            <PageLabels page={page} />
            <PageCheck page={page} draft={draft} editable={editable} content={content} />
          </header>

          {editable && <SaveBar draft={draft} />}

          {!editable && draft.dirty && <LostText value={draft.mine} />}

          <div ref={content} className="min-w-0">
            {editable ? (
              <Editor
                key={draft.editorKey}
                value={draft.text}
                onChange={draft.setText}
                onSubmit={save}
                placeholder={t("wiki.page.body")}
                workspaceId={wiki.workspaceId}
                onUpload={attach}
                onSelectionAction={(selection) => void createIssue(selection)}
              />
            ) : page.body ? (
              <Markdown value={page.body} workspaceId={wiki.workspaceId} />
            ) : (
              <p className="text-muted-foreground">{t("wiki.page.noText")}</p>
            )}
          </div>

          <div className="grid grid-cols-1 gap-6 border-t pt-4">
            <LinkedIssues page={page} />
            <LinkedFrom page={page} />
            <PageFiles page={page} />
            <Section title={t("wiki.comments.title")}>
              <Comments
                owner={{ kind: "page", id: page.id }}
                workspaceId={wiki.workspaceId}
                editable={editable}
                canModerate={wiki.canManage}
              />
            </Section>
          </div>
        </div>
      </article>

      {headings.length > 0 && (
        <aside className="sticky top-6 w-48 shrink-0 max-xl:hidden">
          <Section title={t("wiki.outline.title")}>
            <ul>
              {headings.map((heading) => (
                <li key={heading.index} style={{ paddingLeft: (heading.level - 1) * 8 }}>
                  <button
                    type="button"
                    onClick={() => jumpTo(heading.index)}
                    className="w-full truncate rounded-sm py-1 text-left text-muted-foreground outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring"
                  >
                    {heading.text}
                  </button>
                </li>
              ))}
            </ul>
          </Section>
        </aside>
      )}
      <HistoryDialog page={page} open={history} onOpenChange={setHistory} />
      <ConfirmDialog
        open={purging}
        onOpenChange={setPurging}
        title={t("planning.trash.purgeNamed", { name: page.title })}
        description={t("planning.trash.purgeDescription")}
        confirmLabel={t("planning.trash.purge")}
        onConfirm={async () => {
          await purge.mutateAsync({ kind: "page", id: page.id });
          await navigate({ to: "/w/$slug/trash", params: { slug: wiki.slug } });
        }}
      />
    </div>
  );
}

function Notice({ children }: { children: ReactNode }) {
  return (
    <div
      role="status"
      className="flex flex-wrap items-center justify-between gap-2 rounded-lg border px-3 py-2"
    >
      {children}
    </div>
  );
}

function PageByline({ page }: { page: Page }) {
  const wiki = useWiki();
  const user = useFindUser(wiki.workspaceId)(page.updated_by);
  return (
    <span>
      {t("wiki.page.updatedBy", { name: creditName(user, page.imported_name) })}{" "}
      <RelativeTime value={page.updated_at} />
    </span>
  );
}

/** The saved state, the save button and the choice after someone else changed the page. */
function SaveBar({ draft }: { draft: PageDraft }) {
  const [discarding, setDiscarding] = useState(false);
  return (
    <div className="sticky top-0 z-10 grid gap-2 border-b bg-background py-2">
      <div className="flex flex-wrap items-center gap-2">
        <p role="status" className="mr-auto text-muted-foreground text-xs">
          {draft.saving
            ? t("wiki.save.saving")
            : draft.dirty
              ? t("wiki.save.unsaved")
              : draft.saved
                ? t("wiki.save.saved")
                : t("wiki.save.current")}
        </p>
        {draft.dirty && !draft.conflict && (
          <>
            <Input
              aria-label={t("wiki.save.note")}
              placeholder={t("wiki.save.note")}
              maxLength={300}
              className="h-7 max-w-56 grow basis-32 max-sm:order-last max-sm:max-w-none max-sm:basis-full"
              value={draft.note}
              onChange={(event) => draft.setNote(event.target.value)}
              onKeyDown={(event) => event.key === "Enter" && void draft.save()}
            />
            <Button variant="ghost" size="sm" onClick={() => setDiscarding(true)}>
              {t("wiki.save.discard")}
            </Button>
            <Button
              size="sm"
              pending={draft.saving}
              disabled={draft.titleMissing || draft.tooLarge}
              onClick={() => void draft.save()}
            >
              {t("wiki.save.save")}
              <ShortcutKeys id="save" decorative />
            </Button>
          </>
        )}
      </div>
      {draft.titleMissing && <Problem>{t("wiki.save.titleMissing")}</Problem>}
      {draft.tooLarge && <Problem>{t("wiki.save.tooLarge")}</Problem>}
      <FormError error={draft.error} />
      <TextConflict draft={draft} />
      <ConfirmDialog
        open={discarding}
        onOpenChange={setDiscarding}
        title={t("wiki.save.discardTitle")}
        description={t("wiki.save.discardDescription")}
        confirmLabel={t("wiki.save.discard")}
        onConfirm={draft.discard}
      />
    </div>
  );
}

function Problem({ children }: { children: string }) {
  return (
    <p role="alert" className="text-destructive">
      {children}
    </p>
  );
}
