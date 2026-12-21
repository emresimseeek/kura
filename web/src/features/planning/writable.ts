import type { Project } from "@/api/types";

export function canWrite(project: Pick<Project, "access" | "archived_at">): boolean {
  return project.access !== "read" && project.archived_at === null;
}
