import { MessagesSquare } from "lucide-react";
import type {
  Conversation,
  ConversationCounts,
  ConversationTab,
  MemberUser,
  Project,
} from "@/api/types";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { ScrollArea } from "@/components/layout";
import { RelativeTime } from "@/components/relative-time";
import { Line, Loading } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { UserAvatar } from "@/components/user-avatar";
import { t } from "@/i18n";
import { formatNumber } from "@/lib/format";
import { personName } from "@/lib/person";
import { cn } from "@/lib/utils";

export function conversationSenderLabel(
  user: MemberUser | undefined,
  importedName?: string | null,
): string {
  if (!user) return importedName || t("common.unknownUser");
  if (user.kind === "agent" && user.owner_name) {
    return `${user.name} · ${user.owner_name}`;
  }
  return personName(user);
}

export function formatReceiverNames(
  ids: readonly string[],
  findUser: (id: string | null | undefined) => MemberUser | undefined,
  maxShown = 2,
): string {
  const names = ids.map((id) => {
    const user = findUser(id);
    return user ? personName(user) : t("common.unknownUser");
  });
  if (names.length <= maxShown) return names.join(", ");
  return t("conversations.list.moreReceivers", {
    names: names.slice(0, maxShown).join(", "),
    count: names.length - maxShown,
  });
}

export function conversationRowHeadline(item: Conversation): string {
  const clean = item.text.replace(/\s+/g, " ").trim();
  if (item.question?.kind === "plan") {
    return clean
      ? t("conversations.question.planPrefix", { text: clean })
      : t("conversations.question.planLabel");
  }
  if (clean) return clean;
  return t("conversations.question.noIssue");
}

interface ConversationListProps {
  tabs: readonly ConversationTab[];
  tab: ConversationTab;
  onTabChange: (tab: ConversationTab) => void;
  counts: ConversationCounts;
  items: Conversation[];
  selectedId: string | undefined;
  onSelect: (id: string) => void;
  findUser: (id: string | null | undefined) => MemberUser | undefined;
  projectsById: Map<string, Project>;
  filtered: boolean;
  onClearFilters: () => void;
  isPending: boolean;
  isError: boolean;
  error: unknown;
  onRetry: () => void;
  hasNextPage: boolean;
  isFetchingNextPage: boolean;
  onLoadMore: () => void;
}

