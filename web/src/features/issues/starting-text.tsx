import { useState } from "react";
import type { ProjectStandard, Standard } from "@/api/types";
import { Button } from "@/components/ui/button";
import { hasHeadings, intoStandard, noStandard } from "@/features/standards";
import { t } from "@/i18n";

interface StartingTextOptions {
  /** Of every type in the project. */
  standards: ProjectStandard[];
  typeId: string | undefined;
  /** The type that a restored text was written for. */
  startedFor: string | undefined;
  /** What someone wrote. Undefined for as long as the text of the standard is untouched. */
  own: string | undefined;
  setOwn: (text: string | undefined, typeId: string | undefined) => void;
}

/**
 * The text of a new issue. It starts with the standard of the type and follows the type until
 * someone writes. From then on nothing replaces it, and the sections of another type are offered.
 */
export function useStartingText({
  standards,
  typeId,
  startedFor,
  own,
  setOwn,
}: StartingTextOptions) {
  const standardOf = (id: string | undefined): Standard =>
    standards.find((item) => item.type_id === id) ?? noStandard;
  const standard = standardOf(typeId);
  /** The standard whose sections are in the text. */
  const [form, setForm] = useState(() => standardOf(startedFor));
  /** Someone removed all of the text and wants it empty. */
  const [cleared, setCleared] = useState(false);
  const [declined, setDeclined] = useState<string>();
  const [adopted, setAdopted] = useState<{ text: string; before: string; form: Standard }>();

  const text = own ?? (cleared ? "" : standard.body);
  const offered =
    own !== undefined &&
    declined !== typeId &&
    form.body !== standard.body &&
    !hasHeadings(own, standard.sections);

  const setText = (next: string) => {
    if (own === undefined) {
      if (next === text) return;
      setForm(standard);
    }
    const empty = next.trim() === "";
    setCleared(empty);
    setOwn(empty ? undefined : next, typeId);
  };

  return {
    standard,
    text,
    /** What to save. The text of the standard alone counts as no text. */
    written: text.trim() === standard.body.trim() ? "" : text,
    setText,
    /** Call it when another type is chosen. */
    changeType: (id: string) => {
      const next = standardOf(id);
      const written = own !== undefined && intoStandard(own, next, form) !== intoStandard("", next);
      setCleared(false);
      setDeclined(undefined);
      setAdopted(undefined);
      setOwn(written ? own : undefined, id);
    },
    offered,
    adopt: () => {
      const next = intoStandard(text, standard, form);
      setAdopted({ text: next, before: text, form });
      setForm(standard);
      setOwn(next, typeId);
    },
    decline: () => setDeclined(typeId),
    /** The sections were just added, and nothing was written since. */
    canPutBack: adopted !== undefined && adopted.text === own,
    putBack: () => {
      if (!adopted) return;
      setForm(adopted.form);
      setDeclined(typeId);
      setAdopted(undefined);
      setOwn(adopted.before, typeId);
    },
    /** For the next issue. */
    startAgain: () => {
      setCleared(false);
      setDeclined(undefined);
      setAdopted(undefined);
    },
  };
}

/** Asks whether the sections of the chosen type should join a text that was written already. */
export function StandardOffer({
  body,
  typeName,
}: {
  body: ReturnType<typeof useStartingText>;
  typeName: string;
}) {
  if (!body.offered && !body.canPutBack) return null;
  return (
    <div role="status" className="flex flex-wrap items-center gap-x-2 gap-y-1">
      <p className="mr-auto min-w-0 text-muted-foreground">
        {t(body.offered ? "standards.new.offer" : "standards.new.adopted", { type: typeName })}
      </p>
      {body.offered ? (
        <>
          <Button type="button" variant="ghost" size="sm" onClick={body.decline}>
            {t("standards.new.keep")}
          </Button>
          <Button type="button" variant="outline" size="sm" onClick={body.adopt}>
            {t("standards.new.adopt")}
          </Button>
        </>
      ) : (
        <Button type="button" variant="ghost" size="sm" onClick={body.putBack}>
          {t("standards.new.putBack")}
        </Button>
      )}
    </div>
  );
}
