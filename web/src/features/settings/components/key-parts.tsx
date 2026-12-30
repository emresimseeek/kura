import { useQueries } from "@tanstack/react-query";
import { useAccount } from "@/api/account";
import { membersQuery } from "@/api/members";
import { projectsQuery } from "@/api/projects";
import type { ApiKey, ApiKeyScope, Person, Project } from "@/api/types";
import { useWorkspaces } from "@/api/workspaces";
import { PersonName } from "@/components/person-name";
import { RelativeTime } from "@/components/relative-time";
import { Badge } from "@/components/ui/badge";
import { UserAvatar } from "@/components/user-avatar";
import { t } from "@/i18n";
import { formatDateTime, formatDay, toDay } from "@/lib/format";
import { personName } from "@/lib/person";
import { keyState } from "./key-words";

/** Every project the signed-in person can see, across workspaces. */
export function useAllProjects(): Project[] {
  const workspaces = useWorkspaces().data ?? [];
  const lists = useQueries({ queries: workspaces.map((item) => projectsQuery(item.id)) });
  return lists.flatMap((list) => list.data ?? []);
}

export interface KeyOwner
  extends Pick<Person, "id" | "name" | "kind" | "avatar_file_id" | "owner_name"> {
  program?: string | null;
  /** Where an agent works. Empty for the signed-in person. */
  workspaces: string[];
}

export interface KeyOwnersState {
  pending: boolean;
  fetching: boolean;
  isError: boolean;
  error: unknown;
  retry: () => void;
}

/** Loading and failure state of the queries behind useKeyOwners. */
export function useKeyOwnersState(): KeyOwnersState {
  const workspaces = useWorkspaces();
  const members = useQueries({
    queries: (workspaces.data ?? []).map((item) => membersQuery(item.id)),
  });
  const pending = workspaces.isPending || members.some((query) => query.isPending);
  const fetching = workspaces.isFetching || members.some((query) => query.isFetching);
  const failedMember = members.find((query) => query.isError);
  const isError = workspaces.isError || failedMember !== undefined;
  const error = workspaces.isError ? workspaces.error : failedMember?.error;
  const retry = () => {
    if (workspaces.isError) void workspaces.refetch();
    for (const query of members) {
      if (query.isError) void query.refetch();
    }
  };
  return { pending, fetching, isError, error, retry };
}

/** Whose keys the signed-in person manages: their own and those of their agents. */
export function useKeyOwners(): KeyOwner[] {
  const account = useAccount();
  const workspaces = useWorkspaces().data ?? [];
  const members = useQueries({ queries: workspaces.map((item) => membersQuery(item.id)) });
  const agents = new Map<string, KeyOwner>();
  workspaces.forEach((workspace, index) => {
    for (const { user } of members[index]?.data ?? []) {
      // A key belongs to a connected program, never to a runner agent or a program name.
      if (
        user.kind !== "agent" ||
        user.agent_type === "runner" ||
        user.owner_id !== account.id ||
        user.program_of
      ) {
        continue;
      }
      const known = agents.get(user.id);
      if (known) known.workspaces.push(workspace.id);
      else agents.set(user.id, { ...user, workspaces: [workspace.id] });
    }
  });
  const byName = [...agents.values()].sort((a, b) => a.name.localeCompare(b.name));
  return [{ ...account, workspaces: [] }, ...byName];
}

/** The signed-in person is "You". An agent that works nowhere any more has lost its name. */
export function ownerName(owner?: KeyOwner): string {
  if (!owner) return t("common.agent");
  return owner.kind === "agent" ? personName(owner) : t("keys.you");
}

/** A picture and a name. */
export function OwnerName({ owner }: { owner?: KeyOwner }) {
  if (!owner) return ownerName();
  return (
    <span className="flex min-w-0 items-center gap-1.5">
      <UserAvatar user={owner} size="xs" decorative />
      {owner.kind === "agent" ? (
        <PersonName user={owner} />
      ) : (
        <span className="truncate" title={owner.name}>
          {ownerName(owner)}
        </span>
      )}
    </span>
  );
}

export function ScopeBadges({ scopes }: { scopes: ApiKeyScope[] }) {
  return (
    <span className="flex flex-wrap gap-1">
      {scopes.map((scope) => (
        <Badge key={scope} variant={scope === "delete" ? "destructive" : "secondary"}>
          {t(`settings.keys.scope.${scope}`)}
        </Badge>
      ))}
    </span>
  );
}

export function keyProjects(key: ApiKey, projects: Project[]): string {
  if (!key.limited) return t("settings.keys.allProjects");
  if (key.project_ids.length === 0) return t("settings.keys.noProjects");
  const names = key.project_ids.flatMap(
    (id) => projects.find((project) => project.id === id)?.name ?? [],
  );
  const rest = key.project_ids.length - names.length;
  return [...names, ...(rest > 0 ? [t("keys.moreProjects", { count: rest })] : [])].join(", ");
}

/** The end of a key, louder the nearer it is. */
export function KeyExpiry({ apiKey }: { apiKey: ApiKey }) {
  const state = keyState(apiKey);
  if (apiKey.revoked_at !== null) {
    return (
      <span title={formatDateTime(apiKey.revoked_at)}>
        <Badge variant="outline">{t("keys.revoked")}</Badge>
      </span>
    );
  }
  if (apiKey.expires_at === null) {
    return <span className="text-muted-foreground">{t("keys.neverExpires")}</span>;
  }
  if (state === "expired") {
    return (
      <span title={formatDateTime(apiKey.expires_at)}>
        <Badge variant="destructive">{t("keys.expired")}</Badge>
      </span>
    );
  }
  if (state === "soon") {
    return <RelativeTime value={apiKey.expires_at} className="font-medium text-destructive" />;
  }
  return (
    <span title={formatDateTime(apiKey.expires_at)}>
      {formatDay(toDay(new Date(apiKey.expires_at)))}
    </span>
  );
}

/** Human label for how a connection key was created. */
export function keyKindLabel(kind: ApiKey["kind"]): string {
  return kind === "browser" ? t("settings.programs.kind.browser") : t("settings.programs.kind.key");
}

/** Window within which revoking a key warns that running sessions lose access immediately. */
export const recentlyUsedMs = 10 * 60_000;

/** True when a key was used within the last 10 minutes. */
export function wasRecentlyUsed(lastUsedAt: number | null | undefined, now = Date.now()): boolean {
  if (lastUsedAt == null) return false;
  const elapsed = now - lastUsedAt;
  return elapsed >= 0 && elapsed <= recentlyUsedMs;
}

/** Appends the running-session warning when a key was used within the last 10 minutes. */
export function revokeHintText(
  base: string,
  lastUsedAt: number | null | undefined,
  now = Date.now(),
): string {
  return wasRecentlyUsed(lastUsedAt, now) ? `${base} ${t("settings.keys.revokeRecent")}` : base;
}

/** The program and the address of a use. */
export const origin = (client: string, ip: string) => [client, ip].filter(Boolean).join(" · ");
