import { ListFilter, Search, UserRound, X } from "lucide-react";
import { type ReactNode, useEffect, useEffectEvent, useState } from "react";
import { useIssues } from "@/api/issues";
import { useLabels } from "@/api/labels";
import { useMembers } from "@/api/members";
import { useReleases, useSprints } from "@/api/planning";
import { useProjectDetail } from "@/api/projects";
import type { ProjectDetail } from "@/api/types";
import { DatePicker } from "@/components/date-picker";
import { ColorDot } from "@/components/label-badge";
import { Button } from "@/components/ui/button";
import { InputGroup, InputGroupAddon, InputGroupInput } from "@/components/ui/input-group";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { UserAvatar } from "@/components/user-avatar";
import { t } from "@/i18n";
import { formatDay } from "@/lib/format";
import {
  categories,
  hasFilters,
  type IssueFilters,
  readFilters,
  splitNegation,
  withNegation,
} from "./filters";
import { type Option, OptionList, OptionPicker } from "./picker";
import { none, priorityOptions, statusOptions, typeOptions } from "./property-pickers";
import { SavedFilters } from "./saved-filters";

interface IssueFilterBarProps {
  workspaceId: string;
  /** Leave it out on screens that show several projects. */
  projectId?: string;
  filters: IssueFilters;
  onChange: (next: IssueFilters) => void;
  /** Filters that make no sense on this screen, such as the sprint on a sprint board. */
  without?: (keyof IssueFilters)[];
}

type ListKey =
  | "status_id"
  | "category"
  | "type_id"
  | "priority"
  | "assignee_id"
  | "label_id"
  | "sprint_id"
  | "parent_id"
  | "release_id"
  | `field.${string}`;

interface Dimension {
  key: ListKey;
  label: string;
  options: Option[];
}

const dueKey = "due";

export function IssueFilterBar({
  workspaceId,
  projectId,
  filters,
  onChange,
  without = [],
}: IssueFilterBarProps) {
  const dimensions = useDimensions(workspaceId, projectId).filter(
    (dimension) => !without.includes(dimension.key),
  );
  const active = dimensions.filter((dimension) => filters[dimension.key] !== undefined);
  const hasDue = filters.due_from !== undefined || filters.due_to !== undefined;

  return (
    <search aria-label={t("issues.filter.label")} className="flex min-w-0 flex-wrap gap-1.5">
      <SearchInput value={filters.q ?? ""} onChange={(q) => onChange({ ...filters, q })} />
      <AddFilter dimensions={dimensions} filters={filters} onChange={onChange} />
      {active.map((dimension) => (
        <FilterChip
          key={dimension.key}
          dimension={dimension}
          value={filters[dimension.key] ?? []}
          onChange={(next) => onChange(readFilters({ ...filters, [dimension.key]: next }))}
        />
      ))}
      {hasDue && <DueChip filters={filters} onChange={onChange} />}
      {hasFilters(filters) && (
        <Button variant="ghost" onClick={() => onChange({})}>
          {t("issues.filter.clear")}
        </Button>
      )}
      <SavedFilters
        workspaceId={workspaceId}
        projectId={projectId}
        filters={filters}
        onChange={onChange}
      />
    </search>
  );
}

/** The epics of a project, in board order. */
export function useEpics(workspaceId: string, project: ProjectDetail | undefined) {
  const types = project?.types.filter((type) => type.level === "epic").map((type) => type.id) ?? [];
  return useIssues(
    workspaceId,
    { project_id: project?.id, type_id: types },
    { enabled: types.length > 0 },
  );
}

