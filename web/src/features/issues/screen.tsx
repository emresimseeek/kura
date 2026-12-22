import { CircleDashed, Plus, SearchX } from "lucide-react";
import type { ReactNode } from "react";
import type { IssueList } from "@/api/types";
import { EmptyState } from "@/components/empty-state";
import { ScrollArea } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { TopBar } from "@/features/shell";
import { t } from "@/i18n";
import { type NewIssueOptions, openNewIssue, useNewIssueDefaults } from "./new-issue";

/** The frame of the board, the lists and the backlog. Below the tools stands one area that scrolls. */
export function IssueScreen({
  title,
  tools,
  create,
  children,
}: {
  title: string;
  /** The IssueToolbar and, below it, what belongs to this screen alone. */
  tools: ReactNode;
  /** What a new issue starts with. Null without write access. */
  create: NewIssueOptions | null;
  children: ReactNode;
}) {
  useNewIssueDefaults(create);
  return (
    <>
      <TopBar
        title={title}
        actions={
          create && (
            <Button aria-keyshortcuts="C" onClick={() => void openNewIssue(create)}>
              <Plus aria-hidden="true" />
              {t("issues.create.title")}
            </Button>
          )
        }
      />
      {tools}
      {children}
    </>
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
      <ScrollArea>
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
      </ScrollArea>
    );
  }
  return (
    <ScrollArea>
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
    </ScrollArea>
  );
}

/** The server returns a limited number of issues at once. */
export function CutOffNotice({ list }: { list: IssueList | undefined }) {
  if (!list || list.total <= list.items.length) return null;
  return (
    <p
      role="status"
      className="shrink-0 border-b px-(--gutter) py-1.5 text-muted-foreground text-xs"
    >
      {t("issues.cutOff", { shown: list.items.length, total: list.total })}
    </p>
  );
}
