import { Link, useNavigate, useParams } from "@tanstack/react-router";
import { History, KeyRound, Pencil, Trash2 } from "lucide-react";
import { type ReactNode, useState } from "react";
import { useApiKeyCalls, useApiKeys, useRevokeApiKey } from "@/api/account";
import type { ApiKey, ApiKeyCall, ApiKeyCallFilter, Project } from "@/api/types";
import { EmptyState } from "@/components/empty-state";
import { IconButton } from "@/components/icon-button";
import { RelativeTime } from "@/components/relative-time";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { getLocale, t } from "@/i18n";
import { formatDateTime, formatDay, toDay } from "@/lib/format";
import { cn } from "@/lib/utils";
import { RevokeDialog, WideTable } from "../components/api-keys";
import { EditKeyDialog } from "../components/key-form";
import {
  KeyExpiry,
  keyProjects,
  OwnerName,
  origin,
  ScopeBadges,
  useAllProjects,
  useKeyOwners,
} from "../components/key-parts";
import { actionText, type CallGroup, groupCalls, refusal } from "../components/key-words";
import { Loaded } from "../components/layout";
import { SettingsPage } from "../settings-page";

const often = 10_000;

/** One key: what it is on top, below it what it did. */
export default function ApiKeyRoute() {
  const { keyId = "" } = useParams({ strict: false });
  const keys = useApiKeys(often);
  const navigate = useNavigate();
  const revoke = useRevokeApiKey();
  const [editing, setEditing] = useState(false);
  const [revoking, setRevoking] = useState(false);
  const key = keys.data?.find((item) => item.id === keyId);
  const listed = (
    <Link to="/settings/api-keys" className="hover:text-foreground">
      {t("settings.page.apiKeys")}
    </Link>
  );

  return (
    <SettingsPage
      wide="very"
      fill="beside"
      title={key?.name ?? t("settings.page.apiKeys")}
      crumbs={key && [{ id: "keys", node: listed }]}
      actions={
        key &&
        key.revoked_at === null && (
          <>
            <IconButton
              label={t("keys.editItem", { name: key.name })}
              onClick={() => setEditing(true)}
            >
              <Pencil aria-hidden="true" />
            </IconButton>
            <IconButton
              label={t("settings.keys.revokeItem", { name: key.name })}
              onClick={() => setRevoking(true)}
            >
              <Trash2 aria-hidden="true" />
            </IconButton>
          </>
        )
      }
    >
      <Loaded query={keys}>
        {() =>
          key ? (
            <>
              <KeyFacts apiKey={key} />
              <Record key={key.id} apiKey={key} />
              <EditKeyDialog apiKey={editing ? key : null} onClose={() => setEditing(false)} />
              <RevokeDialog
                apiKey={revoking ? key : null}
                onClose={() => setRevoking(false)}
                onConfirm={async (id) => {
                  await revoke.mutateAsync(id);
                  await navigate({ to: "/settings/api-keys" });
                }}
              />
            </>
          ) : (
            <EmptyState
              icon={KeyRound}
              title={t("keys.gone")}
              description={t("keys.goneHint")}
              action={
                <Button asChild variant="outline">
                  <Link to="/settings/api-keys">{t("keys.all")}</Link>
                </Button>
              }
            />
          )
        }
      </Loaded>
    </SettingsPage>
  );
}