/** What can be filtered. Statuses, types and sprints belong to one project. */
function useDimensions(workspaceId: string, projectId: string | undefined): Dimension[] {
  const project = useProjectDetail(projectId).data;
  const members = useMembers(workspaceId).data ?? [];
  const labels = useLabels(workspaceId).data ?? [];
  const sprints = useSprints(project?.sprints_enabled ? projectId : undefined).data ?? [];
  const releases = useReleases(projectId).data ?? [];
  const epics = useEpics(workspaceId, project).data?.items ?? [];

  const people: Option[] = [
    { value: "me", label: t("issues.filter.me"), icon: <UserRound aria-hidden="true" /> },
    {
      value: "none",
      label: t("common.userPicker.unassigned"),
      icon: <UserAvatar user={null} size="sm" decorative />,
    },
    ...members.map(({ user }) => ({
      value: user.id,
      label: user.name,
      icon: <UserAvatar user={user} size="sm" decorative />,
    })),
  ];

  const all: Dimension[] = [
    {
      key: "status_id",
      label: t("issues.field.status"),
      options: project ? statusOptions(project) : [],
    },
    {
      key: "category",
      label: t("issues.field.status"),
      options: projectId
        ? []
        : categories.map((value) => ({ value, label: t(`common.category.${value}`) })),
    },
    { key: "priority", label: t("issues.field.priority"), options: priorityOptions() },
    { key: "assignee_id", label: t("issues.field.assignee"), options: people },
    {
      key: "type_id",
      label: t("issues.field.type"),
      options: project ? typeOptions(project) : [],
    },
    {
      key: "label_id",
      label: t("issues.field.labels"),
      options: labels.map((label) => ({
        value: label.id,
        label: label.name,
        icon: <ColorDot color={label.color} />,
      })),
    },
    {
      key: "parent_id",
      label: t("issues.field.epic"),
      options: epics.length
        ? [
            { ...none(t("issues.none.epic")), value: "none" },
            ...epics.map((epic) => ({ value: epic.id, label: `${epic.key} ${epic.title}` })),
          ]
        : [],
    },
    {
      key: "sprint_id",
      label: t("issues.field.sprint"),
      options: sprints.length
        ? [
            { value: "active", label: t("issues.filter.activeSprint") },
            { ...none(t("issues.none.sprint")), value: "none" },
            ...sprints.map((sprint) => ({ value: sprint.id, label: sprint.name })),
          ]
        : [],
    },
    {
      key: "release_id",
      label: t("issues.field.releases"),
      options: releases.map((release) => ({ value: release.id, label: release.name })),
    },
    ...(project?.fields ?? []).map((field) => ({
      key: `field.${field.id}` as const,
      label: field.name,
      options: field.options.map((option) => ({ value: option, label: option })),
    })),
  ];
  return all.filter((dimension) => dimension.options.length > 0);
}

function SearchInput({
  value,
  onChange,
}: {
  value: string;
  onChange: (value: string | undefined) => void;
}) {
  const [text, setText] = useState(value);
  const [known, setKnown] = useState(value);
  if (known !== value) {
    // The filter changed elsewhere, for example with "clear" or a saved filter.
    setKnown(value);
    if (value !== text.trim()) setText(value);
  }

  const send = useEffectEvent((next: string) => {
    if (next !== value) onChange(next || undefined);
  });
  useEffect(() => {
    const timer = setTimeout(() => send(text.trim()), 250);
    return () => clearTimeout(timer);
  }, [text]);

  return (
    <InputGroup className="w-44">
      <InputGroupAddon>
        <Search aria-hidden="true" />
      </InputGroupAddon>
      <InputGroupInput
        type="search"
        aria-label={t("issues.filter.search")}
        placeholder={t("issues.filter.search")}
        value={text}
        onChange={(event) => setText(event.target.value)}
      />
    </InputGroup>
  );
}

interface FilterControlProps {
  filters: IssueFilters;
  onChange: (next: IssueFilters) => void;
}

/** First what to filter by, then the values. */
function AddFilter({
  dimensions,
  filters,
  onChange,
}: FilterControlProps & { dimensions: Dimension[] }) {
  const [open, setOpen] = useState(false);
  const [key, setKey] = useState<string>();
  const dimension = dimensions.find((item) => item.key === key);
  const label = t("issues.filter.add");

  return (
    <Popover
      open={open}
      onOpenChange={(next) => {
        setOpen(next);
        setKey(undefined);
      }}
    >
      <PopoverTrigger asChild>
        <Button variant="outline">
          <ListFilter aria-hidden="true" />
          {label}
        </Button>
      </PopoverTrigger>
      <PopoverContent align="start" className="w-60 p-0" aria-label={dimension?.label ?? label}>
        {key === dueKey && <DueRange filters={filters} onChange={onChange} />}
        {dimension && (
          <OptionList
            key={dimension.key}
            multiple
            label={dimension.label}
            options={dimension.options}
            value={splitNegation(filters[dimension.key]).values}
            onChange={(next) => {
              const { negated } = splitNegation(filters[dimension.key]);
              onChange(readFilters({ ...filters, [dimension.key]: withNegation(next, negated) }));
            }}
            onDone={() => setOpen(false)}
          />
        )}
        {key === undefined && (
          <OptionList
            label={label}
            options={[
              ...dimensions.map((item) => ({ value: item.key, label: item.label })),
              { value: dueKey, label: t("issues.field.due") },
            ]}
            value={[]}
            onChange={([next]) => setKey(next)}
            onDone={() => {}}
          />
        )}
      </PopoverContent>
    </Popover>
  );
}

