import { useQueryClient } from "@tanstack/react-query";
import { use, useRef, useState } from "react";
import { toast } from "sonner";
import { useAttach } from "@/api/discussion";
import { issueQuery, useSaveIssueTexts } from "@/api/issues";
import { byteLength, limits } from "@/api/limits";
import type { IssueDetail } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { Editor, Markdown } from "@/components/editor";
import { FormError } from "@/components/error-state";
import { ShortcutKeys } from "@/components/shortcut-keys";
import { TextConflict } from "@/components/text-conflict";
import { Button } from "@/components/ui/button";
import { Textarea } from "@/components/ui/textarea";
import { useTextDraft } from "@/hooks/use-draft";
import { useShortcut } from "@/hooks/use-shortcut";
import { t } from "@/i18n";
import { openNewIssue } from "../new-issue";
import { SurfaceContext } from "./parts";

/** Whether later texts from GitHub replace the one here. */
const followsGitHub = ({ github }: IssueDetail) => github?.follows && github.text_from === "github";

/**
 * The title is saved when its field is left, the description only on request. Unsaved text is
 * kept in the browser.
 */
export function useIssueTexts(issue: IssueDetail) {
  const queryClient = useQueryClient();
  const update = useSaveIssueTexts();
  const saveTicks = useSaveIssueTexts({ background: true });
  const draft = useTextDraft({
    name: `issue.${issue.id}`,
    current: { title: issue.title, text: issue.description, revision: issue.revision },
    save: ({ text, ...change }) =>
      update.mutateAsync({ id: issue.id, ...change, description: text }),
    reload: () => queryClient.invalidateQueries({ queryKey: ["issue"] }),
    // It would end that the text follows GitHub, which nobody should do unasked.
    ticks: followsGitHub(issue)
      ? undefined
      : {
          save: ({ text, revision }) =>
            saveTicks.mutateAsync({ id: issue.id, description: text, revision }),
          load: async () => {
            // It may be on screen by its key, while this asks by its ID.
            await queryClient.invalidateQueries({ queryKey: ["issue"] });
            const now = await queryClient.fetchQuery({ ...issueQuery("", issue.id), staleTime: 0 });
            return { title: now.title, text: now.description, revision: now.revision };
          },
          onLost: () => toast.info(t("issues.draft.tickAgain")),
        },
  });
  /** Changes when the text is thrown away, so that the editor starts again. */
  const [generation, setGeneration] = useState(0);
  const titleMissing = draft.title.trim() === "";
  const tooLarge = byteLength(draft.text) > limits.textBytes;

  return {
    ...draft,
    editorKey: generation + draft.restarts,
    titleMissing,
    tooLarge,
    saveTitle: () => {
      if (!titleMissing) void draft.saveTitle();
    },
    save: () => {
      if (!titleMissing && !tooLarge) void draft.save();
    },
    discard: () => {
      draft.discard();
      setGeneration((value) => value + 1);
    },
  };
}

type IssueTexts = ReturnType<typeof useIssueTexts>;

/** The title as the heading of the issue. E puts the cursor in it. */
export function TitleField({
  issue,
  texts,
  editable,
}: {
  issue: IssueDetail;
  texts: IssueTexts;
  editable: boolean;
}) {
  const input = useRef<HTMLTextAreaElement>(null);
  const cancelled = useRef(false);
  // Beside another screen, that screen has the h1.
  const Heading = use(SurfaceContext) === "page" ? "h1" : "h2";

  useShortcut(
    "editTitle",
    () => {
      input.current?.focus();
      input.current?.select();
    },
    { enabled: editable },
  );

  if (!editable) {
    return (
      <Heading className="break-words py-0.5 font-semibold text-lg tracking-tight">
        {texts.title}
      </Heading>
    );
  }
  return (
    <div className="grid gap-1">
      <Heading className="sr-only">{texts.title}</Heading>
      <Textarea
        ref={input}
        rows={1}
        maxLength={limits.title}
        aria-label={t("issues.field.title")}
        aria-keyshortcuts="E"
        aria-invalid={texts.titleMissing}
        value={texts.title}
        className="pull-start min-h-8 w-[calc(100%+2*var(--pull))] resize-none border-transparent py-px font-semibold text-lg tracking-tight [--pull:11px] hover:border-input md:text-lg dark:bg-transparent"
        onChange={(event) => texts.setTitle(event.target.value.replaceAll("\n", " "))}
        onBlur={() => {
          if (!cancelled.current) texts.saveTitle();
          cancelled.current = false;
        }}
        onKeyDown={(event) => {
          if (event.nativeEvent.isComposing) return;
          if (event.key !== "Enter" && event.key !== "Escape") return;
          event.preventDefault();
          if (event.key === "Escape") {
            cancelled.current = true;
            texts.setTitle(issue.title);
          }
          event.currentTarget.blur();
        }}
      />
      {texts.titleMissing && (
        <p role="alert" className="text-destructive text-xs">
          {t("issues.draft.titleRequired")}
        </p>
      )}
    </div>
  );
}

