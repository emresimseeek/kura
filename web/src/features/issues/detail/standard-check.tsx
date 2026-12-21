import type { RefObject } from "react";
import { useProjectStandards } from "@/api/standards";
import type { IssueDetail, ProjectDetail, StandardMissing } from "@/api/types";
import {
  addSection,
  Checklist,
  jumpSoon,
  jumpTo,
  missingSections,
  noStandard,
} from "@/features/standards";
import type { TextDraft } from "@/hooks/use-draft";

/** What the standard of the type still asks for. Sections follow the text while someone types. */
export function StandardCheck({
  issue,
  project,
  texts,
  editable,
  root,
}: {
  issue: IssueDetail;
  project: ProjectDetail;
  texts: Pick<TextDraft, "text" | "dirty" | "setText">;
  editable: boolean;
  /** Holds the text and the fields. */
  root: RefObject<HTMLElement | null>;
}) {
  const on = project.standards_enabled;
  const standards = useProjectStandards(on ? project.id : undefined).data;
  if (!on) return null;

  const standard = standards?.find((item) => item.type_id === issue.type_id) ?? noStandard;
  const missing = texts.dirty
    ? [
        ...missingSections(texts.text, standard.sections),
        ...issue.standard_missing.filter((item) => item.kind === "field"),
      ]
    : issue.standard_missing;

  const jump = (item: StandardMissing) => {
    if (jumpTo(root.current, item) || item.kind === "field") return;
    texts.setText(addSection(texts.text, standard, item.name));
    jumpSoon(() => root.current, item);
  };
  return (
    <Checklist missing={missing} fields={project.fields} onJump={editable ? jump : undefined} />
  );
}
