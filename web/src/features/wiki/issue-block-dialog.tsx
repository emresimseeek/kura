import { type FormEvent, useState } from "react";
import { useProjects } from "@/api/projects";
import { LabeledChoice } from "@/components/choice";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogBody,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { FilterChoice } from "@/features/issues";
import { changeFilters, type IssueFilters } from "@/features/issues/filter-values";
import { projectSorts } from "@/features/issues/views";
import { t } from "@/i18n";
import { type IssueBlockQuery, onlyProject } from "./issue-query";
import { useWiki } from "./space";

interface IssueBlockDialogProps {
  query: IssueBlockQuery;
  onSave: (query: IssueBlockQuery) => void;
  onClose: () => void;
}

/** Chooses what a list of issues in a page shows. The page itself is saved as always. */
export default function IssueBlockDialog({ query, onSave, onClose }: IssueBlockDialogProps) {
  const { workspaceId } = useWiki();
  const [{ filters, sort = "rank", order, limit }, setChosen] = useState(query);
  const change = (next: Partial<IssueBlockQuery>) =>
    setChosen((before) => ({ ...before, ...next }));
  const projects = useProjects(workspaceId).data ?? [];
  const projectId = onlyProject(filters);
  // Several projects, which only the text can name, stand among the other filters.
  const several = filters.project_id !== undefined && projectId === undefined;
  const { project_id: _, ...others } = filters;
  const isListed = projects.some((project) => project.id === projectId);

  const submit = (event: FormEvent) => {
    event.preventDefault();
    onSave({ filters, sort: sort === "rank" ? undefined : sort, order, limit });
    onClose();
  };

  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent aria-describedby={undefined}>
        <form onSubmit={submit} className="contents">
          <DialogHeader>
            <DialogTitle>{t("wiki.issueBlock.change")}</DialogTitle>
          </DialogHeader>
          <DialogBody>
            <LabeledChoice
              label={t("issues.field.project")}
              value={projectId ?? ""}
              onChange={(id) => change({ filters: inProject(filters, id) })}
              options={[
                { value: "", label: t("planning.search.allProjects") },
                ...projects.map((project) => ({ value: project.id, label: project.name })),
                ...(projectId && !isListed
                  ? [{ value: projectId, label: t("issues.filter.unknown") }]
                  : []),
              ]}
            />
            {query.filters.q !== undefined && (
              <TextField
                label={t("issues.filter.search")}
                value={filters.q ?? ""}
                onChange={(event) =>
                  change({ filters: { ...filters, q: event.target.value || undefined } })
                }
              />
            )}
            <div className="grid grid-cols-1 gap-2">
              <span className="font-medium leading-none">{t("wiki.issueBlock.filters")}</span>
              <FilterChoice
                workspaceId={workspaceId}
                projectId={projectId}
                // One project has the field above, and would be an unknown filter here.
                filters={several ? filters : others}
                onChange={(next) =>
                  change({
                    filters: several
                      ? next
                      : changeFilters(next, { project_id: filters.project_id }),
                  })
                }
                without={several ? [] : ["project_id"]}
              />
            </div>
            <div className="grid grid-cols-2 gap-4">
              <LabeledChoice
                label={t("issues.display.sort")}
                value={sort}
                onChange={(next) => change({ sort: next, order: undefined })}
                options={[...projectSorts, ...(sort === "number" ? [sort] : [])].map((value) => ({
                  value,
                  label: value === "number" ? t("issues.field.key") : t(`issues.sort.${value}`),
                }))}
              />
              <LabeledChoice
                label={t("wiki.issueBlock.limit")}
                value={String(limit)}
                onChange={(next) => change({ limit: Number(next) })}
                options={[...new Set([5, 10, 20, 50, limit])]
                  .sort((a, b) => a - b)
                  .map((count) => ({ value: String(count), label: String(count) }))}
              />
            </div>
          </DialogBody>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={onClose}>
              {t("common.cancel")}
            </Button>
            <Button type="submit">{t("wiki.issueBlock.apply")}</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

/** Statuses, types, sprints and fields of the project before mean nothing in another one. */
function inProject(filters: IssueFilters, projectId: string): IssueFilters {
  const own = ["status_id", "type_id", "parent_id", "sprint_id", "release_id"];
  const lost = Object.keys(filters).filter((name) => own.includes(name) || name.includes("."));
  return changeFilters(filters, {
    ...Object.fromEntries(lost.map((name) => [name, undefined])),
    project_id: projectId ? [projectId] : undefined,
  });
}