interface DescriptionFieldProps {
  issue: IssueDetail;
  texts: IssueTexts;
  editable: boolean;
  workspaceId: string;
}

export function DescriptionField({ issue, texts, editable, workspaceId }: DescriptionFieldProps) {
  const upload = useAttach({ kind: "issue", id: issue.id });

  if (!editable) {
    return issue.description ? (
      <Markdown value={issue.description} workspaceId={workspaceId} />
    ) : (
      <p className="text-muted-foreground">{t("issues.description.none")}</p>
    );
  }
  return (
    // Only as high as the text, with the first line where it stands without the editor. The scroll bar
    // of a table stays above the line with the save button, which has two rows where it is narrow.
    <div className="grid grid-cols-1 gap-2 has-data-pinned:[--table-bottom:2.75rem] @max-xl:has-data-pinned:[--table-bottom:4.25rem] [&_.rich-text]:min-h-6">
      <Editor
        key={texts.editorKey}
        value={texts.text}
        onChange={texts.setText}
        onSubmit={texts.save}
        placeholder={t("issues.description.placeholder")}
        workspaceId={workspaceId}
        onUpload={upload}
        onSelectionAction={async ({ text, replace }) => {
          const created = await openNewIssue({
            projectId: issue.project_id,
            ...splitSelection(text),
          });
          if (created) replace(created.key);
        }}
      />
      <SaveState issue={issue} texts={texts} workspaceId={workspaceId} />
    </div>
  );
}

/** The first line becomes the title, the rest the description. */
function splitSelection(text: string): { title: string; description: string } {
  const [first = "", ...rest] = text.trim().split("\n");
  return {
    title: first.replace(/^[#>*\-\s]+/, "").slice(0, limits.title),
    description: rest.join("\n").trim(),
  };
}

/** What to do with unsaved text. Below the text, so that it does not move while typing. */
function SaveState({ issue, texts, workspaceId }: Omit<DescriptionFieldProps, "editable">) {
  const [discarding, setDiscarding] = useState(false);
  // A ticked box saves itself.
  if (!texts.dirty || texts.quiet) return null;
  if (texts.conflict) {
    return (
      <>
        <TextConflict draft={texts} />
        <details>
          <summary className="w-fit cursor-pointer rounded-sm text-muted-foreground outline-none focus-visible:ring-2 focus-visible:ring-ring">
            {t("issues.draft.showTheirs")}
          </summary>
          <div className="mt-2 max-h-60 overflow-y-auto rounded-lg border p-3">
            <p className="font-medium">{issue.title}</p>
            <Markdown value={issue.description} workspaceId={workspaceId} />
          </div>
        </details>
      </>
    );
  }
  return (
    <div data-pinned className="sticky bottom-0 z-10 grid gap-2 bg-background py-2">
      {texts.tooLarge && (
        <p role="alert" className="text-destructive">
          {t("issues.draft.tooLarge")}
        </p>
      )}
      <FormError error={texts.error} />
      <div className="flex flex-wrap items-center justify-end gap-2">
        <p role="status" className="mr-auto text-muted-foreground text-xs @max-xl:w-full">
          {t(
            texts.saving
              ? "issues.draft.saving"
              : followsGitHub(issue)
                ? "git.issue.stopsFollowing"
                : "issues.draft.unsaved",
          )}
        </p>
        <Button variant="ghost" size="sm" onClick={() => setDiscarding(true)}>
          {t("issues.draft.discard")}
        </Button>
        <Button
          size="sm"
          pending={texts.saving}
          disabled={texts.titleMissing || texts.tooLarge}
          onClick={texts.save}
        >
          {t("common.save")}
          <ShortcutKeys id="submit" decorative />
        </Button>
      </div>
      <ConfirmDialog
        open={discarding}
        onOpenChange={setDiscarding}
        title={t("issues.draft.discardTitle")}
        description={t("issues.draft.discardDescription")}
        confirmLabel={t("issues.draft.discard")}
        onConfirm={texts.discard}
      />
    </div>
  );
}
