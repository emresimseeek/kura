import { useParams } from "@tanstack/react-router";
import { VisitorRelease, VisitorReleases } from "../releases";

/** /public/$projectId/releases, and one version below it, read without a session. */
export default function PublicReleasesRoute() {
  const { projectId = "", releaseId } = useParams({ strict: false });
  return releaseId ? (
    <VisitorRelease key={releaseId} projectId={projectId} releaseId={releaseId} />
  ) : (
    <VisitorReleases key={projectId} projectId={projectId} preview={false} />
  );
}
