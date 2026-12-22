import { useNavigate, useSearch } from "@tanstack/react-router";
import { FileText, MessageSquare, Search, SquareCheck } from "lucide-react";
import { useState } from "react";
import { useSearchResults } from "@/api/planning";
import { useProjects } from "@/api/projects";
import type { SearchKind, SearchResult } from "@/api/types";
import { Choice } from "@/components/choice";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { StatusIcon } from "@/components/issue-icons";
import { Toolbar } from "@/components/layout";
import { ListSkeleton } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { openIssue } from "@/features/issues";
import { TopBar, useWorkspace } from "@/features/shell";
import { useDebounced } from "@/hooks/use-debounced";
import { t } from "@/i18n";
import type { PlanningSearch } from "../search";

const kinds: SearchKind[] = ["issue", "page", "comment"];
const icons = { issue: SquareCheck, page: FileText, comment: MessageSquare };

export default function SearchRoute() {
  const workspace = useWorkspace();
  const address: PlanningSearch = useSearch({ strict: false });
  const navigate = useNavigate();
  const projects = useProjects(workspace.id);
  const [text, setText] = useState(address.q ?? "");
  const [seen, setSeen] = useState(address.q);
  // A new search from elsewhere, such as the command menu, replaces what was typed.
  if (address.q !== seen) {
    setSeen(address.q);
    if ((address.q ?? "") !== text.trim()) setText(address.q ?? "");
  }
  const q = useDebounced(text.trim());
  const project = projects.data?.find((item) => item.id === address.project);
  const kind = kinds.find((item) => item === address.kind);
  const results = useSearchResults(workspace.id, { q, project_id: project?.id, kind });

  const change = (next: PlanningSearch) =>
    void navigate({
      to: ".",
      search: (current: object) => ({ ...current, ...next }),
      replace: true,
    });

  const open = (hit: SearchResult) => {
    const issue = hit.kind === "issue" ? hit.id : hit.issue_id;
    const page = hit.kind === "page" ? hit.id : hit.page_id;
    if (issue) openIssue(issue);
    else if (page) void navigate({ to: "/p/$id", params: { id: page } });
  };

  const filtered = project !== undefined || kind !== undefined;

  return (
    <>
      <TopBar title={t("common.nav.search")} />
      <search>
        <Toolbar>
          <Input
            type="search"
            autoFocus
            className="min-w-0 flex-1 basis-56 @max-xl:basis-full"
            aria-label={t("common.search")}
            placeholder={t("planning.search.placeholder")}
            value={text}
            onChange={(event) => {
              setText(event.target.value);
              change({ q: event.target.value.trim() || undefined });
            }}
          />
          <Choice
            label={t("planning.search.kind")}
            value={kind ?? "all"}
            onChange={(value) => change({ kind: value === "all" ? undefined : value })}
            options={[
              { value: "all", label: t("planning.search.allKinds") },
              ...kinds.map((value) => ({ value, label: t(`planning.search.${value}`) })),
            ]}
          />
          <Choice
            label={t("planning.project")}
            value={project?.id ?? "all"}
            onChange={(value) => change({ project: value === "all" ? undefined : value })}
            options={[
              { value: "all", label: t("planning.search.allProjects") },
              ...(projects.data ?? []).map((item) => ({ value: item.id, label: item.name })),
            ]}
          />
        </Toolbar>
      </search>
      {!q && (
        <EmptyState
          icon={Search}
          title={t("planning.search.startTitle")}
          description={t("planning.search.startDescription")}
        />
      )}
      {q && results.isPending && <ListSkeleton />}
      {q && results.isError && (
        <ErrorState error={results.error} onRetry={() => void results.refetch()} />
      )}
      {q && results.data?.length === 0 && (
        <EmptyState
          icon={Search}
          title={t("common.noResults")}
          description={t("planning.search.noneDescription")}
          action={
            filtered && (
              <Button
                variant="outline"
                onClick={() => change({ kind: undefined, project: undefined })}
              >
                {t("planning.clearFilters")}
              </Button>
            )
          }
        />
      )}
      {q && (
        <ul className="divide-y">
          {results.data?.map((hit) => {
            const Icon = icons[hit.kind];
            const inProject = projects.data?.find((item) => item.id === hit.project_id);
            const status = inProject?.statuses.find((item) => item.id === hit.status_id);
            return (
              <li key={`${hit.kind}-${hit.id}`}>
                <button
                  type="button"
                  onClick={() => open(hit)}
                  className="flex h-9 w-full items-center gap-2 px-(--gutter) text-left outline-none hover:bg-muted/60 focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset"
                >
                  <Icon aria-hidden="true" className="size-4 shrink-0 text-muted-foreground" />
                  <span className="sr-only">{t(`planning.search.${hit.kind}`)}</span>
                  {hit.key && (
                    <span className="shrink-0 text-muted-foreground tabular-nums">{hit.key}</span>
                  )}
                  {status && <StatusIcon status={status} />}
                  <span className="truncate">{hit.title}</span>
                  {(inProject || hit.project_id === undefined) && (
                    <span className="ml-auto max-w-32 shrink-0 truncate text-muted-foreground text-xs max-sm:hidden">
                      {inProject?.name ?? t("common.nav.workspaceWiki")}
                    </span>
                  )}
                </button>
              </li>
            );
          })}
        </ul>
      )}
    </>
  );
}
