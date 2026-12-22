import { Link, useNavigate } from "@tanstack/react-router";
import { History, Pencil, Trash2 } from "lucide-react";
import { type MouseEvent, type ReactNode, useState } from "react";
import { useRevokeApiKey } from "@/api/account";
import type { ApiKey, Project } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { RelativeTime } from "@/components/relative-time";
import { RowMenu } from "@/components/row-menu";
import { DropdownMenuItem, DropdownMenuSeparator } from "@/components/ui/dropdown-menu";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import { EditKeyDialog } from "./key-form";
import {
  KeyExpiry,
  type KeyOwner,
  keyProjects,
  OwnerName,
  origin,
  ScopeBadges,
  useAllProjects,
} from "./key-parts";
import { actionText, refusal } from "./key-words";

/** The last thing a key did, in words, or that it was not used. */
function lastAction(key: ApiKey, projects: Project[]) {
  const call = key.last_call;
  if (key.last_used_at === null) return { text: t("keys.notUsed"), at: null, failed: null };
  if (!call) {
    // The record is shorter than the memory of the last action.
    const text = key.last_action ? actionText({ action: key.last_action }) : t("keys.connected");
    return { text, at: key.last_used_at, failed: null };
  }
  return {
    text: actionText({
      action: call.action,
      status: call.status,
      about: call,
      project: projects.find((project) => project.id === call.project_id)?.name,
    }),
    at: call.created_at,
    failed: refusal(call.status),
  };
}

/** A click on a row does the same as its link, unless it was meant for something else in it. */
export function onRowClick(open: () => void) {
  return (event: MouseEvent) => {
    const inside = (event.target as Element).closest("a, button, [role=menu], [role=menuitem]");
    if (inside || event.defaultPrevented || window.getSelection()?.toString()) return;
    open();
  };
}

/**
 * A table whose scroll bar lies in the free room right of it, so that its rows end at the edge of the
 * page. Its columns follow its own width.
 */
export function WideTable({ children, label }: { children: ReactNode; label: string }) {
  return (
    <div className="@container -mr-3 -ml-1 flex min-h-0 shrink flex-col">
      <Table
        aria-label={label}
        boxClassName="min-h-0"
        className="ml-1 w-[calc(100cqw-1rem)] table-fixed"
      >
        {children}
      </Table>
    </div>
  );
}

const quiet = "truncate text-muted-foreground text-xs";
const fromMedium = "hidden @2xl:table-cell";
const fromWide = "hidden @4xl:table-cell";

interface KeyTableProps {
  keys: ApiKey[];
  owners: KeyOwner[];
  /** Names the table. */
  label: string;
}

