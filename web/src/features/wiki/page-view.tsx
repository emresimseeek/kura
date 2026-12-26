import { Link, Navigate, useNavigate } from "@tanstack/react-router";
import { Archive, Trash2 } from "lucide-react";
import { type ReactNode, useEffect, useMemo, useRef, useState } from "react";
import { fileUrl } from "@/api/client";
import { useAttach } from "@/api/discussion";
import { limits } from "@/api/limits";
import { useFindUser } from "@/api/members";
import { usePurge } from "@/api/planning";
import type { Page } from "@/api/types";
import { usePage, useRestorePage, useUpdatePage } from "@/api/wiki";
import { Comments } from "@/components/comments";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { Editor, type EditorPictures, type EditorSelection, Markdown } from "@/components/editor";
import { isPlainClick } from "@/components/editor/use-follow";
import { ErrorState, FormError } from "@/components/error-state";
import { Section, SplitPage } from "@/components/layout";
import { RelativeTime } from "@/components/relative-time";
import { ShortcutKeys } from "@/components/shortcut-keys";
import { TextConflict } from "@/components/text-conflict";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { openNewIssue } from "@/features/issues";
import { ReminderLine } from "@/features/planning/remind";
import { TopBar } from "@/features/shell";
import { type TextChange, useDraft } from "@/hooks/use-draft";
import { useShortcut } from "@/hooks/use-shortcut";
import { t } from "@/i18n";
import { creditName } from "@/lib/credit";
import { cn } from "@/lib/utils";
import { HistoryDialog } from "./history-dialog";
import { HtmlPageFrame, ReplaceHtmlDialog } from "./html-page";
import { IssueBlock } from "./issue-block";
import { newIssueBlock } from "./issue-query";
import { useRememberPage } from "./last-page";
import { statusLineClass, statusTextClass, statusWrapClass, wikiName } from "./measures";
import { Notice } from "./notice";
import type { Heading } from "./outline";
import { PageBar } from "./page-bar";
import { PageCheck } from "./page-check";
import { IconPicker, PageIcon } from "./page-icon";
import { AddLine, LinkedFrom, LinkedIssues, PageFiles, PageLabels } from "./page-meta";
import { PageState, ReplacedNotice } from "./page-state";
import { PageActionsSkeleton, PageSkeleton } from "./skeletons";
import { useCanEdit, useWiki } from "./space";
import { useHeadingLinks } from "./use-heading-links";
import { type PageDraft, usePageDraft } from "./use-page-draft";

interface PageViewProps {
  pageId: string;
  /** Opens the list of pages where it has no place beside the page. */
  treeButton: ReactNode;
}

export function PageView({ pageId, treeButton }: PageViewProps) {
  const wiki = useWiki();
  const page = usePage(pageId);
  // Text that was never saved stays reachable, even when the page is gone.
  const [lost] = useDraft<TextChange>(`page.${pageId}`);

  if (page.data) {
    // The address names another wiki, for example after the page was moved.
    if (page.data.space_id !== wiki.spaceId) {
      return <Navigate to="/p/$id" params={{ id: pageId }} hash replace />;
    }
    if (page.data.kind === "html") {
      return <LoadedHtmlPage key={pageId} page={page.data} treeButton={treeButton} />;
    }
    return <LoadedPage key={pageId} page={page.data} treeButton={treeButton} />;
  }
  const title = wikiName(wiki.projectId !== undefined);
  if (page.isPending) {
    return (
      <>
        <TopBar
          title={title}
          heading={false}
          unplaced
          actions={
            <>
              {treeButton}
              <PageActionsSkeleton />
            </>
          }
        />
        <PageSkeleton />
      </>
    );
  }
  return (
    <>
      <TopBar title={title} actions={treeButton} />
      <SplitPage>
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
      </SplitPage>
    </>
  );
}

