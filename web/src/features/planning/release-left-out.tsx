import { useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { toast } from "sonner";
import { issueListQuery, useIssues } from "@/api/issues";
import { useChangeReleaseIssues } from "@/api/planning";
import { canManageProject, useUpdateProject } from "@/api/projects";
import type { Release } from "@/api/types";
import { Button } from "@/components/ui/button";
import { useProject } from "@/features/shell";
import { issueGroup, useFocusNext } from "@/hooks/use-focus-next";
import { t } from "@/i18n";
import { finishedQuery } from "./release-data";
import { shortName } from "./release-head";
import { IssueGroup } from "./release-issue-group";

/** As many as one request takes out again. */
const mostBack = 500;

/** The finished issues that are in no release, with the way into this one. Nothing without any. */
export function LeftOut({ release }: { release: Release }) {
  const project = useProject();
  const client = useQueryClient();
  const query = finishedQuery(project.id);
  const issues = useIssues(project.workspace_id, query).data?.items ?? [];
  const change = useChangeReleaseIssues(project.workspace_id, project.id);
  const update = useUpdateProject(project.id);
  const focusNext = useFocusNext();
  const [fetching, setFetching] = useState(false);
  if (issues.length === 0) return null;
  const short = shortName(release.name);

  const add = async () => {
    setFetching(true);
    const list = await client
      .fetchQuery(issueListQuery(project.workspace_id, query))
      .finally(() => setFetching(false));
    const changed = await change.mutateAsync({ id: release.id, add_done: true });
    focusNext(issueGroup);
    const ids = list.items.map((issue) => issue.id);
    toast.success(
      t("planning.release.added", { count: changed.issue_count - release.issue_count }),
      {
        action: ids.length <= mostBack && {
          label: t("issues.action.undo"),
          onClick: () => change.mutate({ id: release.id, remove: ids }),
        },
        // Who does this by hand may not know that it can happen by itself.
        cancel: canManageProject(project) &&
          !project.release_auto && {
            label: t("planning.release.always"),
            onClick: () => update.mutate({ release_auto: true }),
          },
      },
    );
  };
  return (
    <IssueGroup
      name={`releases.${release.id}.left-out`}
      // They were there before issues joined by themselves.
      title={t(
        project.release_auto ? "planning.release.leftOutEarlier" : "planning.release.leftOut",
        {
          count: issues.length,
        },
      )}
      counted
      issues={issues}
      first={6}
      folded
      actions={
        <Button
          variant="outline"
          size="sm"
          className="text-foreground"
          pending={fetching || change.isPending}
          onClick={() => void add().catch(() => {})}
        >
          {short
            ? t("planning.release.addToNamed", { name: short })
            : t("planning.release.addLeftOut")}
        </Button>
      }
    />
  );
}