export function ConversationListPane({
  tabs,
  tab,
  onTabChange,
  counts,
  items,
  selectedId,
  onSelect,
  findUser,
  projectsById,
  filtered,
  onClearFilters,
  isPending,
  isError,
  error,
  onRetry,
  hasNextPage,
  isFetchingNextPage,
  onLoadMore,
}: ConversationListProps) {
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div
        role="tablist"
        aria-label={t("conversations.title")}
        className="flex h-11 shrink-0 flex-nowrap items-center gap-1 overflow-x-auto border-b px-3"
      >
        {tabs.map((id) => {
          const active = tab === id;
          const count = id === "you" ? counts.you : id === "others" ? counts.others : 0;
          return (
            <button
              key={id}
              type="button"
              role="tab"
              aria-selected={active}
              onClick={() => onTabChange(id)}
              className={cn(
                "inline-flex h-7 shrink-0 items-center gap-1 rounded-full border px-2.5 text-xs font-medium whitespace-nowrap outline-none transition-colors focus-visible:ring-2 focus-visible:ring-ring",
                active
                  ? "border-border bg-muted text-foreground"
                  : "border-border/70 bg-transparent text-muted-foreground hover:bg-muted/50 hover:text-foreground",
              )}
            >
              <span>{t(`conversations.tab.${id}`)}</span>
              {count > 0 && (
                <span
                  className={cn(
                    "tabular-nums",
                    active ? "text-foreground/80" : "text-muted-foreground",
                  )}
                >
                  {formatNumber(Math.min(count, 99))}
                  {count > 99 ? "+" : ""}
                </span>
              )}
            </button>
          );
        })}
      </div>
      <ScrollArea tabIndex={-1} className="py-2">
        {isPending && (
          <Loading className="grid gap-1 px-2">
            {[0, 1, 2, 3].map((row) => (
              <div key={row} className="flex items-start gap-3 rounded-lg px-3 py-2.5">
                <Skeleton className="mt-0.5 size-6 shrink-0 rounded-full" />
                <div className="grid min-w-0 flex-1 gap-2">
                  <Line width={row % 2 === 0 ? "82%" : "68%"} />
                  <Line width="46%" />
                </div>
              </div>
            ))}
          </Loading>
        )}
        {isError && !items.length && (
          <ErrorState error={error} onRetry={onRetry} className="py-8" />
        )}
        {!isPending &&
          !isError &&
          items.length === 0 &&
          (tab === "you" && !filtered ? (
            <p className="px-4 py-8 text-muted-foreground text-sm">
              {t("conversations.empty.you")}
            </p>
          ) : (
            <EmptyState
              icon={MessagesSquare}
              title={t(filtered ? "conversations.empty.filtered" : `conversations.empty.${tab}`)}
              className="px-4 py-12"
              action={
                filtered && (
                  <Button variant="outline" size="sm" onClick={onClearFilters}>
                    {t("conversations.filter.clear")}
                  </Button>
                )
              }
            />
          ))}
        {items.length > 0 && (
          <ul aria-label={t("conversations.list.label")} className="grid gap-0.5 px-2">
            {items.map((item) => {
              const selected = item.id === selectedId;
              const sender = findUser(item.from_id);
              const receiver = findUser(item.to_id);
              const senderName = conversationSenderLabel(sender, item.question?.imported_name);
              const receiverIds = item.to_ids && item.to_ids.length > 1 ? item.to_ids : undefined;
              const receiverOverflow =
                receiverIds && receiverIds.length > 2 ? receiverIds.length - 2 : 0;
              const receiverName = receiverIds
                ? receiverIds
                    .slice(0, 2)
                    .map((id) => {
                      const u = findUser(id);
                      return u ? personName(u) : t("common.unknownUser");
                    })
                    .join(", ")
                : receiver
                  ? personName(receiver)
                  : undefined;
              const subtitle =
                (tab !== "you" || Boolean(receiverIds)) && receiverName
                  ? `${senderName} → ${receiverName}`
                  : senderName;
              const project = projectsById.get(item.project_id);
              const rightLabel = item.issue?.key ?? project?.name ?? "";
              const time = tab === "finished" ? item.last_at : (item.waits_since ?? item.last_at);

              return (
                <li key={item.id}>
                  <button
                    type="button"
                    data-conversation-row={item.id}
                    aria-current={selected || undefined}
                    onClick={() => onSelect(item.id)}
                    className={cn(
                      "flex w-full min-w-0 items-start gap-3 rounded-lg px-3 py-2.5 text-left outline-none transition-colors focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset",
                      selected ? "bg-muted text-foreground" : "hover:bg-muted/60",
                    )}
                  >
                    <UserAvatar user={sender} size="md" decorative className="mt-0.5" />
                    <span className="grid min-w-0 flex-1 gap-0.5">
                      <span className="flex min-w-0 items-baseline gap-2">
                        <span className="min-w-0 flex-1 truncate font-medium text-sm text-foreground">
                          {conversationRowHeadline(item)}
                        </span>
                        <RelativeTime
                          short
                          value={time}
                          className="shrink-0 text-muted-foreground text-xs tabular-nums"
                        />
                      </span>
                      <span className="flex min-w-0 items-baseline gap-2 text-muted-foreground text-xs">
                        <span className="flex min-w-0 flex-1 items-baseline gap-1">
                          <span className="min-w-0 truncate">{subtitle}</span>
                          {receiverOverflow > 0 && (
                            <span className="shrink-0 tabular-nums">+{receiverOverflow}</span>
                          )}
                        </span>
                        {tab === "all" && item.waits_since !== null && (
                          <span className="shrink-0 text-foreground">
                            {t("conversations.state.waiting")}
                          </span>
                        )}
                        {rightLabel && (
                          <span className="max-w-28 shrink-0 truncate tabular-nums">
                            {rightLabel}
                          </span>
                        )}
                      </span>
                    </span>
                  </button>
                </li>
              );
            })}
          </ul>
        )}
        {hasNextPage && (
          <div className="flex justify-center px-4 pt-3 pb-2">
            <Button variant="outline" size="sm" pending={isFetchingNextPage} onClick={onLoadMore}>
              {t("conversations.list.more")}
            </Button>
          </div>
        )}
      </ScrollArea>
    </div>
  );
}