function KeyFacts({ apiKey }: { apiKey: ApiKey }) {
  const projects = useAllProjects();
  const owner = useKeyOwners().find((item) => item.id === apiKey.user_id);
  const where = origin(apiKey.last_used_client, apiKey.last_used_ip);
  const names = keyProjects(apiKey, projects);
  return (
    <dl className="grid shrink-0 grid-cols-2 gap-x-6 gap-y-4 @2xl:grid-cols-3 @4xl:grid-cols-6">
      <Fact label={t("keys.key")}>
        <code className="block truncate">{apiKey.prefix}…</code>
      </Fact>
      <Fact label={t("keys.owner")}>
        <OwnerName owner={owner} />
      </Fact>
      <Fact label={t("keys.access")}>
        <ScopeBadges scopes={apiKey.scopes} />
      </Fact>
      <Fact label={t("settings.keys.projects")}>
        <span className="line-clamp-2" title={names}>
          {names}
        </span>
      </Fact>
      <Fact label={t("keys.lastUse")} detail={where}>
        {apiKey.last_used_at === null ? (
          <span className="text-muted-foreground">{t("keys.notUsed")}</span>
        ) : (
          <RelativeTime value={apiKey.last_used_at} />
        )}
      </Fact>
      <Fact
        label={t("keys.expires")}
        detail={`${t("keys.created")}: ${formatDay(toDay(new Date(apiKey.created_at)))}`}
      >
        <KeyExpiry apiKey={apiKey} />
      </Fact>
    </dl>
  );
}

function Fact({
  label,
  detail,
  children,
}: {
  label: string;
  detail?: string;
  children: ReactNode;
}) {
  return (
    <div className="min-w-0">
      <dt className="text-muted-foreground text-xs">{label}</dt>
      <dd className="pt-1">
        {children}
        {detail && (
          <span className="block truncate text-muted-foreground text-xs" title={detail}>
            {detail}
          </span>
        )}
      </dd>
    </div>
  );
}

const views = ["all", "writes", "errors"] as const;
type View = (typeof views)[number];

function Record({ apiKey }: { apiKey: ApiKey }) {
  const [view, setView] = useState<View>("all");
  const only: ApiKeyCallFilter | undefined = view === "all" ? undefined : view;
  const calls = useApiKeyCalls(apiKey.id, only);
  const projects = useAllProjects();

  return (
    <section aria-label={t("keys.record")} className="flex min-h-0 grow flex-col gap-4">
      <div className="flex shrink-0 flex-wrap items-center justify-between gap-x-4 gap-y-2">
        <ToggleGroup
          type="single"
          variant="outline"
          spacing={0}
          value={view}
          onValueChange={(next) => setView(views.find((item) => item === next) ?? view)}
          aria-label={t("keys.recordOnly")}
        >
          {views.map((item) => (
            <ToggleGroupItem key={item} value={item}>
              {t(`keys.only.${item}`)}
            </ToggleGroupItem>
          ))}
        </ToggleGroup>
        <p className="text-muted-foreground text-xs">{t("keys.recordKept")}</p>
      </div>
      <Loaded query={calls}>
        {({ pages }) => {
          const groups = groupCalls(pages.flat());
          if (groups.length === 0) {
            return view === "all" ? (
              <EmptyState
                icon={History}
                title={t("keys.recordEmpty")}
                description={t("keys.recordEmptyHint")}
              />
            ) : (
              <EmptyState icon={History} title={t(`keys.recordEmpty.${view}`)} />
            );
          }
          return (
            <WideTable label={t("keys.record")}>
              <TableHeader>
                <TableRow className="hover:bg-transparent">
                  <TableHead className={cn(fromMedium, "w-34")}>{t("keys.time")}</TableHead>
                  <TableHead className={onlyColumn}>{t("keys.action")}</TableHead>
                  <TableHead className={cn(fromWide, "w-[26%]")}>{t("keys.about")}</TableHead>
                  <TableHead className={cn(fromMedium, "w-[22%] @4xl:w-[18%]")}>
                    {t("keys.result")}
                  </TableHead>
                  <TableHead className={cn(fromMedium, "w-[22%] @4xl:w-[17%]")}>
                    {t("keys.from")}
                  </TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {groups.map((group) => (
                  <CallRow key={group.call.id} group={group} projects={projects} />
                ))}
                {calls.hasNextPage && (
                  <TableRow className="hover:bg-transparent">
                    <TableCell colSpan={5} className="py-3 text-center">
                      <Button
                        variant="outline"
                        pending={calls.isFetchingNextPage}
                        onClick={() => void calls.fetchNextPage()}
                      >
                        {t("settings.loadMore")}
                      </Button>
                    </TableCell>
                  </TableRow>
                )}
              </TableBody>
            </WideTable>
          );
        }}
      </Loaded>
    </section>
  );
}

