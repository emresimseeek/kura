import { Plus } from "lucide-react";
import { type FormEvent, useState } from "react";
import { useAddHandover, useHandovers } from "@/api/issues";
import { limits } from "@/api/limits";
import type { Handover, HandoverInput, IssueDetail } from "@/api/types";
import { Markdown } from "@/components/editor";
import { ErrorState, FormError } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { PersonName } from "@/components/person-name";
import { RelativeTime } from "@/components/relative-time";
import { ListSkeleton } from "@/components/skeletons";
import { TextAreaField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import { UserAvatar } from "@/components/user-avatar";
import { AddButton, type IssuePart } from "@/features/issue-extras";
import { useDraft } from "@/hooks/use-draft";
import { t } from "@/i18n";
import { creditName } from "@/lib/credit";
import type { Lookup } from "../lookup";
import { Section } from "./parts";

const parts = ["done", "not_done", "location", "watch_out"] as const;

interface HandoverPartProps {
  issue: IssueDetail;
  lookup: Lookup;
  editable: boolean;
}

/** What the last one who worked on the issue left for whoever goes on. */
export function useHandoverPart({ issue, lookup, editable }: HandoverPartProps): IssuePart {
  const [writing, setWriting] = useState(false);
  const [earlier, setEarlier] = useState(false);
  const { handover: newest, handover_count: count } = issue;
  const write = () => setWriting(true);

  if (!newest && !writing) {
    const add = editable && <AddButton onClick={write}>{t("issues.handover.add")}</AddButton>;
    return { add, section: null };
  }
  const section = (
    <Section
      title={t("issues.handover.title")}
      actions={
        editable &&
        !writing && (
          <IconButton label={t("issues.handover.add")} onClick={write}>
            <Plus aria-hidden="true" />
          </IconButton>
        )
      }
    >
      <div className="grid grid-cols-1 gap-4">
        {writing && editable && (
          <HandoverForm issueId={issue.id} onDone={() => setWriting(false)} />
        )}
        {newest && <Note note={newest} lookup={lookup} />}
        {earlier && newest && <Earlier issueId={issue.id} newest={newest.id} lookup={lookup} />}
        {count > 1 && (
          <div className="-mt-2 pl-7 text-muted-foreground">
            <Button
              variant="ghost"
              size="sm"
              edge="start"
              aria-expanded={earlier}
              onClick={() => setEarlier(!earlier)}
            >
              {earlier
                ? t("issues.handover.hideEarlier")
                : t("issues.handover.showEarlier", { count: count - 1 })}
            </Button>
          </div>
        )}
      </div>
    </Section>
  );
  return { add: null, section };
}

function Earlier({ issueId, newest, lookup }: { issueId: string; newest: string; lookup: Lookup }) {
  const notes = useHandovers(issueId);
  if (notes.isPending) return <ListSkeleton rows={2} />;
  if (notes.isError) {
    return <ErrorState error={notes.error} onRetry={() => void notes.refetch()} className="py-4" />;
  }
  return notes.data
    .filter((note) => note.id !== newest)
    .map((note) => <Note key={note.id} note={note} lookup={lookup} />);
}

/** Stands like a comment: the text on the line of the name. */
function Note({ note, lookup }: { note: Handover; lookup: Lookup }) {
  const author = lookup.user(note.author_id);
  return (
    <article className="grid grid-cols-1 gap-1">
      <div className="flex min-h-6 items-center gap-2">
        <UserAvatar user={author} size="sm" decorative />
        {author ? (
          <PersonName user={author} className="font-medium" />
        ) : (
          <span className="truncate font-medium">{creditName(author, note.imported_name)}</span>
        )}
        <RelativeTime value={note.created_at} className="shrink-0 text-muted-foreground text-xs" />
      </div>
      <dl className="grid grid-cols-1 gap-2 pl-7">
        {parts
          .filter((part) => note[part])
          .map((part) => (
            <div
              key={part}
              className="grid grid-cols-1 @lg:grid-cols-[7rem_minmax(0,1fr)] @lg:gap-2"
            >
              <dt className="text-muted-foreground leading-[1.6]">
                {t(`issues.handover.${part}`)}
              </dt>
              <dd className="min-w-0">
                <Markdown value={note[part]} workspaceId={lookup.workspaceId} />
              </dd>
            </div>
          ))}
      </dl>
    </article>
  );
}

function HandoverForm({ issueId, onDone }: { issueId: string; onDone: () => void }) {
  const add = useAddHandover(issueId);
  const [draft, setDraft, draftSent] = useDraft<HandoverInput>(`handover.${issueId}`);
  const empty = !parts.some((part) => draft?.[part]?.trim());

  const submit = (event: FormEvent) => {
    event.preventDefault();
    if (!draft || empty) return;
    add.mutate(draft, {
      onSuccess: () => {
        draftSent(draft);
        onDone();
      },
    });
  };

  return (
    <form onSubmit={submit} className="grid grid-cols-1 gap-4 rounded-lg border p-3">
      {parts.map((part, index) => (
        <TextAreaField
          key={part}
          autoFocus={index === 0}
          label={t(`issues.handover.${part}`)}
          placeholder={t(`issues.handover.hint.${part}`)}
          maxLength={limits.handoverPart}
          value={draft?.[part] ?? ""}
          onChange={(event) => setDraft({ ...draft, [part]: event.target.value })}
        />
      ))}
      <FormError error={add.error} />
      <div className="flex justify-end gap-2">
        <Button
          type="button"
          variant="ghost"
          onClick={() => {
            setDraft(null);
            onDone();
          }}
        >
          {t("common.cancel")}
        </Button>
        <Button type="submit" variant="outline" pending={add.isPending} disabled={empty}>
          {t("issues.handover.save")}
        </Button>
      </div>
    </form>
  );
}