/** Text that was typed here and cannot be saved, for copying it. */
function LostText({ value }: { value: string }) {
  return (
    <div className="mb-4 grid gap-2">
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

function LoadedHtmlPage({ page, treeButton }: { page: Page; treeButton: ReactNode }) {
  const wiki = useWiki();
  const update = useUpdatePage(page.id);
  const restore = useRestorePage(page.id);
  const purge = usePurge(wiki.workspaceId);
  const navigate = useNavigate();
  const [history, setHistory] = useState(false);
  const [replacing, setReplacing] = useState(false);
  const [purging, setPurging] = useState(false);
  const [title, setTitle] = useState(page.title);
  const [seenTitle, setSeenTitle] = useState(page.title);
  if (page.title !== seenTitle) {
    setSeenTitle(page.title);
    setTitle(page.title);
  }
  const trashed = page.deleted_at !== null;
  const editable = useCanEdit(page);

  useRememberPage(page);

  const saveTitle = () => {
    const trimmed = title.trim();
    if (!editable || !trimmed || trimmed === page.title) {
      if (!trimmed) setTitle(page.title);
      return;
    }
    update.mutate({ title: trimmed, revision: page.revision });
  };

  return (
    <>
      <PageBar
        page={page}
        treeButton={treeButton}
        onHistory={() => setHistory(true)}
        onPublish={
          editable && page.state === "draft"
            ? () => update.mutate({ state: "published" })
            : undefined
        }
        publishing={update.isPending}
      />
      <SplitPage>
        <div data-print-block="" className="min-w-0">
          {trashed && (
            <Notice icon={<Trash2 aria-hidden="true" />} text={t("wiki.page.inTrash")}>
              {wiki.canManage && (
                <Button variant="ghost" size="sm" onClick={() => setPurging(true)}>
                  {t("planning.trash.purge")}
                </Button>
              )}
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
            </Notice>
          )}
          {page.archived_at !== null && !trashed && (
            <Notice icon={<Archive aria-hidden="true" />} text={t("wiki.page.isArchived")}>
              {wiki.canWrite && (
                <Button
                  variant="outline"
                  size="sm"
                  pending={update.isPending}
                  onClick={() => update.mutate({ archived: false })}
                >
                  {t("wiki.page.unarchive")}
                </Button>
              )}
            </Notice>
          )}
          <ReplacedNotice page={page} />

          <div className="flex items-start">
            {editable ? (
              <IconPicker
                edge="start"
                value={page.icon}
                onChange={(icon) => update.mutate({ icon })}
              />
            ) : (
              <PageIcon icon={page.icon} className="mt-2 mr-2" />
            )}
            <h1 className="min-w-0 flex-1 py-0.5 font-semibold text-lg">
              {editable ? (
                <textarea
                  aria-label={t("wiki.page.title")}
                  rows={1}
                  maxLength={limits.title}
                  value={title}
                  onChange={(event) => setTitle(event.target.value.replace(/\n/g, " "))}
                  onBlur={saveTitle}
                  onKeyDown={(event) => {
                    if (event.key !== "Enter") return;
                    event.preventDefault();
                    saveTitle();
                  }}
                  className="field-sizing-content block w-full resize-none rounded-sm bg-transparent outline-none focus-visible:ring-2 focus-visible:ring-ring"
                />
              ) : (
                <span className="break-words">{page.title}</span>
              )}
            </h1>
          </div>

          <div className={statusLineClass}>
            <div className={cn(statusTextClass, statusWrapClass)}>
              <PageByline page={page} />
              {page.state === "draft" && (
                <span
                  data-slot="badge"
                  className="flex h-5 shrink-0 items-center rounded-md border px-1.5 text-foreground"
                >
                  {t("wiki.state.draft")}
                </span>
              )}
              <PageState page={page} />
              <ReminderLine kind="page" id={page.id} />
            </div>
            <FormError error={update.error} />
          </div>

          <div className="mb-4 grid gap-2 empty:hidden">
            <PageLabels page={page} />
          </div>

          <HtmlPageFrame page={page} onReplace={editable ? () => setReplacing(true) : undefined} />

          <div className="mt-6 grid grid-cols-1 gap-8">
            {editable && <AddLine page={page} />}
            <LinkedIssues page={page} />
            <LinkedFrom page={page} />
            <PageFiles page={page} text="" />
            <div data-print-comments="">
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
        </div>
      </SplitPage>
      <ReplaceHtmlDialog page={page} open={replacing} onOpenChange={setReplacing} />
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
    </>
  );
}

function LoadedPage({ page, treeButton }: { page: Page; treeButton: ReactNode }) {
  const wiki = useWiki();
  const draft = usePageDraft(page);
  const update = useUpdatePage(page.id);
  const restore = useRestorePage(page.id);
  const attach = useAttach({ kind: "page", id: page.id });
  const [history, setHistory] = useState(false);
  const [purging, setPurging] = useState(false);
  const [pictures, setPictures] = useState<EditorPictures | null>(null);
  const purge = usePurge(wiki.workspaceId);
  const navigate = useNavigate();
  const content = useRef<HTMLDivElement>(null);
  const trashed = page.deleted_at !== null;
  const editable = useCanEdit(page);
  const links = useHeadingLinks(page.id, editable ? draft.text : page.body, content);
  const { headings, onReady } = links;
  const liveIssues = useMemo(
    () => ({ Block: IssueBlock, start: newIssueBlock(wiki.projectId) }),
    [wiki.projectId],
  );
  // Unsaved text counts while it is edited, except during a conflict, where the saved text is shown.
  const shownText = editable && !draft.conflict ? draft.text : page.body;

  // A page to read is there at once, an editor says it itself.
  // biome-ignore lint/correctness/useExhaustiveDependencies: once is enough.
  useEffect(() => {
    if (!editable) onReady();
  }, [editable]);

  useRememberPage(page);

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

  return (
    <>
      <PageBar
        page={page}
        treeButton={treeButton}
        onHistory={() => setHistory(true)}
        onPublish={editable && page.state === "draft" ? () => void publish() : undefined}
        publishing={update.isPending || draft.saving}
      />
      <SplitPage
        sideWhenWide
        side={headings.length > 0 && <Outline headings={headings} onJump={links.jumpTo} />}
      >
        {/* One block, so that the line with the save button can stay in view down to its end. */}
        <div
          data-print-block=""
          className="min-w-0 [--covered:0px] has-data-pinned:[--covered:3rem] has-data-pinned:[--pinned:4.5rem]"
        >
          {trashed && (
            <Notice icon={<Trash2 aria-hidden="true" />} text={t("wiki.page.inTrash")}>
              {wiki.canManage && (
                <Button variant="ghost" size="sm" onClick={() => setPurging(true)}>
                  {t("planning.trash.purge")}
                </Button>
              )}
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
            </Notice>
          )}
          {page.archived_at !== null && !trashed && (
            <Notice icon={<Archive aria-hidden="true" />} text={t("wiki.page.isArchived")}>
              {wiki.canWrite && (
                <Button
                  variant="outline"
                  size="sm"
                  pending={update.isPending}
                  onClick={() => update.mutate({ archived: false })}
                >
                  {t("wiki.page.unarchive")}
                </Button>
              )}
            </Notice>
          )}
          <ReplacedNotice page={page} />

          <div className="flex items-start">
            {editable ? (
              <IconPicker
                edge="start"
                value={page.icon}
                onChange={(icon) => update.mutate({ icon })}
              />
            ) : (
              <PageIcon icon={page.icon} className="mt-2 mr-2" />
            )}
            <h1 className="min-w-0 flex-1 py-0.5 font-semibold text-lg">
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
                  className="field-sizing-content block w-full resize-none rounded-sm bg-transparent outline-none focus-visible:ring-2 focus-visible:ring-ring"
                />
              ) : (
                <span className="break-words">{page.title}</span>
              )}
            </h1>
          </div>
          <StatusLine page={page} draft={draft} editable={editable} />
          <div className="mb-4 grid gap-2 empty:hidden">
            <PageLabels page={page} />
            <PageCheck page={page} draft={draft} editable={editable} content={content} />
          </div>
          {!editable && draft.dirty && <LostText value={draft.mine} />}

          {/* The heads of tables stay on the line above. */}
          <div ref={content} className="[--table-top:var(--covered)]">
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
                onHeadingLink={links.copyLink}
                liveIssues={liveIssues}
                onReady={onReady}
                onPictures={setPictures}
              />
            ) : page.body ? (
              <Markdown
                value={page.body}
                workspaceId={wiki.workspaceId}
                onHeadingLink={links.copyLink}
                liveIssues={liveIssues}
              />
            ) : (
              <p className="text-muted-foreground">{t("wiki.page.noText")}</p>
            )}
          </div>

          <div className="mt-6 grid grid-cols-1 gap-8">
            {editable && <AddLine page={page} pictures={pictures} />}
            <LinkedIssues page={page} />
            <LinkedFrom page={page} />
            <PageFiles
              page={page}
              text={shownText}
              onPutInText={
                editable && pictures
                  ? (file) => pictures.insert({ url: fileUrl(file.id), name: file.name })
                  : undefined
              }
            />
            <div data-print-comments="">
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
        </div>
      </SplitPage>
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
    </>
  );
}

