import {
  AlarmClock,
  CheckCheck,
  FolderGit2,
  Inbox,
  Mail,
  MailOpen,
  MailX,
  Server,
  Trash2,
  Zap,
} from "lucide-react";
import { useRef, useState } from "react";
import { useUnreadCount } from "@/api/notifications";
import { useDeleteNotifications, useInbox, useMarkRead } from "@/api/planning";
import { useProjects } from "@/api/projects";
import type { Notification } from "@/api/types";
import { useWorkspaces } from "@/api/workspaces";
import { Choice } from "@/components/choice";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { StatusIcon } from "@/components/issue-icons";
import { Actions, ScrollArea, Toolbar } from "@/components/layout";
import { RelativeTime } from "@/components/relative-time";
import { RowMenu } from "@/components/row-menu";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { UserAvatar } from "@/components/user-avatar";
import { TopBar } from "@/features/shell";
import { useShortcut } from "@/hooks/use-shortcut";
import { t } from "@/i18n";
import { showFocusRing } from "@/lib/focus-ring";
import { personName } from "@/lib/person";
import { cn } from "@/lib/utils";
import { DayGroups } from "../day-groups";
import {
  gitNotice,
  noticeText,
  noticeTime,
  notificationText,
  notificationTitle,
  subjectOf,
} from "../notification-text";
import { RemindDialog, RemindItems, RemindMenu } from "../remind";
import {
  InboxRowsSkeleton,
  inboxChoiceClass,
  inboxRowClass,
  inboxTimeClass,
  inboxViews,
} from "../skeletons";
import { useOpenNotification } from "../use-open-notification";

/** The notification that holds the focus, also when that is on one of its buttons. */
function focusedNotification(): string | undefined {
  return document.activeElement?.closest<HTMLElement>("[data-notification]")?.dataset.notification;
}

function focusNotification(id: string) {
  document.querySelector<HTMLElement>(`[data-notification="${CSS.escape(id)}"] button`)?.focus();
}

// Nothing can hover on a touch screen, and a narrow one has no room for a column of times.
const wideOnly = "@max-xl:hidden pointer-coarse:hidden";
const smallOnly = "@xl:not-pointer-coarse:hidden";

/** What the issue of a reminder is by now, so one sees at once that it is done. */
function StatusNow({ item }: { item: Notification }) {
  const projects = useProjects(item.event.workspace_id, { archived: true }).data;
  const status = projects
    ?.find((project) => project.id === item.event.project_id)
    ?.statuses.find((other) => other.id === item.status_id);
  return status && <StatusIcon status={status} className="mr-1.5 size-3.5 self-center" />;
}

