import { useQueryClient } from "@tanstack/react-query";
import { use, useEffect, useEffectEvent, useRef, useState } from "react";
import { useSaveIssueTexts, useUploadFile } from "@/api/issues";
import { limits } from "@/api/limits";
import type { IssueDetail } from "@/api/types";
import { Editor, Markdown } from "@/components/editor";
import { FormError } from "@/components/error-state";
import { TextConflict } from "@/components/text-conflict";
import { Button } from "@/components/ui/button";
import { Textarea } from "@/components/ui/textarea";
import { useTextDraft } from "@/hooks/use-draft";
import { useShortcut } from "@/hooks/use-shortcut";
import { t } from "@/i18n";
import { openNewIssue } from "../new-issue";
import { SurfaceContext } from "./parts";

const saveDelay = 800;

/** The title and description, saved a moment after typing stops and when the issue is closed. */
export function useIssueTexts(issue: IssueDetail) {
  const queryClient = useQueryClient();
  const update = useSaveIssueTexts();
  const draft = useTextDraft({
    name: `issue.${issue.id}`,
    current: { title: issue.title, text: issue.description, revision: issue.revision },
    save: ({ text, ...change }) =>
      update.mutateAsync({ id: issue.id, ...change, description: text }),
    reload: () => queryClient.invalidateQueries({ queryKey: ["issue"] }),
  });
  const content = `${draft.title}\n${draft.text}`;
  // After a failure it waits for the next edit or for "Try again".
  const [failed, setFailed] = useState<string>();
  const waiting =
    draft.dirty &&
    !draft.conflict &&
    !draft.saving &&
    draft.title.trim() !== "" &&
    failed !== content;

  const save = async () => {
    const saved = await draft.save();
    setFailed(saved ? undefined : content);
  };
  const flush = useEffectEvent(() => {
    if (waiting) void save();
  });

  // biome-ignore lint/correctness/useExhaustiveDependencies: every edit starts the pause again
  useEffect(() => {
    if (!waiting) return;
    const timer = setTimeout(() => flush(), saveDelay);
    return () => clearTimeout(timer);
  }, [waiting, content]);
  useEffect(() => () => flush(), []);

  return {
    ...draft,
    retry: () => void save(),
    /** For leaving a field. */
    saveNow: () => {
      if (waiting) void save();
    },
  };
}

type IssueTexts = ReturnType<typeof useIssueTexts>;

/** The title as the heading of the issue. E puts the cursor in it. */
export function TitleField({ texts, editable }: { texts: IssueTexts; editable: boolean }) {
  const input = useRef<HTMLTextAreaElement>(null);
  const empty = !texts.title.trim();
  // Beside another screen, that screen has the h1.
  const Heading = use(SurfaceContext) === "page" ? "h1" : "h2";

  useShortcut(
    "e",
    () => {
      input.current?.focus();
      input.current?.select();
    },
    { enabled: editable },
  );

  if (!editable) {
    return (
      <Heading className="break-words font-semibold text-lg tracking-tight">{texts.title}</Heading>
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
        aria-invalid={empty}
        value={texts.title}
        className="-mx-2.5 min-h-9 w-[calc(100%+1.25rem)] resize-none border-transparent py-1 font-semibold text-lg tracking-tight hover:border-input md:text-lg dark:bg-transparent"
        onChange={(event) => texts.setTitle(event.target.value.replaceAll("\n", " "))}
        onBlur={texts.saveNow}
        onKeyDown={(event) => {
          if (event.nativeEvent.isComposing) return;
          if (event.key !== "Enter" && event.key !== "Escape") return;
          event.preventDefault();
          event.currentTarget.blur();
        }}
      />
      {empty && (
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
  const upload = useUpload(issue.id);

  if (!editable) {
    return issue.description ? (
      <Markdown value={issue.description} workspaceId={workspaceId} />
    ) : (
      <p className="text-muted-foreground">{t("issues.description.none")}</p>
    );
  }
  return (
    <div className="grid gap-2">
      <SaveState issue={issue} texts={texts} workspaceId={workspaceId} />
      <Editor
        value={texts.text}
        onChange={texts.setText}
        onSubmit={texts.saveNow}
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

/** Stores files that are pasted into or dropped on an editor. */
export function useUpload(issueId: string) {
  const upload = useUploadFile(issueId, { silent: false });
  return async (file: File) => {
    const stored = await upload.mutateAsync(file);
    return { url: stored.url, name: stored.name };
  };
}

function SaveState({ issue, texts, workspaceId }: Omit<DescriptionFieldProps, "editable">) {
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
  if (texts.error) {
    return (
      <div className="flex flex-wrap items-center gap-2">
        <FormError error={texts.error} />
        <Button variant="outline" size="sm" onClick={texts.retry}>
          {t("common.retry")}
        </Button>
      </div>
    );
  }
  return (
    <p role="status" className="sr-only">
      {texts.saving && t("issues.draft.saving")}
    </p>
  );
}
