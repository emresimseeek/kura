import { useNavigate, useSearch } from "@tanstack/react-router";
import { FileText, MessageSquare, Search, SquareCheck } from "lucide-react";
import { useState } from "react";
import { useSearchPage } from "@/api/planning";
import { useProjects } from "@/api/projects";
import type { SearchKind, SearchResult } from "@/api/types";
import { Choice } from "@/components/choice";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { StatusIcon } from "@/components/issue-icons";
import { ScrollArea, Toolbar, ViewLine } from "@/components/layout";
import { HitTitle, Marked } from "@/components/marked";
import { SearchField } from "@/components/search-field";
import { Line, Waiting } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { openIssue } from "@/features/issues";
import { TopBar, useWorkspace } from "@/features/shell";
import { useDebounced } from "@/hooks/use-debounced";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import type { PlanningSearch } from "../search";
import { ResultsSkeleton, resultClass, SearchStart, searchFieldClass } from "../skeletons";

const kinds: SearchKind[] = ["issue", "page", "comment"];
const icons = { issue: SquareCheck, page: FileText, comment: MessageSquare };

function formatSearchCount(total: string | null, shown: number): string {
  if (!total) return "";
  const trimmed = total.trim();
  const match = /^(\d+)(\+)?$/.exec(trimmed);
  if (!match) return "";
  const count = Number(match[1]);
  const capped = match[2] === "+";
  if ((capped || count > shown) && shown > 0) {
    return t("planning.search.countShown", { total: trimmed, shown });
  }
  return t("planning.search.count", { count, total: trimmed });
}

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
  const results = useSearchPage(workspace.id, { q, project_id: project?.id, kind });
  const items = results.data?.items ?? [];
  const summary = results.data ? formatSearchCount(results.data.total, items.length) : "";
  const showStatus = Boolean(q && !results.isError && (results.isPending || summary));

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
          <SearchField
            autoFocus
            className={searchFieldClass}
            label={t("common.search")}
            placeholder={t("planning.search.placeholder")}
            value={text}
            onChange={(next) => {
              setText(next);
              change({ q: next.trim() || undefined });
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
      {showStatus && (
        <ViewLine>
          {results.isPending && (
            <Waiting>
              <Line small width={88} />
            </Waiting>
          )}
          <p
            role="status"
            aria-live="polite"
            aria-atomic="true"
            className={cn(
              summary ? "min-w-0 py-1.5 text-muted-foreground text-xs tabular-nums" : "sr-only",
              results.isPlaceholderData && "opacity-60",
            )}
          >
            {summary}
          </p>
        </ViewLine>
      )}
      <ScrollArea tabIndex={-1} className="pb-(--gutter)">
        {!q && <SearchStart />}
        {q && results.isPending && <ResultsSkeleton />}
        {q && results.isError && (
          <ErrorState error={results.error} onRetry={() => void results.refetch()} />
        )}
        {q && results.data?.items.length === 0 && (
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
          <ul className="divide-y not-empty:border-b">
            {items.map((hit) => {
              const Icon = icons[hit.kind];
              const inProject = projects.data?.find((item) => item.id === hit.project_id);
              const place =
                inProject?.name ??
                (hit.project_id === undefined ? t("common.nav.workspaceWiki") : undefined);
              const status = inProject?.statuses.find((item) => item.id === hit.status_id);
              return (
                <li key={`${hit.kind}-${hit.id}`}>
                  <button type="button" onClick={() => open(hit)} className={resultClass}>
                    <Icon
                      aria-hidden="true"
                      className="mt-0.5 size-4 shrink-0 text-muted-foreground"
                    />
                    <span className="sr-only">{t(`planning.search.${hit.kind}`)}</span>
                    {/* A page has no key and no status. Their places stay, so that titles line up. */}
                    <span className="min-w-16 shrink-0 text-muted-foreground text-xs/5 tabular-nums @max-xl:hidden">
                      {hit.key}
                    </span>
                    <span className="mt-0.5 flex size-4 shrink-0">
                      {status && <StatusIcon status={status} />}
                    </span>
                    <span className="min-w-0 flex-1">
                      <HitTitle hit={hit} />
                      <span className="block truncate text-muted-foreground text-xs tabular-nums @xl:hidden">
                        {[hit.key, place].filter(Boolean).join(" · ")}
                      </span>
                      {hit.passage && (
                        <span className="block wrap-anywhere text-muted-foreground text-xs">
                          <Marked parts={hit.passage} />
                        </span>
                      )}
                    </span>
                    <span className="max-w-32 shrink-0 truncate text-muted-foreground text-xs/5 @max-xl:hidden">
                      {place}
                    </span>
                  </button>
                </li>
              );
            })}
          </ul>
        )}
      </ScrollArea>
    </>
  );
}
