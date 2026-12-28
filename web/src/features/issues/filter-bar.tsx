import { useQueries, useQuery } from "@tanstack/react-query";
import { ListFilter, Search, UserRound, X } from "lucide-react";
import { type ReactNode, useEffect, useEffectEvent, useRef, useState } from "react";
import { accountQuery } from "@/api/account";
import { isApiError } from "@/api/client";
import { useIssue, useIssues } from "@/api/issues";
import { useLabels } from "@/api/labels";
import { useMembers } from "@/api/members";
import { releasesQuery, sprintsQuery } from "@/api/planning";
import { useProjectDetail, useProjects } from "@/api/projects";
import { checksIssues } from "@/api/standards";
import type { CustomField, Issue, ProjectDetail } from "@/api/types";
import { DatePicker } from "@/components/date-picker";
import { IconButton } from "@/components/icon-button";
import { ColorDot } from "@/components/label-badge";
import { Actions, Toolbar } from "@/components/layout";
import { ProjectIcon } from "@/components/project-icon";
import { SearchField } from "@/components/search-field";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { UserAvatar } from "@/components/user-avatar";
import { t } from "@/i18n";
import { formatDay, formatNumber } from "@/lib/format";
import { groupUsers, personName } from "@/lib/person";
import { cn } from "@/lib/utils";
import { AssigneeFaces } from "./assignee-faces";
import {
  agentStates,
  categories,
  changeFilters,
  type FilterName,
  hasFilters,
  type IssueFilters,
  splitNegation,
  withNegation,
} from "./filters";
import { type Option, OptionList } from "./picker";
import {
  none,
  priorityOptions,
  releaseOptions,
  statusOptions,
  typeOptions,
} from "./property-pickers";
import { SavedFilters } from "./saved-filters";
import {
  chipLine,
  leadBarClass,
  leadToolsClass,
  toolbarChipsClass,
  toolbarSearchClass,
} from "./toolbar-classes";
import { epicsQuery } from "./views";

interface IssueToolbarProps {
  workspaceId: string;
  /** Leave it out on screens that show several projects. */
  projectId?: string;
  filters: IssueFilters;
  onChange: (next: IssueFilters) => void;
  /** What the screen adds to the filters. It is saved along, so that they find the same elsewhere. */
  added?: IssueFilters;
  /** Filters that make no sense on this screen, such as the sprint on a sprint board. */
  without?: readonly FilterName[];
  /** Issues without the assignee filter applied, for the quick avatar buttons. */
  assigneeItems?: readonly Pick<Issue, "assignee_id">[];
  /** The DisplayMenu. */
  display?: ReactNode;
  /**
   * What is in view, such as a month and the ways to another one. It leads the bar, and the tools
   * step back to icons at its end, so that one line is enough.
   */
  lead?: ReactNode;
  /** With a lead: what the screen can show beside its issues. Stands before the tools. */
  beside?: ReactNode;
}

type ListName =
  | "project_id"
  | "status_id"
  | "category"
  | "type_id"
  | "priority"
  | "assignee_id"
  | "reporter_id"
  | "label_id"
  | "sprint_id"
  | "parent_id"
  | "release_id"
  | "agent_state"
  | `field.${string}`;
type EmptyName = `field_empty.${string}`;
/** A filter for whether there is a value at all. */
type PresenceName = "due_date" | "start_date" | EmptyName;
type RangeStart =
  | "due_from"
  | "start_from"
  | "created_from"
  | "finished_from"
  | `field_from.${string}`;
type RangeEnd = "due_to" | "start_to" | "created_to" | "finished_to" | `field_to.${string}`;

/** Something to filter by, with the control that fits its values. */
type Dimension = { label: string } & (
  | { kind: "options"; name: ListName; options: Option[]; single?: boolean; presence?: EmptyName }
  | {
      kind: "range";
      name: RangeStart;
      end: RangeEnd;
      /** Left out where a missing value is no question, or one that the status answers. */
      presence?: PresenceName;
      type: "date" | "number";
    }
  | { kind: "text"; name: `field.${string}`; presence: EmptyName }
  | { kind: "choice"; name: "standard" | "ready"; choices: Choice[] }
);

/** One answer of a dimension, with the filters that ask for it. */
interface Choice {
  value: string;
  label: string;
  filters: Pick<IssueFilters, "standard" | "ready" | "blocked">;
}