const fromMedium = "hidden @2xl:table-cell";
const fromWide = "hidden @4xl:table-cell";
/** Where the others are hidden, it ends at both edges. */
const onlyColumn = "@max-2xl:px-0";
const quiet = "truncate text-muted-foreground text-xs";

/** "14:02" today, "Dec 21, 14:02" before. */
function callTime(time: number): string {
  const date = new Date(time);
  const isToday = date.toDateString() === new Date().toDateString();
  return date.toLocaleString(getLocale(), {
    ...(!isToday && { day: "numeric", month: "short" }),
    hour: "numeric",
    minute: "2-digit",
  });
}

function CallRow({ group, projects }: { group: CallGroup; projects: Project[] }) {
  const { call, count, since } = group;
  const text = actionText({
    action: call.action,
    status: call.status,
    about: call,
    project: projects.find((project) => project.id === call.project_id)?.name,
    short: true,
  });
  const failed = refusal(call.status);
  const where = origin(call.client, call.ip);
  const range =
    count > 1
      ? t("keys.between", { count, from: callTime(since), to: callTime(call.created_at) })
      : undefined;
  const time = (
    <time
      dateTime={new Date(call.created_at).toISOString()}
      title={formatDateTime(call.created_at)}
    >
      {callTime(call.created_at)}
    </time>
  );
  return (
    <TableRow className="h-10">
      <TableCell className={cn(fromMedium, "text-muted-foreground tabular-nums")}>{time}</TableCell>
      <TableCell className={onlyColumn}>
        <div className="flex min-w-0 items-center gap-2">
          <span className="line-clamp-2 whitespace-normal" title={text}>
            {text}
          </span>
          {count > 1 && (
            <Badge variant="secondary" title={range} className="tabular-nums">
              <span aria-hidden="true">×{count.toLocaleString(getLocale())}</span>
              <span className="sr-only">{range}</span>
            </Badge>
          )}
        </div>
        <div className="truncate @4xl:hidden">
          <About call={call} />
        </div>
        <div className={cn(quiet, "@2xl:hidden")}>
          {time}
          {failed && <span className="text-destructive"> · {failed}</span>}
          {where && ` · ${where}`}
        </div>
      </TableCell>
      <TableCell className={cn(fromWide, "truncate")}>
        <About call={call} />
      </TableCell>
      <TableCell className={cn(fromMedium, "truncate")} title={failed ?? undefined}>
        {failed ? (
          <span className="text-destructive">{failed}</span>
        ) : (
          <span className="text-muted-foreground">{t("keys.worked")}</span>
        )}
      </TableCell>
      <TableCell className={fromMedium}>
        <div className="truncate" title={call.client}>
          {call.client || call.ip}
        </div>
        {call.client && <div className={quiet}>{call.ip}</div>}
      </TableCell>
    </TableRow>
  );
}

/** The title of the issue or page, which leads there. */
function About({ call }: { call: ApiKeyCall }) {
  const style =
    "rounded-sm text-muted-foreground outline-none hover:text-foreground hover:underline focus-visible:ring-2 focus-visible:ring-ring";
  if (call.issue_id) {
    return (
      <Link to="/i/$ref" params={{ ref: call.issue_id }} title={call.title} className={style}>
        {call.title}
      </Link>
    );
  }
  if (call.page_id) {
    return (
      <Link to="/p/$id" params={{ id: call.page_id }} title={call.title} className={style}>
        {call.title}
      </Link>
    );
  }
  return null;
}
