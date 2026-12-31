import { useParams } from "@tanstack/react-router";
import { VisitorWiki } from "../wiki";

/** /preview/wiki/$spaceId: what a visitor would get, shown to who may switch the wiki on. */
export default function PreviewWikiRoute() {
  const { spaceId = "", pageId } = useParams({ strict: false });
  return <VisitorWiki key={spaceId} spaceId={spaceId} pageId={pageId} preview />;
}
