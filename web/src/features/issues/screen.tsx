import { CircleDashed, Plus, SearchX } from "lucide-react";
import type { ReactNode } from "react";
import type { IssueList } from "@/api/types";
import { EmptyState } from "@/components/empty-state";
import { Button } from "@/components/ui/button";
import { TopBar } from "@/features/shell";
import { t } from "@/i18n";
import { type NewIssueOptions, openNewIssue, useNewIssueDefaults } from "./new-issue";

/** The frame of the board, the lists and the backlog. Their content scrolls by itself. */
export function IssueScreen({
  title,
  tools,
  create,
  children,
}: {
  title: string;
  /** The filter bar and the display menu. */
  tools: ReactNode;
  /** What a new issue starts with. Null without write access. */
  create: NewIssueOptions | null;
  children: ReactNode;
}) {
  useNewIssueDefaults(create);
  return (
    <div className="flex h-full min-h-0 flex-col">
      <TopBar
        title={title}
        actions={
          create && (
            <Button size="sm" aria-keyshortcuts="C" onClick={() => void openNewIssue(create)}>
              <Plus aria-hidden="true" />
              {t("issues.create.title")}
            </Button>
          )
        }
      />
      <div className="flex shrink-0 items-start justify-between gap-2 border-b px-3 py-2">
        {tools}
      </div>
      {children}
    </div>
  );
}

/** Says why there is nothing to see: the filters, or no issues yet. */
export function NoIssues({
  filtered,
  onClear,
  title,
  description,
  create,
}: {
  filtered: boolean;
  onClear: () => void;
  title: string;
  description: string;
  create: NewIssueOptions | null;
}) {
  if (filtered) {
    return (
      <EmptyState
        icon={SearchX}
        title={t("issues.empty.filtered")}
        description={t("issues.empty.filteredDescription")}
        action={
          <Button variant="outline" onClick={onClear}>
            {t("issues.filter.clear")}
          </Button>
        }
      />
    );
  }
  return (
    <EmptyState
      icon={CircleDashed}
      title={title}
      description={description}
      action={
        create && (
          <Button variant="outline" onClick={() => void openNewIssue(create)}>
            {t("issues.create.submit")}
          </Button>
        )
      }
    />
  );
}

/** The server returns a limited number of issues at once. */
export function CutOffNotice({ list }: { list: IssueList | undefined }) {
  if (!list || list.total <= list.items.length) return null;
  return (
    <p role="status" className="shrink-0 border-b px-4 py-1.5 text-muted-foreground text-xs">
      {t("issues.cutOff", { shown: list.items.length, total: list.total })}
    </p>
  );
}
