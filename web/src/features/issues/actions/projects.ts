import type { QueryClient } from "@tanstack/react-query";
import { projectQuery } from "@/api/projects";
import type { Issue } from "@/api/types";

/** Finds the projects that are loaded, as those of every issue on screen are. */
export const findProject = (queryClient: QueryClient) => (issue: Issue) =>
  queryClient.getQueryData(projectQuery(issue.project_id).queryKey);
