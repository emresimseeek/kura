import { Link, useNavigate } from "@tanstack/react-router";
import { History, Pencil, Trash2 } from "lucide-react";
import { type MouseEvent, type ReactNode, useState } from "react";
import { useRevokeApiKey } from "@/api/account";
import type { ApiKey, Project } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { RelativeTime } from "@/components/relative-time";
import { RowMenu } from "@/components/row-menu";
import { DropdownMenuItem, DropdownMenuSeparator } from "@/components/ui/dropdown-menu";
import { TableBody, TableCell, TableRow } from "@/components/ui/table";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import { EditKeyDialog } from "./key-form";
import {
  KeyExpiry,
  type KeyOwner,
  keyProjects,
  OwnerName,
  origin,
  ownerName,
  ScopeBadges,
  useAllProjects,
} from "./key-parts";
import {
  fromMedium,
  fromWide,
  GroupedKeyHead,
  groupedKeyFromMedium,
  groupedKeyFromWide,
  groupedKeyGrid,
  KeyTableHead,
  keyRowClass,
  WideTable,
} from "./key-table";
import { actionText, refusal } from "./key-words";

/** Program and address of the last call, or the last connection when no call is recorded. */
function lastFrom(key: ApiKey) {
  const client = key.last_call ? key.last_call.client : key.last_used_client;
  const ip = key.last_call ? key.last_call.ip : key.last_used_ip;
  return { client, ip, where: origin(client, ip) };
}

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
function onRowClick(open: () => void) {
  return (event: MouseEvent) => {
    const inside = (event.target as Element).closest("a, button, [role=menu], [role=menuitem]");
    if (inside || event.defaultPrevented || window.getSelection()?.toString()) return;
    open();
  };
}

const quiet = "truncate text-muted-foreground text-xs";

export interface KeyGroup {
  id: string;
  /** The row of the owner or agent at the top of the block. */
  header: ReactNode;
  /** Optional rows placed between the header and its keys (such as program name rows). */
  between?: ReactNode;
  keys: ApiKey[];
  /** Shown as a quiet line when the block shows keys and has none. */
  empty?: ReactNode;
  /** False hides the key area altogether (for agents owned by other people). */
  showKeys?: boolean;
}

/**
 * Lists owners or agents with their API keys indented directly beneath them.
 * One shared column header sits above the first block that shows keys, so every
 * column lines up at the same horizontal position across all blocks.
 */
export function KeyGroupList({ groups, label }: { groups: KeyGroup[]; label: string }) {
  const projects = useAllProjects();
  const revoke = useRevokeApiKey();
  const navigate = useNavigate();
  const [editing, setEditing] = useState<ApiKey | null>(null);
  const [revoking, setRevoking] = useState<ApiKey | null>(null);
  const hasAnyKeys = groups.some((group) => group.showKeys !== false && group.keys.length > 0);

  return (
    <section className="@container min-w-0" aria-label={label}>
      {hasAnyKeys && <GroupedKeyHead />}
      <div className="divide-y">
        {groups.map((group, index) => {
          const showKeys = group.showKeys !== false;
          return (
            <section
              key={group.id}
              className={cn(index > 0 ? "pt-5" : hasAnyKeys ? "pt-2" : "pt-0", "pb-3")}
            >
              {group.header}
              {group.between}
              {showKeys &&
                (group.keys.length > 0 ? (
                  <ul className="mt-1 divide-y divide-border/60 border-t border-border/60">
                    {group.keys.map((key) => {
                      const last = lastAction(key, projects);
                      const from = lastFrom(key);
                      const params = { keyId: key.id };
                      const names = keyProjects(key, projects);
                      const revoked = key.revoked_at !== null;
                      return (
                        <li
                          key={key.id}
                          className={cn(
                            groupedKeyGrid,
                            "min-h-13 cursor-pointer py-2 pl-7 transition-colors hover:bg-muted/40",
                            revoked && "text-muted-foreground",
                          )}
                          onClick={onRowClick(
                            () => void navigate({ to: "/settings/api-keys/$keyId", params }),
                          )}
                          onKeyDown={(event) => {
                            if (event.key === "Enter" && event.target === event.currentTarget) {
                              void navigate({ to: "/settings/api-keys/$keyId", params });
                            }
                          }}
                        >
                          <div className="min-w-0">
                            <Link
                              to="/settings/api-keys/$keyId"
                              params={params}
                              title={key.name}
                              className="block truncate rounded-sm font-medium outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring"
                            >
                              {key.name}
                            </Link>
                            <div className={quiet}>
                              <code>{key.prefix}…</code>
                            </div>
                            <div className="grid gap-0.5 pt-1 @2xl:hidden">
                              <LastAction last={last} where={from.where} />
                              <div className="flex items-center gap-2 pt-1 text-xs">
                                <ScopeBadges scopes={key.scopes} />
                                {(key.expires_at !== null || revoked) && (
                                  <span className="ml-auto">
                                    <KeyExpiry apiKey={key} />
                                  </span>
                                )}
                              </div>
                            </div>
                          </div>
                          <div className={groupedKeyFromMedium}>
                            <ScopeBadges scopes={key.scopes} />
                            <div className={cn(quiet, "pt-0.5")} title={names}>
                              {names}
                            </div>
                          </div>
                          <div className={groupedKeyFromMedium}>
                            <LastAction last={last} where={from.where} hideWhere />
                          </div>
                          <div className={groupedKeyFromWide}>
                            {from.where && (
                              <>
                                <div className="truncate" title={from.client}>
                                  {from.client || from.ip}
                                </div>
                                {from.client && <div className={quiet}>{from.ip}</div>}
                              </>
                            )}
                          </div>
                          <div className={cn(groupedKeyFromMedium, "tabular-nums")}>
                            <KeyExpiry apiKey={key} />
                          </div>
                          <div className="justify-self-end">
                            <RowMenu
                              label={t("common.actionsFor", { name: key.name })}
                              className="text-muted-foreground"
                            >
                              <DropdownMenuItem
                                onSelect={() =>
                                  void navigate({ to: "/settings/api-keys/$keyId", params })
                                }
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
                                  <DropdownMenuItem
                                    variant="destructive"
                                    onSelect={() => setRevoking(key)}
                                  >
                                    <Trash2 aria-hidden="true" />
                                    {t("settings.revoke")}
                                  </DropdownMenuItem>
                                </>
                              )}
                            </RowMenu>
                          </div>
                        </li>
                      );
                    })}
                  </ul>
                ) : (
                  group.empty
                ))}
            </section>
          );
        })}
      </div>
      <EditKeyDialog apiKey={editing} onClose={() => setEditing(null)} />
      <RevokeDialog
        apiKey={revoking}
        onClose={() => setRevoking(null)}
        onConfirm={(id) => revoke.mutateAsync(id)}
      />
    </section>
  );
}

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
        <KeyTableHead />
        <TableBody>
          {keys.map((key) => {
            const owner = owners.find((item) => item.id === key.user_id);
            const last = lastAction(key, projects);
            const from = lastFrom(key);
            const where = from.where;
            const params = { keyId: key.id };
            const names = keyProjects(key, projects);
            const revoked = key.revoked_at !== null;
            return (
              <TableRow
                key={key.id}
                className={cn(keyRowClass, "cursor-pointer", revoked && "text-muted-foreground")}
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
                    <span className="@4xl:hidden">{ownerName(owner)} · </span>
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
                      <div className="truncate" title={from.client}>
                        {from.client || from.ip}
                      </div>
                      {from.client && <div className={quiet}>{from.ip}</div>}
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
