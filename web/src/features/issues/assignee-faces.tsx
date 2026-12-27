import { useQuery } from "@tanstack/react-query";
import { Check, UserRound, Users } from "lucide-react";
import { useMemo, useState } from "react";
import { accountQuery } from "@/api/account";
import { peopleQuery, useFindUser } from "@/api/members";
import type { Issue, Person } from "@/api/types";
import { PersonName } from "@/components/person-name";
import { Button } from "@/components/ui/button";
import {
  Command,
  CommandEmpty,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
} from "@/components/ui/command";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { UserAvatar } from "@/components/user-avatar";
import { getLocale, t } from "@/i18n";
import { formatNumber } from "@/lib/format";
import { ownerMarks, personName } from "@/lib/person";
import { commandFilter } from "@/lib/text";
import { cn } from "@/lib/utils";
import { changeFilters, type IssueFilters, splitNegation, withNegation } from "./filters";

export interface AssigneeEntry {
  /** User ID, "none" for unassigned, or "me" while the signed-in account is unknown. */
  id: string;
  count: number;
  selected: boolean;
}

export interface AssigneeSplit {
  all: AssigneeEntry[];
  visible: AssigneeEntry[];
  overflow: AssigneeEntry[];
}

export const maxVisibleAssignees = 5;

const unknownAvatar = { name: "?", kind: "human" as const, avatar_file_id: null };

export function hasAssigneeFilter(filters: IssueFilters): boolean {
  return filters.assignee_id !== undefined;
}

export function withoutAssigneeFilter(filters: IssueFilters): IssueFilters {
  if (filters.assignee_id === undefined) return filters;
  return changeFilters(filters, { assignee_id: undefined });
}

export function isAssigneeSelected(
  id: string,
  assigneeFilter: string[] | undefined,
  ownUserId?: string,
): boolean {
  const { values, negated } = splitNegation(assigneeFilter);
  if (negated || values.length === 0) return false;
  if (values.includes(id)) return true;
  return ownUserId !== undefined && id === ownUserId && values.includes("me");
}

/**
 * Toggles an assignee face in the filter while keeping all other filters intact.
 * While the assignee filter is negated ("is not"), clicking a face switches to a positive filter
 * showing only that assignee so the action matches one click showing only their cards.
 */
export function toggleAssigneeFilter(
  filters: IssueFilters,
  id: string,
  ownUserId?: string,
): IssueFilters {
  const { values, negated } = splitNegation(filters.assignee_id);
  if (negated) {
    return changeFilters(filters, { assignee_id: [id] });
  }
  const matches = (value: string) =>
    value === id || (ownUserId !== undefined && id === ownUserId && value === "me");
  const next = values.some(matches) ? values.filter((value) => !matches(value)) : [...values, id];
  return changeFilters(filters, {
    assignee_id: next.length > 0 ? withNegation(next, false) : undefined,
  });
}

/**
 * Counts issues per assignee and keeps positively chosen assignees even when they have no cards.
 * Assigned people come first by card count (then name, then ID), unassigned last. Selected entries
 * stay visible inline instead of hiding behind "+N", and a lone remaining person is shown directly.
 */
