import { type FormEvent, useState } from "react";
import { useIssues } from "@/api/issues";
import { useChangeReleaseIssues } from "@/api/planning";
import type { Issue, Release } from "@/api/types";
import { ErrorState, FormError } from "@/components/error-state";
import { StatusIcon } from "@/components/issue-icons";
import { ScrollArea } from "@/components/layout";
import { SearchField } from "@/components/search-field";
import { ListSkeleton } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { useProject } from "@/features/shell";
import { useDebounced } from "@/hooks/use-debounced";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";

/** How many issues the list shows. A search finds the others. */
const shown = 100;

const row =
  "flex min-h-9 items-center gap-2 px-(--gutter) hover:bg-muted/60 pointer-coarse:min-h-11";

/** Finds issues of the project and puts several of them into a release at once. */
export function AddIssuesDialog({ release, onClose }: { release: Release; onClose: () => void }) {
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent aria-describedby={undefined} className="h-[36rem] sm:max-w-xl">
        <AddIssues release={release} onClose={onClose} />
      </DialogContent>
    </Dialog>
  );
}

function AddIssues({ release, onClose }: { release: Release; onClose: () => void }) {
  const project = useProject();
  const [text, setText] = useState("");
  const [chosen, setChosen] = useState<ReadonlySet<string>>(new Set());
  const q = useDebounced(text.trim());
  const issues = useIssues(project.workspace_id, {
    project_id: project.id,
    release_id: [`!${release.id}`],
    q: q || undefined,
    sort: "updated",
    limit: shown,
  });
  const change = useChangeReleaseIssues(project.workspace_id, project.id);
  const items = issues.data?.items ?? [];
  const picked = items.filter((issue) => chosen.has(issue.id)).length;

  const choose = (ids: string[], on: boolean) => {
    const next = new Set(chosen);
    for (const id of ids) {
      if (on) next.add(id);
      else next.delete(id);
    }
    setChosen(next);
  };
  const submit = (event: FormEvent) => {
    event.preventDefault();
    if (chosen.size === 0) return;
    change.mutate({ id: release.id, add: [...chosen] }, { onSuccess: onClose });
  };

  return (
    <form onSubmit={submit} className="contents">
      <DialogHeader>
        <DialogTitle className="truncate pr-8">
          {t("planning.release.addTo", { name: release.name })}
        </DialogTitle>
      </DialogHeader>
      <SearchField
        label={t("planning.release.addSearch")}
        value={text}
        onChange={setText}
        className="shrink-0"
      />
      <div className="-mx-(--gutter) -mb-4 flex min-h-0 flex-1 flex-col border-t">
        <ScrollArea tabIndex={-1}>
          {issues.isPending && <ListSkeleton rows={6} />}
          {issues.isError && (
            <ErrorState error={issues.error} onRetry={() => void issues.refetch()} />
          )}
          {issues.data && items.length === 0 && (
            <p className="px-(--gutter) py-2.5 text-muted-foreground">
              {t("planning.release.addNone")}
            </p>
          )}
          {items.length > 0 && (
            <>
              {/* biome-ignore lint/a11y/noLabelWithoutControl: the checkbox is the control */}
              <label className={cn(row, "sticky top-0 z-10 border-b bg-popover font-medium")}>
                <Checkbox
                  checked={picked === items.length}
                  onCheckedChange={(on) =>
                    choose(
                      items.map((issue) => issue.id),
                      on === true,
                    )
                  }
                />
                {t("planning.release.addAll")}
              </label>
              <ul className="divide-y">
                {items.map((issue) => (
                  <li key={issue.id}>
                    <Option
                      issue={issue}
                      status={project.statuses.find((status) => status.id === issue.status_id)}
                      checked={chosen.has(issue.id)}
                      onChange={(on) => choose([issue.id], on)}
                    />
                  </li>
                ))}
              </ul>
            </>
          )}
        </ScrollArea>
      </div>
      <FormError error={change.error} />
      <DialogFooter>
        <Button type="button" variant="outline" onClick={onClose}>
          {t("common.cancel")}
        </Button>
        <Button type="submit" pending={change.isPending} disabled={chosen.size === 0}>
          {chosen.size > 0
            ? t("planning.release.addCount", { count: chosen.size })
            : t("planning.release.addSubmit")}
        </Button>
      </DialogFooter>
    </form>
  );
}

function Option({
  issue,
  status,
  checked,
  onChange,
}: {
  issue: Issue;
  status: Parameters<typeof StatusIcon>[0]["status"] | undefined;
  checked: boolean;
  onChange: (on: boolean) => void;
}) {
  return (
    // biome-ignore lint/a11y/noLabelWithoutControl: the checkbox is the control
    <label className={row}>
      <Checkbox checked={checked} onCheckedChange={(on) => onChange(on === true)} />
      {status && <StatusIcon status={status} />}
      <span className="min-w-16 shrink-0 text-muted-foreground text-xs tabular-nums">
        {issue.key}
      </span>
      <span className="min-w-0 truncate">{issue.title}</span>
    </label>
  );
}
