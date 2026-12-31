import { useParams } from "@tanstack/react-router";
import { VisitorReleases } from "../releases";

/** /preview/releases/$projectId: the release notes as a visitor would get them. */
export default function PreviewReleasesRoute() {
  const { projectId = "" } = useParams({ strict: false });
  return <VisitorReleases key={projectId} projectId={projectId} preview />;
}