export function countAssignees(
  items: readonly Pick<Issue, "assignee_id">[],
  assigneeFilter: string[] | undefined,
  ownUserId?: string,
  options: { nameOf?: (id: string) => string; maxVisible?: number } = {},
): AssigneeSplit {
  const { nameOf = (id) => id, maxVisible = maxVisibleAssignees } = options;
  const counts = new Map<string, number>();
  for (const item of items) {
    const id = item.assignee_id ?? "none";
    counts.set(id, (counts.get(id) ?? 0) + 1);
  }
  const { values, negated } = splitNegation(assigneeFilter);
  if (!negated) {
    for (const raw of values) {
      const id = raw === "me" && ownUserId ? ownUserId : raw;
      if (id && !counts.has(id)) counts.set(id, 0);
    }
  }
  const all: AssigneeEntry[] = [...counts.entries()]
    .map(([id, count]) => ({
      id,
      count,
      selected: isAssigneeSelected(id, assigneeFilter, ownUserId),
    }))
    .sort((a, b) => {
      if (a.id === "none") return 1;
      if (b.id === "none") return -1;
      if (a.count !== b.count) return b.count - a.count;
      const byName = nameOf(a.id).localeCompare(nameOf(b.id));
      return byName !== 0 ? byName : a.id.localeCompare(b.id);
    });

  const candidates = all.length > maxVisible + 1 ? all.slice(0, maxVisible) : all;
  const rest = all.slice(candidates.length);
  const promoted = rest.filter((entry) => entry.selected);
  const remaining = rest.filter((entry) => !entry.selected);
  if (remaining.length === 1) {
    return { all, visible: all, overflow: [] };
  }
  return { all, visible: [...candidates, ...promoted], overflow: remaining };
}

function labelOf(id: string, user: Person | undefined | null): string {
  if (id === "none") return t("common.userPicker.unassigned");
  if (id === "me" && !user) return t("issues.filter.me");
  return user ? personName(user) : t("common.unknownUser");
}

function faceOf(id: string, user: Person | undefined | null) {
  if (id === "none") return <UserAvatar user={null} size="sm" decorative />;
  if (id === "me" && !user) {
    return (
      <span
        aria-hidden="true"
        className="inline-flex size-5 shrink-0 items-center justify-center rounded-full border text-muted-foreground"
      >
        <UserRound className="size-3.5" />
      </span>
    );
  }
  return <UserAvatar user={user ?? unknownAvatar} size="sm" decorative />;
}

interface AssigneeFacesProps {
  workspaceId: string;
  items: readonly Pick<Issue, "assignee_id">[];
  filters: IssueFilters;
  onChange: (next: IssueFilters) => void;
}