/** Every filter that belongs to a dimension. */
function namesOf(dimension: Dimension): FilterName[] {
  switch (dimension.kind) {
    case "options":
      return dimension.presence ? [dimension.name, dimension.presence] : [dimension.name];
    case "range":
      return [dimension.name, dimension.end, ...(dimension.presence ? [dimension.presence] : [])];
    case "text":
      return [dimension.name, dimension.presence];
    case "choice":
      return dimension.choices.flatMap((choice) => Object.keys(choice.filters) as FilterName[]);
  }
}

const chosenOf = (choices: Choice[], filters: IssueFilters) =>
  choices.find((choice) =>
    Object.entries(choice.filters).every(([name, value]) => filters[name as FilterName] === value),
  );

const isActive = (dimension: Dimension, filters: IssueFilters) =>
  namesOf(dimension).some((name) => filters[name] !== undefined);

const cleared = (dimension: Dimension) =>
  Object.fromEntries(namesOf(dimension).map((name) => [name, undefined]));

type FilterChoiceProps = Pick<
  IssueToolbarProps,
  "workspaceId" | "projectId" | "filters" | "onChange" | "without"
>;

/** What can be filtered on a screen, and the filters in use as chips. */
function useFilterChoice({
  workspaceId,
  projectId,
  filters,
  onChange,
  without = [],
  canClear = true,
}: FilterChoiceProps & { canClear?: boolean }) {
  const { dimensions, loading } = useDimensions(workspaceId, projectId);
  const canChoose = (dimension: Dimension) => {
    // A project has its own statuses, and the categories only come with a link.
    if (dimension.name === "category") return !projectId;
    return dimension.kind !== "options" || dimension.options.length > 0;
  };
  // What cannot be chosen, such as a deleted sprint, still shows while it filters.
  const offered = dimensions.filter(
    (dimension) =>
      !without.includes(dimension.name) && (canChoose(dimension) || isActive(dimension, filters)),
  );
  const active = offered.filter((dimension) => isActive(dimension, filters));
  const known = new Set<string>(["q", ...offered.flatMap(namesOf)]);
  const unknown = loading ? [] : Object.keys(filters).filter((name) => !known.has(name));

  const chips = (
    <>
      {active.map((dimension) => (
        <FilterChip
          key={dimension.name}
          dimension={dimension}
          filters={filters}
          onChange={onChange}
        />
      ))}
      {unknown.length > 0 && (
        <Chip
          label={t("issues.filter.unknown")}
          onRemove={() =>
            onChange(
              changeFilters(filters, Object.fromEntries(unknown.map((name) => [name, undefined]))),
            )
          }
        >
          <span className="pl-2 text-muted-foreground">{t("issues.filter.unknown")}</span>
        </Chip>
      )}
      {canClear && (
        <Button variant="ghost" className="@max-4xl:first:pull-start" onClick={() => onChange({})}>
          {t("issues.filter.clear")}
        </Button>
      )}
    </>
  );

  return {
    count: active.length + unknown.length,
    chips,
    // Only the chips have what filters and cannot be chosen: a project would offer its status twice.
    add: { dimensions: offered.filter(canChoose), filters, onChange },
  };
}

/** The button and the chips of the bar alone, for a form that keeps a filter. */
export function FilterChoice(props: FilterChoiceProps) {
  const { count, chips, add } = useFilterChoice({ ...props, canClear: false });
  return (
    <div className="flex min-w-0 flex-wrap gap-2">
      <AddFilter {...add} />
      {count > 0 && chips}
    </div>
  );
}