/** Keys with what they may do, what they did last and from where. A row opens the record of its key. */
export function KeyTable({ keys, owners, label }: KeyTableProps) {
  const projects = useAllProjects();
  const revoke = useRevokeApiKey();
  const navigate = useNavigate();
  const [editing, setEditing] = useState<ApiKey | null>(null);
  const [revoking, setRevoking] = useState<ApiKey | null>(null);
  return (
    <>
      <WideTable label={label}>
        <TableHeader>
          <TableRow className="hover:bg-transparent">
            <TableHead>{t("keys.key")}</TableHead>
            <TableHead className={cn(fromWide, "w-[14%]")}>{t("keys.owner")}</TableHead>
            <TableHead className={cn(fromMedium, "w-[27%] @4xl:w-[17%]")}>
              {t("keys.access")}
            </TableHead>
            <TableHead className={cn(fromMedium, "w-[32%] @4xl:w-[24%]")}>
              {t("keys.lastAction")}
            </TableHead>
            <TableHead className={cn(fromWide, "w-[14%]")}>{t("keys.from")}</TableHead>
            <TableHead className={cn(fromMedium, "w-28")}>{t("keys.expires")}</TableHead>
            <TableHead className="w-9">
              <span className="sr-only">{t("keys.menu")}</span>
            </TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {keys.map((key) => {
            const owner = owners.find((item) => item.id === key.user_id);
            const last = lastAction(key, projects);
            const where = origin(key.last_used_client, key.last_used_ip);
            const params = { keyId: key.id };
            const names = keyProjects(key, projects);
            const revoked = key.revoked_at !== null;
            return (
              <TableRow
                key={key.id}
                className={cn("h-13 cursor-pointer", revoked && "text-muted-foreground")}
                onClick={onRowClick(
                  () => void navigate({ to: "/settings/api-keys/$keyId", params }),
                )}
              >
                <TableCell>
                  <Link
                    to="/settings/api-keys/$keyId"
                    params={params}
                    title={key.name}
                    className="block truncate rounded-sm font-medium outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring"
                  >
                    {key.name}
                  </Link>
                  <div className={quiet}>
                    <span className="@4xl:hidden">
                      {owner?.kind === "agent" ? owner.name : t("keys.you")} ·{" "}
                    </span>
                    <code>{key.prefix}…</code>
                  </div>
                  <div className="grid gap-0.5 pt-1 @2xl:hidden">
                    <LastAction last={last} where={where} />
                    <div className="flex items-center gap-2 pt-1 text-xs">
                      <ScopeBadges scopes={key.scopes} />
                      {(key.expires_at !== null || revoked) && (
                        <span className="ml-auto">
                          <KeyExpiry apiKey={key} />
                        </span>
                      )}
                    </div>
                  </div>
                </TableCell>
                <TableCell className={fromWide}>
                  <OwnerName owner={owner} />
                </TableCell>
                <TableCell className={fromMedium}>
                  <ScopeBadges scopes={key.scopes} />
                  <div className={cn(quiet, "pt-0.5")} title={names}>
                    {names}
                  </div>
                </TableCell>
                <TableCell className={fromMedium}>
                  <LastAction last={last} where={where} hideWhere />
                </TableCell>
                <TableCell className={fromWide}>
                  {where && (
                    <>
                      <div className="truncate" title={key.last_used_client}>
                        {key.last_used_client || key.last_used_ip}
                      </div>
                      {key.last_used_client && <div className={quiet}>{key.last_used_ip}</div>}
                    </>
                  )}
                </TableCell>
                <TableCell className={cn(fromMedium, "tabular-nums")}>
                  <KeyExpiry apiKey={key} />
                </TableCell>
                <TableCell className="text-right">
                  <RowMenu
                    label={t("common.actionsFor", { name: key.name })}
                    className="-mr-1.5 text-muted-foreground"
                  >
                    <DropdownMenuItem
                      onSelect={() => void navigate({ to: "/settings/api-keys/$keyId", params })}
                    >
                      <History aria-hidden="true" />
                      {t("keys.open")}
                    </DropdownMenuItem>
                    {!revoked && (
                      <>
                        <DropdownMenuItem onSelect={() => setEditing(key)}>
                          <Pencil aria-hidden="true" />
                          {t("keys.edit")}
                        </DropdownMenuItem>
                        <DropdownMenuSeparator />
                        <DropdownMenuItem variant="destructive" onSelect={() => setRevoking(key)}>
                          <Trash2 aria-hidden="true" />
                          {t("settings.revoke")}
                        </DropdownMenuItem>
                      </>
                    )}
                  </RowMenu>
                </TableCell>
              </TableRow>
            );
          })}
        </TableBody>
      </WideTable>
      <EditKeyDialog apiKey={editing} onClose={() => setEditing(null)} />
      <RevokeDialog
        apiKey={revoking}
        onClose={() => setRevoking(null)}
        onConfirm={(id) => revoke.mutateAsync(id)}
      />
    </>
  );
}

function LastAction({
  last,
  where,
  hideWhere,
}: {
  last: ReturnType<typeof lastAction>;
  where: string;
  /** Where the place has a column of its own. */
  hideWhere?: boolean;
}) {
  if (last.at === null) return <span className="text-muted-foreground">{last.text}</span>;
  return (
    <>
      {/* Two lines, because the verb can stand at the end. */}
      <div className="line-clamp-2 whitespace-normal" title={last.text}>
        {last.text}
      </div>
      <div className={quiet}>
        <RelativeTime value={last.at} />
        {last.failed && <span className="text-destructive"> · {last.failed}</span>}
        {where && <span className={cn(hideWhere && "@4xl:hidden")}> · {where}</span>}
      </div>
    </>
  );
}

export function RevokeDialog({
  apiKey,
  onClose,
  onConfirm,
}: {
  apiKey: ApiKey | null;
  onClose: () => void;
  onConfirm: (id: string) => Promise<unknown>;
}) {
  return (
    <ConfirmDialog
      open={apiKey !== null}
      onOpenChange={onClose}
      title={t("settings.keys.revokeTitle", { name: apiKey?.name ?? "" })}
      description={t("settings.keys.revokeHint")}
      confirmLabel={t("settings.revoke")}
      onConfirm={() => onConfirm(apiKey?.id ?? "")}
    />
  );
}