function Outline({ headings, onJump }: { headings: Heading[]; onJump: (index: number) => void }) {
  // The top level stands on the edge, whichever level a text starts with.
  const top = Math.min(...headings.map((heading) => heading.level));
  return (
    <div className="print:hidden">
      <Section title={t("wiki.outline.title")}>
        <ul>
          {headings.map((heading) => (
            <li key={heading.index} style={{ paddingLeft: (heading.level - top) * 24 }}>
              <Link
                to="."
                search
                hash={heading.address}
                // The page finds the heading itself, also in a folded part.
                hashScrollIntoView={false}
                preload={false}
                title={heading.text}
                activeOptions={{ includeHash: true }}
                // Also when the address leads there already.
                onClick={(event) => isPlainClick(event) && onJump(heading.index)}
                className="block truncate rounded-sm py-1 text-left text-muted-foreground outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset"
              >
                {heading.text}
              </Link>
            </li>
          ))}
        </ul>
      </Section>
    </div>
  );
}

function PageByline({ page }: { page: Page }) {
  const wiki = useWiki();
  const editor = useFindUser(wiki.workspaceId)(page.updated_by);
  return (
    <span className="min-w-0 truncate">
      {t("wiki.page.updatedBy", { name: creditName(editor, page.imported_name) })}{" "}
      <RelativeTime value={page.updated_at} />
    </span>
  );
}

