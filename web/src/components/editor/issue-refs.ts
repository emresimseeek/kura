import { type UseQueryResult, useQueries, useQuery } from "@tanstack/react-query";
import { useMemo } from "react";
import { issueListQuery, issueQuery } from "@/api/issues";
import { limits } from "@/api/limits";
import { projectQuery, projectsQuery } from "@/api/projects";
import type { IssueDetail, IssueList, Status } from "@/api/types";
import { colorValue } from "@/lib/colors";

/** What a chip shows next to an issue key. */
export interface IssueRef {
  title: string;
  status: Pick<Status, "name" | "category" | "color"> | null;
}

export type IssueRefs = ReadonlyMap<string, IssueRef>;

/** A text with more keys than this, such as release notes, loads their issues as lists. */
const mostSingle = 20;

const issuesOf = (results: UseQueryResult<IssueDetail>[]) =>
  results.flatMap(({ data }) =>
    data ? [{ title: data.title, statusId: data.status_id, projectId: data.project_id }] : [null],
  );

const listedOf = (results: UseQueryResult<IssueList>[]) =>
  results.flatMap(({ data }) =>
    (data?.items ?? []).map(({ key, title, status_id, project_id }) => ({
      key,
      title,
      statusId: status_id,
      projectId: project_id,
    })),
  );

/** The keys in parts that one query takes. */
const parts = (all: string[]) =>
  Array.from({ length: Math.ceil(all.length / limits.queryKeys) }, (_, index) =>
    all.slice(index * limits.queryKeys, (index + 1) * limits.queryKeys),
  );

const statusesOf = (results: { data?: { statuses: Status[] } }[]) =>
  results.flatMap(({ data }) => data?.statuses ?? []);

/**
 * Titles and statuses of the issues behind these keys. A key that belongs to no project here, such
 * as UTF-8, is not asked for, and an issue the reader cannot see is left out.
 */
export function useIssueRefs(workspaceId: string | undefined, found: readonly string[]): IssueRefs {
  const { data: projects } = useQuery({
    ...projectsQuery(workspaceId ?? ""),
    enabled: Boolean(workspaceId) && found.length > 0,
  });
  const known = useMemo(() => {
    const prefixes = new Set(projects?.map((project) => project.key));
    return found.filter((key) => prefixes.has(key.slice(0, key.lastIndexOf("-"))));
  }, [projects, found]);

  const many = known.length > mostSingle;
  const single = useQueries({
    queries: many ? [] : known.map((key) => issueQuery(workspaceId ?? "", key)),
    combine: issuesOf,
  });
  const listed = useQueries({
    queries: many ? parts(known).map((key) => issueListQuery(workspaceId ?? "", { key })) : [],
    combine: listedOf,
  });
  const issues = useMemo(() => {
    if (!many) return single;
    const byKey = new Map(listed.map((issue) => [issue.key, issue]));
    return known.map((key) => byKey.get(key) ?? null);
  }, [many, known, single, listed]);
  const projectIds = [...new Set(issues.flatMap((issue) => (issue ? [issue.projectId] : [])))];
  const statuses = useQueries({
    queries: projectIds.map((id) => projectQuery(id)),
    combine: statusesOf,
  });

  return useMemo(() => {
    const refs = new Map<string, IssueRef>();
    for (const [i, key] of known.entries()) {
      const issue = issues[i];
      if (!issue) continue;
      const status = statuses.find(({ id }) => id === issue.statusId) ?? null;
      refs.set(key, { title: issue.title, status });
    }
    return refs;
  }, [known, issues, statuses]);
}

/**
 * What an element of the class issue-chip needs. The styles draw the icon and the title, which is
 * left out where the text after the key says it already.
 */
export function chipAttributes({ title, status }: IssueRef, after = "") {
  return {
    title: status ? `${title} · ${status.name}` : title,
    "data-title": after.trimStart().startsWith(title) ? undefined : title,
    "data-category": status?.category,
  };
}

/** The value of --status, which colors the icon of a chip. */
export function chipColor({ status }: IssueRef): string {
  return colorValue(status?.color ?? "");
}
