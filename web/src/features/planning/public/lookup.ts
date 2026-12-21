import type { PublicIssue, PublicProject } from "@/api/types";

/** What an issue of a public project refers to by ID. */
export function publicLookup(project: PublicProject) {
  const statuses = new Map(project.statuses.map((status) => [status.id, status]));
  const types = new Map(project.types.map((type) => [type.id, type]));
  return {
    status: (issue: PublicIssue) => statuses.get(issue.status_id),
    type: (issue: PublicIssue) => types.get(issue.type_id),
    labels: (issue: PublicIssue) =>
      project.labels.filter((label) => issue.label_ids.includes(label.id)),
  };
}

export type PublicLookup = ReturnType<typeof publicLookup>;