/** The same bar on every view of issues. Which ones are shown stands left, how at the end. */
export function IssueToolbar({
  workspaceId,
  projectId,
  filters,
  onChange,
  added,
  without,
  assigneeItems,
  display,
  lead,
  beside,
}: IssueToolbarProps) {
  const choice = { workspaceId, projectId, filters, onChange, without };
  const { count, chips, add } = useFilterChoice(choice);
  const search = {
    value: filters.q ?? "",
    onChange: (q: string | undefined) => onChange({ ...filters, q }),
  };
  const saved = { workspaceId, projectId, filters, added, onChange };

  if (lead) {
    return (
      <LeadBar search={search} chips={count > 0 && chips} lead={lead}>
        {(icon) => (
          <>
            {beside}
            {icon}
            <AddFilter {...add} count={count} quiet />
            <SavedFilters {...saved} quiet />
            {display}
          </>
        )}
      </LeadBar>
    );
  }

  const showFaces = assigneeItems !== undefined && !without?.includes("assignee_id");
  const inlineChips = count <= 1;

  return (
    <Toolbar
      end={
        <>
          <SavedFilters {...saved} />
          {display}
        </>
      }
    >
      <search aria-label={t("issues.filter.label")} className="contents">
        <SearchInput {...search} />
        <AddFilter {...add} />
        {showFaces ? (
          // Keep the same tree so AssigneeFaces never remounts as filter count changes.
          // At @6xl with at most one chip, truncate the chip so faces keep at least 14.25rem.
          // With two or more chips (or narrower than @6xl), chips take a full line below.
          <div
            className={cn(
              "contents",
              inlineChips && "@6xl:flex @6xl:min-w-0 @6xl:flex-1 @6xl:items-start @6xl:gap-2",
            )}
          >
            <AssigneeFaces
              workspaceId={workspaceId}
              items={assigneeItems}
              filters={filters}
              onChange={onChange}
            />
            {hasFilters(filters) && (
              <div
                className={cn(
                  chipLine,
                  inlineChips &&
                    "@6xl:order-none @6xl:w-auto @6xl:min-w-0 @6xl:max-w-[min(calc(100%-14.75rem),21rem)] @6xl:shrink-0 @6xl:flex-nowrap",
                )}
              >
                {chips}
              </div>
            )}
          </div>
        ) : (
          hasFilters(filters) && <div className={toolbarChipsClass}>{chips}</div>
        )}
      </search>
    </Toolbar>
  );
}

/** The epics of a project, in board order. */
export function useEpics(workspaceId: string, project: ProjectDetail | undefined) {
  const query = epicsQuery(project);
  return useIssues(workspaceId, query ?? {}, { enabled: query !== null });
}

/**
 * What can be filtered. Statuses, types, sprints and custom fields belong to one project. With needed
 * it is only about naming what these filters hold, and nothing else is loaded.
 */
