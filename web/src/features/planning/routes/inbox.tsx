import { CheckCheck, ChevronDown, Inbox, Mail, MailOpen, Trash2 } from "lucide-react";
import { useState } from "react";
import { useUnreadCount } from "@/api/notifications";
import { useDeleteNotifications, useInbox, useMarkRead } from "@/api/planning";
import type { Notification } from "@/api/types";
import { useWorkspaces } from "@/api/workspaces";
import { Choice } from "@/components/choice";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { RelativeTime } from "@/components/relative-time";
import { ListSkeleton } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Toggle } from "@/components/ui/toggle";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { UserAvatar } from "@/components/user-avatar";
import { TopBar } from "@/features/shell";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import { DayGroups } from "../day-groups";
import { notificationText } from "../notification-text";
import { useOpenNotification } from "../use-open-notification";

export default function InboxRoute() {
  const [unreadOnly, setUnreadOnly] = useState(false);
  const [filter, setFilter] = useState<string>();
  const [mentions, setMentions] = useState(false);
  const [clearing, setClearing] = useState<"read" | "all" | null>(null);
  const workspaces = useWorkspaces().data ?? [];
  const inbox = useInbox({ unread: unreadOnly, mentions, workspaceId: filter });
  const unread = useUnreadCount();
  const mark = useMarkRead();
  const remove = useDeleteNotifications();
  const open = useOpenNotification();

  const items = inbox.data?.pages.flatMap((page) => page.items) ?? [];
  const ids = (group: Notification[]) => group.map((item) => item.id);
  const unreadItems = items.filter((item) => item.read_at === null);
  const filtered = unreadOnly || mentions || filter !== undefined;
  // Some of what arrived is left out, so "all" can only mean what is shown.
  const narrowed = mentions || filter !== undefined;

  // The server changes the whole inbox or the notifications it is given. So with a filter only
  // what is on screen changes, and the buttons say so.
  const markAll = () => mark.mutate(narrowed ? { ids: ids(unreadItems) } : { all: true });
  const clear = (what: "read" | "all") => {
    if (!filtered) return remove.mutateAsync(what === "read" ? { read: true } : { all: true });
    const chosen = what === "read" ? items.filter((item) => item.read_at !== null) : items;
    return remove.mutateAsync({ ids: ids(chosen) });
  };

  return (
    <>
      <TopBar
        title={t("common.nav.inbox")}
        actions={
          (narrowed ? unreadItems.length > 0 : unread > 0) && (
            <Button variant="outline" onClick={markAll}>
              <CheckCheck aria-hidden="true" />
              {t(narrowed ? "planning.inbox.markShown" : "planning.inbox.markAll")}
            </Button>
          )
        }
      />
      <div className="flex flex-wrap items-center gap-2 border-b px-4 py-2">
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
        <Toggle variant="outline" size="sm" pressed={mentions} onPressedChange={setMentions}>
          {t("planning.inbox.mentions")}
        </Toggle>
        {workspaces.length > 1 && (
          <Choice
            label={t("planning.inbox.workspace")}
            value={filter ?? "all"}
            onChange={(value) => setFilter(value === "all" ? undefined : value)}
            options={[
              { value: "all", label: t("planning.inbox.allWorkspaces") },
              ...workspaces.map((item) => ({ value: item.id, label: item.name })),
            ]}
          />
        )}
        {items.length > 0 && (
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button variant="ghost" size="sm" className="ml-auto">
                {t("common.delete")}
                <ChevronDown aria-hidden="true" />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end">
              <DropdownMenuItem
                disabled={unreadItems.length === items.length}
                onSelect={() => setClearing("read")}
              >
                {t("planning.inbox.deleteRead")}
              </DropdownMenuItem>
              <DropdownMenuItem variant="destructive" onSelect={() => setClearing("all")}>
                {t("planning.inbox.deleteAll")}
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        )}
      </div>
      {inbox.isPending && <ListSkeleton />}
      {inbox.isError && <ErrorState error={inbox.error} onRetry={() => void inbox.refetch()} />}
      {inbox.data && items.length === 0 && (
        <EmptyState
          icon={Inbox}
          title={t(
            mentions
              ? "planning.inbox.noMentions"
              : unreadOnly
                ? "planning.inbox.noUnread"
                : "planning.inbox.emptyTitle",
          )}
          description={t("planning.inbox.emptyDescription")}
          action={
            filtered && (
              <Button
                variant="outline"
                onClick={() => {
                  setUnreadOnly(false);
                  setMentions(false);
                  setFilter(undefined);
                }}
              >
                {t("planning.clearFilters")}
              </Button>
            )
          }
        />
      )}
      <DayGroups items={items} time={(item) => item.created_at}>
        {(item) => {
          const isUnread = item.read_at === null;
          const from = workspaces.find((other) => other.id === item.event.workspace_id);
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
                      <span className="mr-1.5 text-muted-foreground tabular-nums">{item.key}</span>
                    )}
                    {item.title}
                  </span>
                  <span className="block truncate text-muted-foreground text-xs">
                    {item.actor?.name ?? t("planning.inbox.system")} ·{" "}
                    {notificationText(item.event)}
                    {!filter && workspaces.length > 1 && from && ` · ${from.name}`}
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
        }}
      </DayGroups>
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
        open={clearing !== null}
        onOpenChange={() => setClearing(null)}
        title={t(clearing === "all" ? "planning.inbox.deleteAll" : "planning.inbox.deleteRead")}
        description={t(
          filtered
            ? "planning.inbox.deleteShownDescription"
            : clearing === "all"
              ? "planning.inbox.deleteAllDescription"
              : "planning.inbox.deleteReadDescription",
        )}
        confirmLabel={t("common.delete")}
        onConfirm={() => clearing && clear(clearing)}
      />
    </>
  );
}
