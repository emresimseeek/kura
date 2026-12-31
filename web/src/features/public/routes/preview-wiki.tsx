import { useParams, useSearch } from "@tanstack/react-router";
import { useMemo } from "react";
import { VisitorWiki } from "../wiki";

/**
 * /preview/wiki/$spaceId: what a visitor would get, shown to who may switch the wiki on. With
 * `with_page` it is about the switch of that page instead.
 */
export default function PreviewWikiRoute() {
  const { spaceId = "", pageId } = useParams({ strict: false });
  const { with_page, with_children } = useSearch({ strict: false });
  const mark = useMemo(
    () => (with_page ? { with_page, with_children } : undefined),
    [with_page, with_children],
  );
  return <VisitorWiki key={spaceId} spaceId={spaceId} pageId={pageId} mark={mark} preview />;
}