function useDimensions(workspaceId: string, projectId: string | undefined, needed?: IssueFilters) {
  const ownUserId = useQuery({ ...accountQuery, enabled: false }).data?.id;
  const needs = (name: FilterName) => !needed || needed[name] !== undefined;
  const detail = useProjectDetail(projectId);
  const project = detail.data;
  const allProjects = useProjects(workspaceId, { archived: needed !== undefined });
  const allMembers = useMembers(workspaceId);
  const allLabels = useLabels(workspaceId);
  const projects = allProjects.data ?? [];
  // Of several projects they are only asked for to name what the filters hold.
  const holding = (name: "sprint_id" | "release_id") => {
    if (projectId) return project && needs(name) ? [project] : [];
    return needed && namesOne(needed[name]) ? projectsOf(projects, needed) : [];
  };
  const allSprints = useQueries({
    queries: holding("sprint_id")
      .filter((item) => item.sprints_enabled)
      .map((item) => sprintsQuery(item.id)),
  });
  const allReleases = useQueries({
    queries: holding("release_id").map((item) => releasesQuery(item.id)),
  });
  const allEpics = useEpics(workspaceId, needs("parent_id") ? project : undefined);
  const members = allMembers.data ?? [];
  const labels = allLabels.data ?? [];
  const sprints = allSprints.flatMap((query) => query.data ?? []);
  const releases = allReleases.flatMap((query) => query.data ?? []);
  const epics = allEpics.data?.items ?? [];

  const groupedMembers = groupUsers(
    members.map(({ user }) => user),
    ownUserId,
  );
  const people: Option[] = [
    { value: "me", label: t("issues.filter.me"), icon: <UserRound aria-hidden="true" /> },
    {
      value: "none",
      label: t("common.userPicker.unassigned"),
      icon: <UserAvatar user={null} size="sm" decorative />,
    },
    ...groupedMembers.people.map((user) => ({
      value: user.id,
      label: personName(user),
      group: t("common.group.people"),
      icon: <UserAvatar user={user} size="sm" decorative />,
    })),
    ...groupedMembers.agents.map((user) => ({
      value: user.id,
      label: personName(user),
      group: t("common.group.agents"),
      icon: <UserAvatar user={user} size="sm" decorative />,
    })),
    ...groupedMembers.programs.map((user) => ({
      value: user.id,
      label: personName(user),
      group: t("common.group.programs"),
      icon: <UserAvatar user={user} size="sm" decorative />,
    })),
  ];

  const standards = project ? checksIssues(project) : !projectId && projects.some(checksIssues);

  const dimensions: Dimension[] = [
    {
      kind: "options",
      name: "project_id",
      label: t("issues.field.project"),
      options: projectId
        ? []
        : projects.map((item) => ({
            value: item.id,
            label: item.name,
            icon: <ProjectIcon project={item} />,
          })),
    },
    {
      kind: "options",
      name: "status_id",
      label: t("issues.field.status"),
      options: project ? statusOptions(project) : needed ? projects.flatMap(statusOptions) : [],
    },
    {
      kind: "options",
      name: "category",
      label: t("issues.field.status"),
      options: categories.map((value) => ({ value, label: t(`common.category.${value}`) })),
    },
    {
      kind: "options",
      name: "priority",
      label: t("issues.field.priority"),
      options: priorityOptions(),
    },
    { kind: "options", name: "assignee_id", label: t("issues.field.assignee"), options: people },
    {
      kind: "options",
      name: "reporter_id",
      label: t("issues.field.reporter"),
      options: people.map((option) =>
        option.value === "none" ? { ...option, label: t("issues.filter.noValue") } : option,
      ),
    },
    {
      kind: "options",
      name: "type_id",
      label: t("issues.field.type"),
      options: project ? typeOptions(project) : needed ? projects.flatMap(typeOptions) : [],
    },
    {
      kind: "options",
      name: "label_id",
      label: t("issues.field.labels"),
      options: labels.map((label) => ({
        value: label.id,
        label: label.name,
        icon: <ColorDot color={label.color} />,
      })),
    },
    {
      kind: "options",
      name: "parent_id",
      label: t("issues.field.epic"),
      options:
        epics.length || needed
          ? [
              { ...none(t("issues.none.epic")), value: "none" },
              ...epics.map((epic) => ({ value: epic.id, label: `${epic.key} ${epic.title}` })),
            ]
          : [],
    },
    {
      kind: "options",
      name: "sprint_id",
      label: t("issues.field.sprint"),
      options:
        sprints.length || needed
          ? [
              { value: "active", label: t("issues.filter.activeSprint") },
              { ...none(t("issues.none.sprint")), value: "none" },
              ...sprints.map((sprint) => ({ value: sprint.id, label: sprint.name })),
            ]
          : [],
    },
    {
      kind: "options",
      name: "release_id",
      label: t("issues.field.releases"),
      options:
        releases.length || needed
          ? [{ ...none(t("issues.none.release")), value: "none" }, ...releaseOptions(releases)]
          : [],
    },
    {
      kind: "range",
      name: "due_from",
      end: "due_to",
      presence: "due_date",
      type: "date",
      label: t("issues.field.due"),
    },
    {
      kind: "range",
      name: "start_from",
      end: "start_to",
      presence: "start_date",
      type: "date",
      label: t("issues.field.start"),
    },
    {
      kind: "range",
      name: "created_from",
      end: "created_to",
      type: "date",
      label: t("issues.field.created"),
    },
    {
      kind: "range",
      name: "finished_from",
      end: "finished_to",
      type: "date",
      label: t("issues.filter.finished"),
    },
    {
      kind: "choice",
      name: "ready",
      label: t("issues.filter.start"),
      choices: [
        { value: "ready", label: t("issues.filter.ready"), filters: { ready: true } },
        { value: "blocked", label: t("issues.filter.blocked"), filters: { blocked: true } },
        { value: "free", label: t("issues.filter.notBlocked"), filters: { blocked: false } },
      ],
    },
    {
      kind: "options",
      name: "agent_state",
      label: t("common.agent"),
      options: [
        ...agentStates.map((state) => ({
          value: state,
          // The filter does not tell a plan from a question.
          label: t(state === "waiting" ? "issues.agent.waitingAny" : `issues.agent.${state}`),
        })),
        { ...none(t("issues.filter.noAgent")), value: "none" },
      ],
    },
    ...(standards
      ? [
          {
            kind: "choice" as const,
            name: "standard" as const,
            label: t("issues.filter.standard"),
            choices: (["incomplete", "complete"] as const).map((standard) => ({
              value: standard,
              label: t(`issues.filter.${standard}`),
              filters: { standard },
            })),
          },
        ]
      : []),
    ...(project?.fields ?? []).map((field) => fieldDimension(field, people)),
  ];
  const used = [
    detail,
    allProjects,
    allMembers,
    allLabels,
    ...allSprints,
    ...allReleases,
    allEpics,
  ];
  return {
    dimensions,
    loading: detail.isLoading,
    project: detail,
    /** Everything has answered, so whatever has no name here is gone or hidden. */
    known: used.every((query) => query.isSuccess || !query.isEnabled),
    waiting: used.some((query) => query.isLoading),
  };
}

/** Values that stand for something in every project. */
const standing = ["none", "me", "active"];

/** Whether a filter holds a thing of its own, and not only what stands for something everywhere. */
const namesOne = (filter: string[] | undefined) =>
  splitNegation(filter).values.some((value) => !standing.includes(value));