/** Row of assignee avatar toggle buttons beside search and Filter. */
export function AssigneeFaces({ workspaceId, items, filters, onChange }: AssigneeFacesProps) {
  const ownUserId = useQuery({ ...accountQuery, enabled: false }).data?.id;
  const { data: people } = useQuery(peopleQuery(workspaceId));
  const findUser = useFindUser(workspaceId);
  const locale = getLocale();
  const [open, setOpen] = useState(false);

  const owners = useMemo(() => ownerMarks(people ?? [], locale), [people, locale]);
  const { all, visible, overflow } = useMemo(
    () =>
      countAssignees(items, filters.assignee_id, ownUserId, {
        nameOf: (id) => labelOf(id, id === "none" ? null : findUser(id)),
      }),
    [items, filters.assignee_id, ownUserId, findUser],
  );

  if (all.length === 0) return null;
  const hasSelected = all.some((entry) => entry.selected);
  const hasOverflow = overflow.length > 0 || open;
  const toggle = (id: string) => onChange(toggleAssigneeFilter(filters, id, ownUserId));

  return (
    <fieldset
      aria-label={t("issues.filter.assignees")}
      className={cn(
        "m-0 flex max-w-full items-center gap-1 border-0 p-0 @max-xl:flex-1 @xl:shrink",
        hasOverflow ? "min-w-10" : "min-w-0",
      )}
    >
      <div className="no-scrollbar -mx-1 -my-1 flex min-w-0 items-center gap-1 overflow-x-auto px-1 py-1">
        {visible.map((entry) => {
          const user = entry.id === "none" ? null : findUser(entry.id);
          const label = labelOf(entry.id, user);
          const owner = entry.id === "none" ? undefined : owners.get(entry.id);
          const shortOwner = owner?.sameBadge ? owner.short : undefined;
          return (
            <Tooltip key={entry.id}>
              <TooltipTrigger asChild>
                <button
                  type="button"
                  aria-pressed={entry.selected}
                  aria-label={t("issues.filter.assigneeLabel", {
                    name: label,
                    count: entry.count,
                  })}
                  onClick={() => toggle(entry.id)}
                  className={cn(
                    "relative inline-flex h-8 shrink-0 items-center justify-center rounded-full outline-none transition-[background-color,box-shadow,opacity,scale] duration-(--motion-press) ease-(--motion-ease) motion-safe:active:scale-(--motion-press-scale)",
                    shortOwner ? "gap-1.5 px-2.5" : "w-8",
                    entry.selected
                      ? "bg-primary/10 ring-2 ring-primary ring-inset focus-visible:outline-2 focus-visible:outline-ring focus-visible:outline-offset-1"
                      : cn(
                          "hover:bg-muted focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset",
                          hasSelected && "opacity-60 hover:opacity-100",
                        ),
                  )}
                >
                  {faceOf(entry.id, user)}
                  {shortOwner && (
                    <span aria-hidden="true" className="max-w-24 truncate font-medium text-xs">
                      {shortOwner}
                    </span>
                  )}
                  {entry.selected && (
                    <span
                      aria-hidden="true"
                      data-slot="selected-badge"
                      className="absolute -top-0.5 right-0 flex size-3 items-center justify-center rounded-full bg-foreground text-background ring-1 ring-background"
                    >
                      <Check className="size-2" strokeWidth={3.25} />
                    </span>
                  )}
                </button>
              </TooltipTrigger>
              <TooltipContent>
                <span>{label}</span>
                <span className="text-background/70 tabular-nums">{formatNumber(entry.count)}</span>
              </TooltipContent>
            </Tooltip>
          );
        })}
      </div>
      {hasOverflow && (
        <Popover open={open} onOpenChange={setOpen}>
          <PopoverTrigger asChild>
            <Button
              type="button"
              variant="outline"
              aria-label={
                overflow.length > 0
                  ? t("issues.filter.moreAssignees", { count: overflow.length })
                  : t("issues.filter.assignees")
              }
              title={
                overflow.length > 0
                  ? t("issues.filter.moreAssignees", { count: overflow.length })
                  : t("issues.filter.assignees")
              }
              className="h-8 min-w-8 shrink-0 rounded-full px-2 font-medium text-muted-foreground text-xs tabular-nums hover:text-foreground"
            >
              {overflow.length > 0 ? (
                `+${formatNumber(overflow.length)}`
              ) : (
                <Users aria-hidden="true" className="size-3.5" />
              )}
            </Button>
          </PopoverTrigger>
          <PopoverContent
            align="start"
            className="w-72 p-0"
            aria-label={t("issues.filter.assignees")}
          >
            <Command filter={commandFilter} loop>
              <CommandInput
                placeholder={t("common.userPicker.search")}
                aria-label={t("common.userPicker.search")}
              />
              <CommandList>
                <CommandEmpty>{t("common.noResults")}</CommandEmpty>
                <CommandGroup>
                  {all.map((entry) => {
                    const user = entry.id === "none" ? null : findUser(entry.id);
                    const label = labelOf(entry.id, user);
                    return (
                      <CommandItem
                        key={entry.id}
                        value={entry.id}
                        keywords={[label]}
                        data-checked={entry.selected}
                        onSelect={() => toggle(entry.id)}
                        className="[&>svg:last-child]:ml-0"
                      >
                        {faceOf(entry.id, user)}
                        {user ? (
                          <PersonName user={user} />
                        ) : (
                          <span className="truncate">{label}</span>
                        )}
                        <span className="ml-auto shrink-0 text-muted-foreground text-xs tabular-nums">
                          {formatNumber(entry.count)}
                        </span>
                        {entry.selected && (
                          <span className="sr-only">{t("issues.picker.chosen")}</span>
                        )}
                      </CommandItem>
                    );
                  })}
                </CommandGroup>
              </CommandList>
            </Command>
          </PopoverContent>
        </Popover>
      )}
    </fieldset>
  );
}
