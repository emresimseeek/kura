import { useParams } from "@tanstack/react-router";
import { VisitorWiki } from "../wiki";

/** /public/spaces/$spaceId and its pages: a public wiki, read without a session. */
export default function PublicWikiRoute() {
  const { spaceId = "", pageId } = useParams({ strict: false });
  return <VisitorWiki key={spaceId} spaceId={spaceId} pageId={pageId} preview={false} />;
}