/** The projects in which the filters look. */
function projectsOf<P extends { id: string }>(projects: P[], filters: IssueFilters): P[] {
  const { values, negated } = splitNegation(filters.project_id);
  if (!values.length) return projects;
  return projects.filter((project) => values.includes(project.id) !== negated);
}

interface FilterWords {
  /** What the filters ask for, or undefined while that is not known. */
  text: string | undefined;
  /** They name something that is deleted, or that the person cannot see. */
  missing: boolean;
  /** Of the project, which alone can say where the list is. */
  key: string | undefined;
}

/** The filters as a line of text, for a list that stands somewhere else than on its own screen. */
export function useFilterWords(
  workspaceId: string,
  projectId: string | undefined,
  filters: IssueFilters,
): FilterWords {
  const { dimensions, project, known, waiting } = useDimensions(workspaceId, projectId, filters);
  const named = (name: ListName, value: string) =>
    dimensions.some(
      (item) =>
        item.name === name &&
        item.kind === "options" &&
        item.options.some((option) => option.value === value),
    );
  // An epic is known from the list of them. Any other issue is asked for.
  const parentId = splitNegation(filters.parent_id).values.find(
    (value) => !standing.includes(value) && known && !named("parent_id", value),
  );
  const parent = useIssue(workspaceId, parentId);
  const hidden = (error: unknown) =>
    isApiError(error, "not_found") || isApiError(error, "forbidden");

  // The project has its own answer, and so has the parent.
  const checked: ListName[] = [
    ...(projectId ? [] : (["project_id"] as const)),
    "sprint_id",
    "release_id",
    "status_id",
    "type_id",
    "label_id",
  ];
  const names = new Set<string>(["q", "project_id", ...dimensions.flatMap(namesOf)]);
  const unnamed = Object.keys(filters).filter((name) => !names.has(name) && name !== "standard");
  const missing =
    hidden(project.error) ||
    hidden(parent.error) ||
    (known &&
      ((projectId !== undefined && unnamed.length > 0) ||
        checked.some((name) =>
          splitNegation(filters[name]).values.some(
            (value) => !standing.includes(value) && !named(name, value),
          ),
        )));

  const words = dimensions
    .filter((item) => isActive(item, filters) && !(projectId && item.name === "project_id"))
    .map((item) => {
      if (item.kind === "choice") return describe(item, filters);
      const list = item.kind === "options" ? filters[item.name] : undefined;
      const { negated } = splitNegation(list);
      const name = list
        ? t(negated ? "issues.filter.isNot" : "issues.filter.is", { name: item.label })
        : item.label;
      const isParent = item.name === "parent_id" && parent.data;
      return `${name} ${isParent ? `${parent.data?.key} ${parent.data?.title}` : describe(item, filters)}`;
    });
  const place = projectId
    ? project.data?.name
    : filters.project_id
      ? undefined
      : t("planning.search.allProjects");
  return {
    text:
      waiting || parent.isLoading
        ? undefined
        : [place, filters.q && `“${filters.q}”`, ...words].filter(Boolean).join(", "),
    missing,
    key: project.data?.key,
  };
}

/** The control for a custom field follows its type. */
function fieldDimension(field: CustomField, people: Option[]): Dimension {
  const label = field.name;
  const name = `field.${field.id}` as const;
  const presence = `field_empty.${field.id}` as const;
  switch (field.type) {
    case "text":
    case "url":
      return { kind: "text", name, presence, label };
    case "number":
    case "date":
      return {
        kind: "range",
        name: `field_from.${field.id}`,
        end: `field_to.${field.id}`,
        presence,
        type: field.type,
        label,
      };
    case "checkbox":
      return {
        kind: "options",
        name,
        single: true,
        options: [
          { value: "true", label: t("issues.filter.checked") },
          { value: "false", label: t("issues.filter.unchecked") },
        ],
        label,
      };
    case "user":
      return {
        kind: "options",
        name,
        presence,
        options: people.filter((option) => option.value !== "none"),
        label,
      };
    case "select":
    case "multi_select":
      return {
        kind: "options",
        name,
        presence,
        options: field.options.map((option) => ({ value: option, label: option })),
        label,
      };
  }
}

/** Whether a dimension asks for issues with ("any") or without ("none") a value. */
function presenceOf(filters: IssueFilters, name: PresenceName): "none" | "any" | undefined {
  const value = filters[name];
  if (typeof value !== "boolean") return value;
  return value ? "none" : "any";
}

