import { useNavigate } from "@tanstack/react-router";
import { addDays } from "date-fns";
import { CheckCheck, Inbox, Mail, MailOpen, Trash2 } from "lucide-react";
import { useState } from "react";
import { useUnreadCount } from "@/api/notifications";
import { useDeleteNotifications, useInbox, useMarkRead } from "@/api/planning";
import type { Notification } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { RelativeTime } from "@/components/relative-time";
import { ListSkeleton } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { UserAvatar } from "@/components/user-avatar";
import { openIssue } from "@/features/issues";
import { TopBar } from "@/features/shell";
import { t } from "@/i18n";
import { formatDay, toDay } from "@/lib/format";
import { cn } from "@/lib/utils";
import { groupBy } from "../group";
import { notificationText } from "../notification-text";

function dayName(day: string): string {
  if (day === toDay(new Date())) return t("planning.today");
  if (day === toDay(addDays(new Date(), -1))) return t("planning.inbox.yesterday");
  return formatDay(day);
}

export default function InboxRoute() {
  const [unreadOnly, setUnreadOnly] = useState(false);
  const [clearing, setClearing] = useState(false);
  const inbox = useInbox(unreadOnly);
  const unread = useUnreadCount();
  const mark = useMarkRead();
  const remove = useDeleteNotifications();
  const navigate = useNavigate();

  const items = inbox.data?.pages.flatMap((page) => page.items) ?? [];
  const days = groupBy(items, (item) => toDay(new Date(item.created_at)));

  const open = (item: Notification) => {
    if (item.read_at === null) mark.mutate({ ids: [item.id] });
    if (item.event.issue_id) openIssue(item.event.issue_id);
    else if (item.event.page_id) {
      void navigate({ to: "/p/$id", params: { id: item.event.page_id } });
    }
  };

  return (
    <>
      <TopBar
        title={t("common.nav.inbox")}
        actions={
          unread > 0 && (
            <Button variant="outline" onClick={() => mark.mutate({ all: true })}>
              <CheckCheck aria-hidden="true" />
              {t("planning.inbox.markAll")}
            </Button>
          )
        }
      />
      <div className="flex flex-wrap items-center justify-between gap-2 border-b px-4 py-2">
        <ToggleGroup
          type="single"
          variant="outline"
          size="sm"
          spacing={0}
          value={unreadOnly ? "unread" : "all"}
          onValueChange={(next) => next && setUnreadOnly(next === "unread")}
          aria-label={t("planning.inbox.filter")}
        >
          <ToggleGroupItem value="all">{t("planning.inbox.all")}</ToggleGroupItem>
          <ToggleGroupItem value="unread">{t("planning.inbox.unread")}</ToggleGroupItem>
        </ToggleGroup>
        {items.some((item) => item.read_at !== null) && (
          <Button variant="ghost" size="sm" onClick={() => setClearing(true)}>
            {t("planning.inbox.deleteRead")}
          </Button>
        )}
      </div>
      {inbox.isPending && <ListSkeleton />}
      {inbox.isError && <ErrorState error={inbox.error} onRetry={() => void inbox.refetch()} />}
      {inbox.data && items.length === 0 && (
        <EmptyState
          icon={Inbox}
          title={t(unreadOnly ? "planning.inbox.noUnread" : "planning.inbox.emptyTitle")}
          description={t("planning.inbox.emptyDescription")}
          action={
            unreadOnly && (
              <Button variant="outline" onClick={() => setUnreadOnly(false)}>
                {t("planning.clearFilters")}
              </Button>
            )
          }
        />
      )}
      {[...days].map(([day, group]) => (
        <section key={day}>
          <h2 className="border-b bg-muted/40 px-4 py-1 font-medium text-xs">{dayName(day)}</h2>
          <ul className="divide-y border-b">
            {group.map((item) => {
              const isUnread = item.read_at === null;
              return (
                <li key={item.id} className="group flex items-center gap-1 pr-2 hover:bg-muted/60">
                  <button
                    type="button"
                    onClick={() => open(item)}
                    className="flex min-w-0 flex-1 items-center gap-3 px-4 py-2 text-left outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset"
                  >
                    <span
                      aria-hidden="true"
                      className={cn("size-2 shrink-0 rounded-full", isUnread && "bg-primary")}
                    />
                    <UserAvatar user={item.actor} size="sm" decorative />
                    <span className="min-w-0 flex-1">
                      <span className={cn("block truncate", isUnread && "font-semibold")}>
                        {item.key && (
                          <span className="mr-1.5 text-muted-foreground tabular-nums">
                            {item.key}
                          </span>
                        )}
                        {item.title}
                      </span>
                      <span className="block truncate text-muted-foreground text-xs">
                        {item.actor?.name ?? t("planning.inbox.system")} ·{" "}
                        {notificationText(item.event)}
                      </span>
                    </span>
                    {isUnread && <span className="sr-only">{t("planning.inbox.unread")}</span>}
                    <RelativeTime
                      value={item.created_at}
                      className="shrink-0 text-muted-foreground text-xs"
                    />
                  </button>
                  <IconButton
                    label={t(isUnread ? "planning.inbox.markRead" : "planning.inbox.markUnread")}
                    onClick={() => mark.mutate({ ids: [item.id], read: isUnread })}
                  >
                    {isUnread ? <MailOpen aria-hidden="true" /> : <Mail aria-hidden="true" />}
                  </IconButton>
                  <IconButton
                    label={t("planning.inbox.delete")}
                    onClick={() => remove.mutate({ ids: [item.id] })}
                  >
                    <Trash2 aria-hidden="true" />
                  </IconButton>
                </li>
              );
            })}
          </ul>
        </section>
      ))}
      {inbox.hasNextPage && (
        <div className="flex justify-center p-3">
          <Button
            variant="outline"
            pending={inbox.isFetchingNextPage}
            onClick={() => void inbox.fetchNextPage()}
          >
            {t("planning.inbox.more")}
          </Button>
        </div>
      )}
      <ConfirmDialog
        open={clearing}
        onOpenChange={setClearing}
        title={t("planning.inbox.deleteRead")}
        description={t("planning.inbox.deleteReadDescription")}
        confirmLabel={t("common.delete")}
        onConfirm={() => remove.mutateAsync({ read: true })}
      />
    </>
  );
}