interface StatusLineProps {
  page: Page;
  draft: PageDraft;
  editable: boolean;
}

/** It covers what scrolls below it. */
const pinnedLineClass = "sticky top-0 z-10 border-border bg-background";

/**
 * Who changed the page last. While something is not saved, the same line says so, holds the buttons
 * for it and stays in view.
 */
function StatusLine({ page, draft, editable }: StatusLineProps) {
  const [discarding, setDiscarding] = useState(false);
  // A ticked box saves itself, so there is nothing to ask for.
  const changed = editable && draft.dirty && !draft.quiet;
  const pinned = changed || draft.titleMissing || Boolean(draft.error);
  const state = draft.saving
    ? t("wiki.save.saving")
    : changed
      ? t("wiki.save.unsaved")
      : draft.saved && t("wiki.save.saved");
  return (
    <div
      data-pinned={pinned || undefined}
      className={cn(statusLineClass, pinned && pinnedLineClass)}
    >
      <div className={cn(statusTextClass, !changed && statusWrapClass)}>
        {!changed && (
          <>
            <PageByline page={page} />
            {page.state === "draft" && (
              <span
                data-slot="badge"
                className="flex h-5 shrink-0 items-center rounded-md border px-1.5 text-foreground"
              >
                {t("wiki.state.draft")}
              </span>
            )}
            <PageState page={page} />
            <ReminderLine kind="page" id={page.id} />
          </>
        )}
        <p role="status" className={cn("shrink-0 empty:hidden", changed && "@max-xl:sr-only")}>
          {state}
        </p>
        {changed && !draft.conflict && (
          <>
            <Input
              aria-label={t("wiki.save.note")}
              placeholder={t("wiki.save.note")}
              maxLength={300}
              className="ml-auto min-w-0 flex-1 @xl:max-w-56"
              value={draft.note}
              onChange={(event) => draft.setNote(event.target.value)}
              onKeyDown={(event) => event.key === "Enter" && void draft.save()}
            />
            <Button
              variant="ghost"
              className="text-foreground"
              aria-label={t("wiki.save.discard")}
              onClick={() => setDiscarding(true)}
            >
              {t("wiki.save.discardShort")}
            </Button>
            <Button
              pending={draft.saving}
              disabled={draft.titleMissing || draft.tooLarge}
              onClick={() => void draft.save()}
            >
              {t("wiki.save.save")}
              <ShortcutKeys id="save" decorative className="@max-xl:hidden" />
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