/** Asking for no value and for a certain one would find nothing, so one replaces the other. */
function withPresence(
  filters: IssueFilters,
  dimension: Dimension & { presence: PresenceName },
  next: string | undefined,
): IssueFilters {
  const isField = dimension.presence.startsWith("field_empty.");
  const value = isField && next ? next === "none" : next;
  return changeFilters(filters, { ...cleared(dimension), [dimension.presence]: value });
}

const presenceText = (presence: "none" | "any") =>
  t(presence === "none" ? "issues.filter.noValue" : "issues.filter.anyValue");

/** Text that is typed at once and used after a short pause. */
function useTypedText(value: string, onChange: (value: string | undefined) => void) {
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
  return [text, setText] as const;
}

interface TypedInputProps {
  value: string;
  onChange: (value: string | undefined) => void;
}

function SearchInput({ value, onChange }: TypedInputProps) {
  const [text, setText] = useTypedText(value, onChange);
  return (
    <SearchField
      label={t("issues.filter.search")}
      value={text}
      onChange={setText}
      className={toolbarSearchClass}
    />
  );
}

/** The bar of a screen that has a time in view: first that, then the tools as icons. */
function LeadBar({
  lead,
  search: { value, onChange },
  chips,
  children,
}: {
  lead: ReactNode;
  search: TypedInputProps;
  /** The filters in use, or false without any. */
  chips: ReactNode;
  /** The tools, around the icon that opens the search. */
  children: (searchIcon: ReactNode) => ReactNode;
}) {
  // The field stays open while it holds something. It stands before the tools, or below them where
  // there is little room.
  const [asked, setAsked] = useState(false);
  const [text, setText] = useTypedText(value, onChange);
  const icon = useRef<HTMLButtonElement>(null);
  const open = asked || text !== "";
  const close = () => {
    setText("");
    setAsked(false);
  };
  return (
    <div className={leadBarClass}>
      {lead}
      <search aria-label={t("issues.filter.label")} className="contents">
        {open && (
          <SearchField
            // It was asked for with a click just before.
            autoFocus={asked}
            label={t("issues.filter.search")}
            value={text}
            onChange={setText}
            onBlur={() => setAsked(false)}
            onKeyDown={(event) => {
              if (event.key !== "Escape") return;
              event.stopPropagation();
              close();
              // Where it is wide, the icon comes back only when the field has gone.
              requestAnimationFrame(() => icon.current?.focus());
            }}
            className="@max-5xl:order-last @5xl:ml-auto @max-5xl:w-full @5xl:w-60"
          />
        )}
        <Actions className={cn(leadToolsClass, open && "@5xl:ml-0")}>
          {children(
            <IconButton
              ref={icon}
              size="icon"
              label={t("issues.filter.search")}
              aria-expanded={open}
              className={cn(open && inUse, open && "@5xl:hidden")}
              // The field keeps the focus until the click, which would open it again otherwise.
              onMouseDown={(event) => event.preventDefault()}
              onClick={() => (open ? close() : setAsked(true))}
            >
              <Search aria-hidden="true" />
            </IconButton>,
          )}
        </Actions>
        {chips && <div className={chipLine}>{chips}</div>}
      </search>
    </div>
  );
}

/** A tool that changes what is shown right now, as strong as a chosen view. */
const inUse = "relative bg-foreground/10 dark:bg-foreground/20";

function TypedInput({
  value,
  onChange,
  label,
  type = "text",
}: TypedInputProps & { label: string; type?: "text" | "number" }) {
  const [text, setText] = useTypedText(value, onChange);
  // Closing the menu right after typing keeps what was typed.
  const finish = useEffectEvent(() => {
    if (text.trim() !== value) onChange(text.trim() || undefined);
  });
  useEffect(() => () => finish(), []);
  return (
    <Input
      type={type}
      step="any"
      aria-label={label}
      placeholder={label}
      value={text}
      onChange={(event) => setText(event.target.value)}
    />
  );
}

interface FilterControlProps {
  filters: IssueFilters;
  onChange: (next: IssueFilters) => void;
}

/** The list that had the focus is gone when the values of a filter take its place. */
function focusFirst(panel: HTMLElement | null) {
  panel?.querySelector<HTMLElement>("input, button")?.focus();
}

