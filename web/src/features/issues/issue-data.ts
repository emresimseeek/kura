import type { QueryClient } from "@tanstack/react-query";
import { commentsQuery } from "@/api/discussion";
import { issueQuery, timeQuery } from "@/api/issues";
import { releasesQuery } from "@/api/planning";
import { projectQuery } from "@/api/projects";
import { atHand } from "@/api/query-client";

/** Loads everything that an open issue shows. ref is an ID or a key. */
export async function loadIssue(client: QueryClient, workspaceId: string, ref: string) {
  const { id, project_id } = await atHand(client, issueQuery(workspaceId, ref));
  await Promise.all([
    client.prefetchQuery(projectQuery(project_id)),
    client.prefetchQuery(releasesQuery(project_id)),
    client.prefetchQuery(commentsQuery({ kind: "issue", id })),
    client.prefetchQuery(timeQuery(id)),
  ]);
}

/** Loads only the issue itself, for the pointer that rests on it. */
export const loadIssueText = (client: QueryClient, workspaceId: string, ref: string) =>
  client.prefetchQuery(issueQuery(workspaceId, ref));