function FilterChip({
  dimension,
  value,
  onChange,
}: {
  dimension: Dimension;
  value: string[];
  onChange: (next: string[]) => void;
}) {
  const { values, negated } = splitNegation(value);
  const names = values.map(
    (item) =>
      dimension.options.find((option) => option.value === item)?.label ??
      t("issues.filter.unknown"),
  );
  const text = names.length > 2 ? `${names[0]} +${names.length - 1}` : names.join(", ");
  return (
    <Chip label={dimension.label} onRemove={() => onChange([])}>
      <Button
        variant="ghost"
        className="rounded-r-none px-2 font-normal text-muted-foreground"
        title={t("issues.filter.toggle")}
        onClick={() => onChange(withNegation(values, !negated))}
      >
        {t(negated ? "issues.filter.isNot" : "issues.filter.is", { name: dimension.label })}
      </Button>
      <OptionPicker
        multiple
        label={dimension.label}
        options={dimension.options}
        value={values}
        onChange={(next) => onChange(withNegation(next, negated))}
        trigger={
          <Button
            variant="ghost"
            className="max-w-48 rounded-none px-1.5 font-normal"
            aria-label={`${dimension.label}: ${text}`}
          >
            <span className="truncate">{text}</span>
          </Button>
        }
      />
    </Chip>
  );
}

function Chip({
  label,
  onRemove,
  children,
}: {
  label: string;
  onRemove: () => void;
  children: ReactNode;
}) {
  return (
    <span className="inline-flex h-8 min-w-0 items-center rounded-lg border">
      {children}
      <Button
        variant="ghost"
        size="icon-sm"
        className="rounded-l-none"
        aria-label={t("issues.filter.remove", { name: label })}
        onClick={onRemove}
      >
        <X aria-hidden="true" />
      </Button>
    </span>
  );
}

function DueChip({ filters, onChange }: FilterControlProps) {
  const { due_from: from, due_to: to } = filters;
  const text =
    from && to
      ? `${formatDay(from)} – ${formatDay(to)}`
      : from
        ? t("issues.filter.dueFrom", { date: formatDay(from) })
        : t("issues.filter.dueTo", { date: formatDay(to ?? "") });
  const label = t("issues.field.due");
  return (
    <Chip
      label={label}
      onRemove={() => onChange({ ...filters, due_from: undefined, due_to: undefined })}
    >
      <Popover>
        <PopoverTrigger asChild>
          <Button variant="ghost" className="rounded-r-none font-normal">
            <span className="text-muted-foreground">{label}</span>
            <span className="tabular-nums">{text}</span>
          </Button>
        </PopoverTrigger>
        <PopoverContent align="start" className="w-60 p-0" aria-label={label}>
          <DueRange filters={filters} onChange={onChange} />
        </PopoverContent>
      </Popover>
    </Chip>
  );
}

function DueRange({ filters, onChange }: FilterControlProps) {
  return (
    <div className="grid gap-2 p-3">
      <DatePicker
        label={t("issues.filter.dueAfter")}
        placeholder={t("issues.filter.dueAfter")}
        value={filters.due_from ?? null}
        onChange={(day) => onChange({ ...filters, due_from: day ?? undefined })}
      />
      <DatePicker
        label={t("issues.filter.dueBefore")}
        placeholder={t("issues.filter.dueBefore")}
        value={filters.due_to ?? null}
        onChange={(day) => onChange({ ...filters, due_to: day ?? undefined })}
      />
    </div>
  );
}