/** First what to filter by, then the values. */
function AddFilter({
  dimensions,
  filters,
  onChange,
  count = 0,
  quiet = false,
}: FilterControlProps & {
  dimensions: Dimension[];
  /** How many filters are in use. Only the icon alone says it, the button has the chips beside it. */
  count?: number;
  quiet?: boolean;
}) {
  const [open, setOpen] = useState(false);
  const [name, setName] = useState<string>();
  const dimension = dimensions.find((item) => item.name === name);
  const label = t("issues.filter.add");

  return (
    <Popover
      open={open}
      onOpenChange={(next) => {
        setOpen(next);
        setName(undefined);
      }}
    >
      <PopoverTrigger asChild>
        {quiet ? (
          <IconButton
            size="icon"
            label={count > 0 ? t("issues.filter.inUse", { count }) : label}
            className={cn(count > 0 && inUse)}
          >
            <ListFilter aria-hidden="true" />
            {count > 0 && (
              <span className="absolute top-1 right-1 size-2 rounded-full bg-primary ring-2 ring-background" />
            )}
          </IconButton>
        ) : (
          <Button variant="outline">
            <ListFilter aria-hidden="true" />
            {label}
          </Button>
        )}
      </PopoverTrigger>
      <PopoverContent align="start" className="w-60 p-0" aria-label={dimension?.label ?? label}>
        {dimension ? (
          <div key={dimension.name} ref={focusFirst}>
            <FilterPanel
              dimension={dimension}
              filters={filters}
              onChange={onChange}
              onDone={() => setOpen(false)}
            />
          </div>
        ) : (
          <OptionList
            label={label}
            options={dimensions.map((item) => ({ value: item.name, label: item.label }))}
            value={[]}
            onChange={([next]) => setName(next)}
            onDone={() => {}}
          />
        )}
      </PopoverContent>
    </Popover>
  );
}

/** Values that stand for "no value" and "any value" in a list of options. */
const presenceOptions = { none: "kura:none", any: "kura:any" };

/** The values of one dimension. */
function FilterPanel({
  dimension,
  filters,
  onChange,
  onDone,
}: FilterControlProps & { dimension: Dimension; onDone: () => void }) {
  const change = (next: { [name in FilterName]?: unknown }) =>
    onChange(changeFilters(filters, next));

  switch (dimension.kind) {
    case "choice": {
      const { choices } = dimension;
      const chosen = chosenOf(choices, filters);
      return (
        <OptionList
          label={dimension.label}
          options={choices.map(({ value, label }) => ({ value, label }))}
          value={chosen ? [chosen.value] : []}
          onChange={([next]) =>
            change({
              ...cleared(dimension),
              ...choices.find((choice) => choice.value === next)?.filters,
            })
          }
          onDone={onDone}
        />
      );
    }
    case "options": {
      const { name, presence, options, single } = dimension;
      const { values, negated } = splitNegation(filters[name]);
      const chosen = presence && presenceOf(filters, presence);
      const choose = (next: string[]) => {
        const added = next.at(-1);
        if (presence && added === presenceOptions.none) {
          onChange(withPresence(filters, { ...dimension, presence }, "none"));
        } else if (presence && added === presenceOptions.any) {
          onChange(withPresence(filters, { ...dimension, presence }, "any"));
        } else {
          const real = next.filter((value) => !Object.values(presenceOptions).includes(value));
          change({ ...cleared(dimension), [name]: withNegation(real, negated) });
        }
      };
      return (
        <OptionList
          multiple={!single}
          label={dimension.label}
          options={
            presence
              ? [
                  ...options,
                  { value: presenceOptions.none, label: presenceText("none") },
                  { value: presenceOptions.any, label: presenceText("any") },
                ]
              : options
          }
          value={chosen ? [presenceOptions[chosen]] : values}
          onChange={choose}
          onDone={onDone}
        />
      );
    }
    case "range": {
      const { name, end, presence, type } = dimension;
      const set = (edge: RangeStart | RangeEnd, value: string | undefined) =>
        change({ ...(presence && { [presence]: undefined }), [edge]: value });
      const edges = [
        { edge: name, label: t(type === "date" ? "issues.filter.from" : "issues.filter.atLeast") },
        { edge: end, label: t(type === "date" ? "issues.filter.to" : "issues.filter.atMost") },
      ];
      return (
        <div className="grid gap-2 p-3">
          {edges.map(({ edge, label }) =>
            type === "date" ? (
              <DatePicker
                key={edge}
                label={`${dimension.label}: ${label}`}
                placeholder={label}
                value={filters[edge] ?? null}
                onChange={(day) => set(edge, day ?? undefined)}
              />
            ) : (
              <TypedInput
                key={edge}
                type="number"
                label={label}
                value={filters[edge] ?? ""}
                onChange={(number) => set(edge, number)}
              />
            ),
          )}
          {presence && (
            <PresenceToggle
              dimension={{ ...dimension, presence }}
              filters={filters}
              onChange={onChange}
            />
          )}
        </div>
      );
    }
    case "text":
      return (
        <div className="grid gap-2 p-3">
          <TypedInput
            label={t("issues.filter.contains")}
            value={filters[dimension.name]?.[0] ?? ""}
            onChange={(text) => change({ ...cleared(dimension), [dimension.name]: text && [text] })}
          />
          <PresenceToggle dimension={dimension} filters={filters} onChange={onChange} />
        </div>
      );
  }
}

