import { ScrollText, X } from "lucide-react";
import { type ReactNode, useState } from "react";
import { useAudit } from "@/api/admin";
import type { AuditEntry } from "@/api/types";
import { EmptyState } from "@/components/empty-state";
import { Button } from "@/components/ui/button";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { t } from "@/i18n";
import { formatDateTime } from "@/lib/format";
import { SelectField } from "../components/form";
import { Loaded } from "../components/layout";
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
    <SettingsPage wide title={t("settings.page.audit")}>
      <div className="flex flex-wrap items-end gap-2">
        <div className="w-56">
          <SelectField
            label={t("settings.audit.actionColumn")}
            value={group}
            onChange={setGroup}
            options={[
              { value: "", label: t("settings.audit.all") },
              ...groups.map((value) => ({ value, label: t(`settings.audit.group.${value}`) })),
            ]}
          />
        </div>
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
      <Loaded query={audit}>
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
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>{t("settings.audit.time")}</TableHead>
                    <TableHead>{t("settings.audit.actor")}</TableHead>
                    <TableHead>{t("settings.audit.actionColumn")}</TableHead>
                    <TableHead>{t("settings.audit.target")}</TableHead>
                    <TableHead className="text-right">{t("settings.audit.ip")}</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {entries.map((entry) => (
                    <TableRow key={entry.id} className="align-top">
                      <TableCell className="tabular-nums">
                        {formatDateTime(entry.created_at)}
                      </TableCell>
                      <TableCell>
                        <FilterButton
                          id={entry.actor_id}
                          name={entry.actor_name || t("settings.audit.system")}
                          onChoose={setActor}
                        />
                      </TableCell>
                      <TableCell>
                        {known(`settings.audit.action.${entry.action}`) ?? entry.action}
                        <Details entry={entry} />
                      </TableCell>
                      <TableCell>
                        <FilterButton
                          id={entry.target_id}
                          name={entry.target_name || entry.target_id}
                          onChoose={(chosen) => setTarget({ ...chosen, type: entry.target_type })}
                        />
                      </TableCell>
                      <TableCell className="text-right tabular-nums">{entry.ip}</TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
              {audit.hasNextPage && (
                <Button
                  variant="outline"
                  className="mt-3"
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
    </SettingsPage>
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
  if (!id) return name;
  return (
    <button
      type="button"
      title={t("settings.audit.only", { name })}
      onClick={() => onChoose({ id, name })}
      className="max-w-48 truncate rounded-sm text-left outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring"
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

/** What the server noted. IDs tell a reader nothing, and the name stands in the target. */
function Details({ entry }: { entry: AuditEntry }) {
  if (typeof entry.details !== "object" || entry.details === null) return null;
  const facts = Object.entries(entry.details).filter(
    ([name, value]) =>
      value !== null &&
      name !== "name" &&
      value !== entry.target_name &&
      !isId(value) &&
      !(Array.isArray(value) && (value.length === 0 || value.some(isId))),
  );
  if (facts.length === 0) return null;
  return (
    <ul className="max-w-80 whitespace-normal break-words text-muted-foreground text-xs">
      {facts.map(([name, value]) => (
        <li key={name}>
          {known(`settings.audit.detail.${name}`) ?? name}: {factText(value)}
        </li>
      ))}
    </ul>
  );
}