export default function InboxRoute() {
  const [view, setView] = useState<(typeof inboxViews)[number]>("all");
  const unreadOnly = view === "unread";
  const mentions = view === "mentions";
  const [filter, setFilter] = useState<string>();
  const [clearing, setClearing] = useState<"read" | "all" | null>(null);
  const [reminding, setReminding] = useState<Notification | null>(null);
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

  const cursor = useRef<string>(undefined);
  const step = (by: number) => {
    const current = focusedNotification() ?? cursor.current;
    const from = items.findIndex((item) => item.id === current);
    const next = items[from < 0 ? 0 : Math.max(0, from + by)];
    if (next) {
      cursor.current = next.id;
      showFocusRing();
      focusNotification(next.id);
    } else if (inbox.hasNextPage && !inbox.isFetchingNextPage) {
      void inbox.fetchNextPage();
    }
  };
  /** Gives the focus to the notification below, or above the last one, before this one goes. */
  const leave = (id: string) => {
    if (focusedNotification() !== id) return;
    const index = items.findIndex((item) => item.id === id);
    const next = items[index + 1] ?? items[index - 1];
    if (next) focusNotification(next.id);
  };
  const toggleRead = (item: Notification) => {
    const read = item.read_at === null;
    if (read && unreadOnly) leave(item.id);
    mark.mutate({ ids: [item.id], read });
  };
  /** What comes back later is dealt with for now. */
  const putOff = (item: Notification) => {
    if (item.read_at === null) toggleRead(item);
  };
  const discard = (id: string) => {
    leave(id);
    remove.mutate({ ids: [id] });
  };

  const remindingAbout = reminding ? subjectOf(reminding) : undefined;
  const noneRead = unreadItems.length === items.length;
  const canMarkAll = narrowed ? unreadItems.length > 0 : unread > 0;
  const onFocused = { when: () => focusedNotification() !== undefined };
  useShortcut("nextNotification", () => step(1));
  useShortcut("previousNotification", () => step(-1));
  useShortcut("readAll", markAll, { enabled: canMarkAll });
  useShortcut(
    "toggleRead",
    () => {
      const item = items.find(({ id }) => id === focusedNotification());
      if (item) toggleRead(item);
    },
    onFocused,
  );
  useShortcut(
    "deleteNotification",
    () => {
      const id = focusedNotification();
      if (id) discard(id);
    },
    onFocused,
  );

  return (
    <>
      <TopBar
        title={t("common.nav.inbox")}
        actions={
          <>
            <IconButton
              label={t(narrowed ? "planning.inbox.markShown" : "planning.inbox.markAll")}
              shortcut="readAll"
              pending={
                mark.isPending &&
                (narrowed
                  ? Boolean(mark.variables.ids) && mark.variables.read === undefined
                  : Boolean(mark.variables.all))
              }
              disabled={!canMarkAll}
              onClick={markAll}
            >
              <CheckCheck aria-hidden="true" />
            </IconButton>
            <IconButton
              className="@max-xl:hidden"
              label={t("planning.inbox.deleteRead")}
              disabled={noneRead}
              onClick={() => setClearing("read")}
            >
              <MailX aria-hidden="true" />
            </IconButton>
            <IconButton
              className="pull-end @max-xl:hidden"
              label={t("planning.inbox.deleteAll")}
              disabled={items.length === 0}
              onClick={() => setClearing("all")}
            >
              <Trash2 aria-hidden="true" />
            </IconButton>
            {/* A narrow bar has no room for both beside a running timer. */}
            <RowMenu className="@xl:hidden" label={t("planning.inbox.actions")}>
              <DropdownMenuItem disabled={noneRead} onSelect={() => setClearing("read")}>
                <MailX aria-hidden="true" />
                {t("planning.inbox.deleteRead")}
              </DropdownMenuItem>
              <DropdownMenuItem
                variant="destructive"
                disabled={items.length === 0}
                onSelect={() => setClearing("all")}
              >
                <Trash2 aria-hidden="true" />
                {t("planning.inbox.deleteAll")}
              </DropdownMenuItem>
            </RowMenu>
          </>
        }
      />
      <Toolbar>
        <ToggleGroup
          type="single"
          variant="outline"
          spacing={0}
          value={view}
          onValueChange={(next) => setView(inboxViews.find((item) => item === next) ?? view)}
          aria-label={t("planning.inbox.filter")}
        >
          {inboxViews.map((item) => (
            <ToggleGroupItem key={item} value={item}>
              {t(`planning.inbox.${item}`)}
            </ToggleGroupItem>
          ))}
        </ToggleGroup>
        {workspaces.length > 1 && (
          <Choice
            className={inboxChoiceClass}
            label={t("planning.inbox.workspace")}
            value={filter ?? "all"}
            onChange={(value) => setFilter(value === "all" ? undefined : value)}
            options={[
              { value: "all", label: t("planning.inbox.allWorkspaces") },
              ...workspaces.map((item) => ({ value: item.id, label: item.name })),
            ]}
          />
        )}
      </Toolbar>
      <ScrollArea tabIndex={-1} className="pb-(--gutter)">
        {inbox.isPending && <InboxRowsSkeleton />}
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
                    setView("all");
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
            const byCode = item.event.kind === "repository.moved";
            const byAutomation =
              item.event.kind === "automation.stopped" || item.event.kind === "automation.notice";
            const projectQuiet = item.event.kind === "agent.quiet" && item.event.issue_id === null;
            const reminder = item.event.kind === "reminder";
            const time = noticeTime(item);
            const about = subjectOf(item);
            const remind = about && {
              about,
              onOther: () => setReminding(item),
              onSet: () => putOff(item),
            };
            const from = workspaces.find((other) => other.id === item.event.workspace_id);
            return (
              <li
                key={item.id}
                data-notification={item.id}
                className="group relative flex items-center hover:bg-muted/60"
              >
                <button type="button" onClick={() => open(item)} className={inboxRowClass}>
                  <span
                    aria-hidden="true"
                    className={cn(
                      "size-2 shrink-0 rounded-full border",
                      isUnread && "border-primary bg-primary",
                    )}
                  />
                  {item.details || byCode || byAutomation || reminder ? (
                    <span
                      aria-hidden="true"
                      className="flex size-5 shrink-0 items-center justify-center rounded-full border text-muted-foreground"
                    >
                      {reminder ? (
                        <AlarmClock className="size-[65%]" />
                      ) : byAutomation ? (
                        <Zap className="size-[65%]" />
                      ) : byCode || gitNotice(item) ? (
                        <FolderGit2 className="size-[65%]" />
                      ) : (
                        <Server className="size-[65%]" />
                      )}
                    </span>
                  ) : (
                    <UserAvatar user={item.actor} size="sm" decorative />
                  )}
                  <span className="min-w-0 flex-1">
                    <span className={cn("block truncate", isUnread && "font-semibold")}>
                      {notificationTitle(item)}
                    </span>
                    <span className="flex min-w-0 text-muted-foreground text-xs tabular-nums">
                      {item.status_id && <StatusNow item={item} />}
                      <span className="truncate">
                        {[
                          item.key,
                          item.details
                            ? noticeText(item.details, item.event.kind)
                            : byAutomation
                              ? notificationText(item)
                              : projectQuiet
                                ? [notificationText(item), item.actor && personName(item.actor)]
                                    .filter(Boolean)
                                    .join(" · ")
                                : [item.actor && personName(item.actor), notificationText(item)]
                                    .filter(Boolean)
                                    .join(" "),
                          !filter && workspaces.length > 1 && from?.name,
                        ]
                          .filter(Boolean)
                          .join(" · ")}
                      </span>
                      <span className={cn("shrink-0 whitespace-pre", smallOnly)}>
                        {" · "}
                        <RelativeTime short value={time} />
                      </span>
                    </span>
                  </span>
                  {isUnread && <span className="sr-only">{t("planning.inbox.unread")}</span>}
                  <RelativeTime
                    value={time}
                    className={cn(
                      "shrink-0 text-right text-muted-foreground text-xs tabular-nums group-focus-within:invisible group-hover:invisible group-has-aria-expanded:invisible",
                      inboxTimeClass,
                      wideOnly,
                    )}
                  />
                </button>
                {/* Takes the place of the time. */}
                <Actions
                  className={cn(
                    "absolute inset-y-0 right-(--gutter) text-muted-foreground opacity-0 group-focus-within:opacity-100 group-hover:opacity-100 has-aria-expanded:opacity-100 has-data-pending:opacity-100",
                    wideOnly,
                  )}
                >
                  {remind && (
                    <DropdownMenu>
                      <DropdownMenuTrigger asChild>
                        <IconButton label={t("planning.remind.open")}>
                          <AlarmClock aria-hidden="true" />
                        </IconButton>
                      </DropdownMenuTrigger>
                      <DropdownMenuContent align="end" className="w-auto min-w-56">
                        <RemindItems {...remind} />
                      </DropdownMenuContent>
                    </DropdownMenu>
                  )}
                  <IconButton
                    label={t(isUnread ? "planning.inbox.markRead" : "planning.inbox.markUnread")}
                    shortcut="toggleRead"
                    onClick={() => toggleRead(item)}
                  >
                    {isUnread ? <MailOpen aria-hidden="true" /> : <Mail aria-hidden="true" />}
                  </IconButton>
                  <IconButton
                    label={t("planning.inbox.delete")}
                    shortcut="deleteNotification"
                    pending={remove.isPending && Boolean(remove.variables.ids?.includes(item.id))}
                    onClick={() => discard(item.id)}
                  >
                    <Trash2 aria-hidden="true" />
                  </IconButton>
                </Actions>
                <Actions className={cn("pr-(--gutter) text-muted-foreground", smallOnly)}>
                  <RowMenu label={t("common.actionsFor", { name: notificationTitle(item) })}>
                    <DropdownMenuItem onSelect={() => toggleRead(item)}>
                      {isUnread ? <MailOpen aria-hidden="true" /> : <Mail aria-hidden="true" />}
                      {t(isUnread ? "planning.inbox.markRead" : "planning.inbox.markUnread")}
                    </DropdownMenuItem>
                    {remind && <RemindMenu {...remind} />}
                    <DropdownMenuSeparator />
                    <DropdownMenuItem variant="destructive" onSelect={() => discard(item.id)}>
                      <Trash2 aria-hidden="true" />
                      {t("planning.inbox.delete")}
                    </DropdownMenuItem>
                  </RowMenu>
                </Actions>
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
      </ScrollArea>
      {remindingAbout && (
        <RemindDialog
          open
          about={remindingAbout}
          onOpenChange={() => setReminding(null)}
          onSet={() => reminding && putOff(reminding)}
        />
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