function PresenceToggle({
  dimension,
  filters,
  onChange,
}: FilterControlProps & { dimension: Dimension & { presence: PresenceName } }) {
  return (
    <ToggleGroup
      type="single"
      variant="outline"
      aria-label={dimension.label}
      className="w-full"
      value={presenceOf(filters, dimension.presence) ?? ""}
      onValueChange={(next) => onChange(withPresence(filters, dimension, next || undefined))}
    >
      {(["none", "any"] as const).map((presence) => (
        <ToggleGroupItem key={presence} value={presence} className="flex-1 font-normal">
          {presenceText(presence)}
        </ToggleGroupItem>
      ))}
    </ToggleGroup>
  );
}

/** What a filter asks for, in words. */
function describe(dimension: Dimension, filters: IssueFilters): string {
  if (dimension.kind === "choice") {
    return chosenOf(dimension.choices, filters)?.label ?? t("issues.filter.unknown");
  }
  const presence = dimension.presence && presenceOf(filters, dimension.presence);
  if (presence) return presenceText(presence);
  if (dimension.kind === "text") return `“${filters[dimension.name]?.join(", ") ?? ""}”`;
  if (dimension.kind === "options") {
    const names = splitNegation(filters[dimension.name]).values.map(
      (item) =>
        dimension.options.find((option) => option.value === item)?.label ??
        t("issues.filter.unknown"),
    );
    return names.length > 2 ? `${names[0]} +${names.length - 1}` : names.join(", ");
  }
  const show = (value: string) =>
    dimension.type === "date" ? formatDay(value) : formatNumber(Number(value));
  const from = filters[dimension.name];
  const to = filters[dimension.end];
  if (from && to) return from === to ? show(from) : `${show(from)} – ${show(to)}`;
  const value = show(from ?? to ?? "");
  if (dimension.type === "number") return t(`issues.filter.${from ? "min" : "max"}`, { value });
  return t(`issues.filter.${from ? "since" : "until"}`, { value });
}

function FilterChip({
  dimension,
  filters,
  onChange,
}: FilterControlProps & { dimension: Dimension }) {
  const [open, setOpen] = useState(false);
  const { label } = dimension;
  const text = describe(dimension, filters);
  const list = dimension.kind === "options" ? filters[dimension.name] : undefined;
  const { values, negated } = splitNegation(list);

  return (
    <Chip label={label} onRemove={() => onChange(changeFilters(filters, cleared(dimension)))}>
      {list ? (
        <Button
          variant="ghost"
          className="rounded-r-none px-2 font-normal text-muted-foreground"
          title={t("issues.filter.toggle")}
          onClick={() =>
            onChange(changeFilters(filters, { [dimension.name]: withNegation(values, !negated) }))
          }
        >
          {t(negated ? "issues.filter.isNot" : "issues.filter.is", { name: label })}
        </Button>
      ) : (
        <span className="shrink-0 truncate pl-2 text-muted-foreground">{label}</span>
      )}
      <Popover open={open} onOpenChange={setOpen}>
        <PopoverTrigger asChild>
          <Button
            variant="ghost"
            className="min-w-0 max-w-48 shrink overflow-hidden rounded-none px-1.5 font-normal"
            aria-label={`${label}: ${text}`}
            title={`${label}: ${text}`}
          >
            <span className="truncate tabular-nums">{text}</span>
          </Button>
        </PopoverTrigger>
        <PopoverContent align="start" className="w-60 p-0" aria-label={label}>
          <FilterPanel
            dimension={dimension}
            filters={filters}
            onChange={onChange}
            onDone={() => setOpen(false)}
          />
        </PopoverContent>
      </Popover>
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
    <span className="inline-flex h-8 min-w-0 max-w-full items-center rounded-lg border">
      {children}
      <Button
        variant="ghost"
        size="icon-sm"
        className="shrink-0 rounded-l-none"
        aria-label={t("issues.filter.remove", { name: label })}
        onClick={onRemove}
      >
        <X aria-hidden="true" />
      </Button>
    </span>
  );
}
