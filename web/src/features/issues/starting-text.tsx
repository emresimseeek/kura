import { useState } from "react";
import type { ProjectStandard, Standard } from "@/api/types";
import { Button } from "@/components/ui/button";
import { hasHeadings, intoStandard, noStandard } from "@/features/standards";
import { t } from "@/i18n";

interface StartingTextOptions {
  /** Of every type in the project. */
  standards: ProjectStandard[];
  typeId: string | undefined;
  /** The text of the chosen template. It takes the place of the one of the standard. */
  template: string | undefined;
  /** The type that a restored text was written for. */
  startedFor: string | undefined;
  /** What someone wrote. Undefined for as long as the text it starts with is untouched. */
  own: string | undefined;
  setOwn: (text: string | undefined, typeId: string | undefined) => void;
}

/**
 * The text of a new issue. It starts with the template or the standard of the type and follows them
 * until someone writes. From then on nothing replaces it without asking: the sections of another
 * type and the text of a template are offered.
 */
export function useStartingText({
  standards,
  typeId,
  template,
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
  /** A template was chosen after someone had written. */
  const [waiting, setWaiting] = useState(false);
  const [replaced, setReplaced] = useState<{ text: string; form: Standard }>();

  const text = own ?? (cleared ? "" : template || standard.body);
  const templateOffered = waiting && own !== undefined && Boolean(template);
  const offered =
    own !== undefined &&
    !templateOffered &&
    declined !== typeId &&
    form.body !== standard.body &&
    !hasHeadings(own, standard.sections);

  const settle = () => {
    setCleared(false);
    setDeclined(undefined);
    setAdopted(undefined);
    setWaiting(false);
    setReplaced(undefined);
  };
  const setText = (next: string) => {
    if (own === undefined) {
      if (next === text) return;
      setForm(standard);
    }
    const empty = next.trim() === "";
    setCleared(empty);
    setOwn(empty ? undefined : next, typeId);
  };
  /** The sections of a standard alone are nobody's words, and give way to those of the next type. */
  const written = (id: string | undefined) => {
    const next = standardOf(id);
    return own !== undefined && intoStandard(own, next, form) !== intoStandard("", next)
      ? own
      : undefined;
  };

  return {
    standard,
    text,
    /** What to save. The text of the standard alone counts as no text. */
    written: text.trim() === standard.body.trim() ? "" : text,
    setText,
    /** Call it when another type is chosen. */
    changeType: (id: string) => {
      settle();
      setOwn(written(id), id);
    },
    /** Call it when a template is chosen. Returns what stays of the text that someone wrote. */
    changeTemplate: (next: string | undefined, id: string | undefined): string | undefined => {
      const kept = written(id);
      settle();
      setWaiting(Boolean(next) && next?.trim() !== kept?.trim());
      return kept;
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
    templateOffered,
    takeTemplate: () => {
      setReplaced({ text, form });
      setWaiting(false);
      setOwn(undefined, typeId);
    },
    keepText: () => setWaiting(false),
    /** The text of the template just took the place of another, and nothing was written since. */
    canTakeBack: replaced !== undefined && own === undefined && !cleared,
    takeBack: () => {
      if (!replaced) return;
      setForm(replaced.form);
      setReplaced(undefined);
      setOwn(replaced.text, typeId);
    },
    /** For the next issue. */
    startAgain: settle,
  };
}

interface Offer {
  text: string;
  no: [label: string, run: () => void];
  yes?: [label: string, run: () => void];
}

function offerOf(body: ReturnType<typeof useStartingText>, type: string): Offer | undefined {
  if (body.templateOffered) {
    return {
      text: t("issues.template.useText"),
      no: [t("standards.new.keep"), body.keepText],
      yes: [t("issues.template.use"), body.takeTemplate],
    };
  }
  if (body.canTakeBack) {
    return {
      text: t("issues.template.used"),
      no: [t("standards.new.putBack"), body.takeBack],
    };
  }
  if (body.offered) {
    return {
      text: t("standards.new.offer", { type }),
      no: [t("standards.new.keep"), body.decline],
      yes: [t("standards.new.adopt"), body.adopt],
    };
  }
  if (!body.canPutBack) return undefined;
  return {
    text: t("standards.new.adopted", { type }),
    no: [t("standards.new.putBack"), body.putBack],
  };
}

/** Asks what should happen to a text that was written before the type or the template was chosen. */
export function TextOffer({
  body,
  typeName,
}: {
  body: ReturnType<typeof useStartingText>;
  typeName: string;
}) {
  const offer = offerOf(body, typeName);
  if (!offer) return null;
  const { text, no, yes } = offer;
  return (
    <div role="status" className="flex flex-wrap items-center gap-x-2 gap-y-1">
      <p className="min-w-0 text-muted-foreground">{text}</p>
      {/* The answers stay together where they need a line of their own. */}
      <div className="ml-auto flex gap-2">
        <Button type="button" variant="ghost" size="sm" onClick={no[1]}>
          {no[0]}
        </Button>
        {yes && (
          <Button type="button" variant="outline" size="sm" onClick={yes[1]}>
            {yes[0]}
          </Button>
        )}
      </div>
    </div>
  );
}
