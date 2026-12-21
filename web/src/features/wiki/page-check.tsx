import type { RefObject } from "react";
import type { Page, StandardMissing } from "@/api/types";
import { useTemplates } from "@/api/wiki";
import {
  addSection,
  Checklist,
  jumpSoon,
  jumpTo,
  missingSections,
  noStandard,
} from "@/features/standards";
import { useWiki } from "./space";
import type { PageDraft } from "./use-page-draft";

/** The required sections that a page still lacks. They follow the text while someone types. */
export function PageCheck({
  page,
  draft,
  editable,
  content,
}: {
  page: Page;
  draft: PageDraft;
  editable: boolean;
  /** Holds the text. */
  content: RefObject<HTMLElement | null>;
}) {
  const wiki = useWiki();
  const templates = useTemplates(wiki.workspaceId).data;
  if (!wiki.standardsOn) return null;

  const standard = templates?.find((item) => item.id === page.template_id) ?? noStandard;
  const missing = draft.dirty
    ? missingSections(draft.text, standard.sections)
    : page.standard_missing;
  const jump = (item: StandardMissing) => {
    if (jumpTo(content.current, item)) return;
    draft.setText(addSection(draft.text, standard, item.name));
    jumpSoon(() => content.current, item);
  };
  return <Checklist missing={missing} onJump={editable ? jump : undefined} />;
}
