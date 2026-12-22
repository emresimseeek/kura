import { ScrollText, X } from "lucide-react";
import { type ReactNode, useState } from "react";
import { useAudit } from "@/api/admin";
import type { AuditEntry } from "@/api/types";
import { Choice } from "@/components/choice";
import { EmptyState } from "@/components/empty-state";
import { ListSkeleton } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { t } from "@/i18n";
import { formatDateTime } from "@/lib/format";
import { Loaded, rowsClass } from "../components/layout";
import { SettingsPage } from "../settings-page";

/** What the part of an action before the dot can be. */
const groups = [
  "user",
  "password",
  "two_factor",
  "provider",
  "api_key",
  "member",
  "agent",
  "invitation",
  "workspace",
  "project",
  "webhook",
  "settings",
] as const;

interface Chosen {
  id: string;
  name: string;
}

export default function AdminAuditRoute() {
  const [group, setGroup] = useState("");
  const [actor, setActor] = useState<Chosen | null>(null);
  const [target, setTarget] = useState<(Chosen & { type: string }) | null>(null);
  const audit = useAudit({
    action: group || undefined,
    actor_id: actor?.id,
    target_type: target?.type,
    target_id: target?.id,
  });
  const clear = () => {
    setGroup("");
    setActor(null);
    setTarget(null);
  };

  return (
    <SettingsPage title={t("settings.page.audit")}>
      <div className="grid grid-cols-1 gap-4">
        <div className="flex flex-wrap items-center gap-2">
          <Choice
            label={t("settings.audit.actionColumn")}
            className="w-56"
            value={group}
            onChange={setGroup}
            options={[
              { value: "", label: t("settings.audit.all") },
              ...groups.map((value) => ({ value, label: t(`settings.audit.group.${value}`) })),
            ]}
          />
          {actor && (
            <Chip onRemove={() => setActor(null)}>
              {t("settings.audit.actor")}: {actor.name}
            </Chip>
          )}
          {target && (
            <Chip onRemove={() => setTarget(null)}>
              {t("settings.audit.target")}: {target.name}
            </Chip>
          )}
        </div>
        <Loaded query={audit} skeleton={<ListSkeleton />}>
          {(data) => {
            const entries = data.pages.flat();
            if (entries.length === 0) {
              return (
                <EmptyState
                  icon={ScrollText}
                  title={t("settings.audit.empty")}
                  action={
                    (group || actor || target) && (
                      <Button variant="outline" onClick={clear}>
                        {t("planning.clearFilters")}
                      </Button>
                    )
                  }
                />
              );
            }
            return (
              <>
                <ul className={rowsClass}>
                  {entries.map((entry) => (
                    <Entry
                      key={entry.id}
                      entry={entry}
                      onActor={setActor}
                      onTarget={(chosen) => setTarget({ ...chosen, type: entry.target_type })}
                    />
                  ))}
                </ul>
                {audit.hasNextPage && (
                  <Button
                    variant="outline"
                    className="justify-self-start"
                    pending={audit.isFetchingNextPage}
                    onClick={() => void audit.fetchNextPage()}
                  >
                    {t("settings.loadMore")}
                  </Button>
                )}
              </>
            );
          }}
        </Loaded>
      </div>
    </SettingsPage>
  );
}

/** When, who and what. Where there is no room for three columns, what happened comes first. */
function Entry({
  entry,
  onActor,
  onTarget,
}: {
  entry: AuditEntry;
  onActor: (chosen: Chosen) => void;
  onTarget: (chosen: Chosen) => void;
}) {
  const target = entry.target_name || entry.target_id;
  return (
    <li className="flex min-h-9 flex-wrap gap-x-3 py-2 @xl:flex-nowrap">
      <span className="order-2 shrink-0 text-muted-foreground tabular-nums @max-xl:text-xs @xl:order-none @xl:w-40">
        {formatDateTime(entry.created_at)}
      </span>
      <div className="order-3 flex min-w-0 items-start text-muted-foreground @max-xl:flex-1 @max-xl:text-xs @xl:order-none @xl:w-36 @xl:shrink-0 @xl:text-foreground">
        <FilterButton
          id={entry.actor_id}
          name={entry.actor_name || t("settings.audit.system")}
          onChoose={onActor}
        />
      </div>
      <div className="min-w-0 @max-xl:w-full @xl:flex-1">
        <div className="flex min-w-0 gap-1">
          <span className="shrink-0">
            {known(`settings.audit.action.${entry.action}`) ?? entry.action}
            {target && ":"}
          </span>
          {target && <FilterButton id={entry.target_id} name={target} onChoose={onTarget} />}
        </div>
        <Details entry={entry} />
      </div>
    </li>
  );
}

function Chip({ onRemove, children }: { onRemove: () => void; children: ReactNode }) {
  return (
    <span className="inline-flex h-8 max-w-64 items-center gap-1 rounded-md border pl-2">
      <span className="truncate">{children}</span>
      <Button variant="ghost" size="icon-xs" aria-label={t("common.clear")} onClick={onRemove}>
        <X aria-hidden="true" />
      </Button>
    </span>
  );
}

/** A name that narrows the log to its entries. */
function FilterButton({
  id,
  name,
  onChoose,
}: {
  id: string | null;
  name: string;
  onChoose: (chosen: Chosen) => void;
}) {
  if (!id) return <span className="min-w-0 truncate">{name}</span>;
  return (
    <button
      type="button"
      title={t("settings.audit.only", { name })}
      onClick={() => onChoose({ id, name })}
      className="min-w-0 truncate rounded-sm text-left outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring"
    >
      {name}
    </button>
  );
}

/** The text of a key made from what the server sent, if there is one. */
function known(key: string): string | undefined {
  const text = (t as (key: string) => string)(key);
  return text === key ? undefined : text;
}

const isId = (value: unknown) => typeof value === "string" && /^[0-9a-f-]{36}$/.test(value);

function factText(value: unknown): string {
  if (typeof value === "boolean") return t(value ? "settings.yes" : "settings.no");
  if (Array.isArray(value)) return value.map(factText).join(", ");
  return typeof value === "string"
    ? (known(`common.role.${value}`) ?? value)
    : JSON.stringify(value);
}

/** What the server noted, and from where. IDs tell a reader nothing, and names stand above. */
function Details({ entry }: { entry: AuditEntry }) {
  const noted =
    typeof entry.details === "object" && entry.details !== null
      ? Object.entries(entry.details)
      : [];
  const facts = noted
    .filter(
      ([name, value]) =>
        value !== null &&
        name !== "name" &&
        value !== entry.target_name &&
        !isId(value) &&
        !(Array.isArray(value) && (value.length === 0 || value.some(isId))),
    )
    .map(
      ([name, value]) => `${known(`settings.audit.detail.${name}`) ?? name}: ${factText(value)}`,
    );
  if (entry.ip) facts.push(`IP: ${entry.ip}`);
  if (facts.length === 0) return null;
  return (
    <p className="break-words text-muted-foreground text-xs tabular-nums">{facts.join(" · ")}</p>
  );
}
