import { CircleSlash, Package, PackageCheck } from "lucide-react";
import { type ReactElement, useState } from "react";
import { useIssues } from "@/api/issues";
import { useCreateLabel, useLabels } from "@/api/labels";
import { useWorkspaceAccess } from "@/api/members";
import { useReleases, useSaveRelease, useSprints } from "@/api/planning";
import type { Issue, IssueQuery, Priority, ProjectDetail, Release } from "@/api/types";
import { ErrorState } from "@/components/error-state";
import { IssueTypeIcon, PriorityIcon, StatusIcon } from "@/components/issue-icons";
import { ColorDot } from "@/components/label-badge";
import { ListSkeleton } from "@/components/skeletons";
import {
  Command,
  CommandEmpty,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
} from "@/components/ui/command";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { sortReleases } from "@/features/planning/release-data";
import { useWorkspace } from "@/features/shell";
import { useActiveItem } from "@/hooks/use-active-item";
import { useDebounced } from "@/hooks/use-debounced";
import { type PopupProps, usePopup } from "@/hooks/use-popup";
import { t } from "@/i18n";
import { colors } from "@/lib/colors";
import { priorities } from "./filters";
import { canChangeStatus } from "./lookup";
import { type Option, OptionPicker } from "./picker";
import { openSprints } from "./views";

export const none = (label: string): Option => ({
  value: "",
  label,
  icon: <CircleSlash aria-hidden="true" className="text-muted-foreground" />,
});

export const statusOptions = (project: Pick<ProjectDetail, "statuses">): Option[] =>
  project.statuses.map((status) => ({
    value: status.id,
    label: status.name,
    icon: <StatusIcon status={status} decorative />,
  }));

export const typeOptions = (project: Pick<ProjectDetail, "types">): Option[] =>
  project.types.map((type) => ({
    value: type.id,
    label: type.name,
    icon: <IssueTypeIcon type={type} decorative />,
  }));

export const priorityOptions = (): Option[] =>
  priorities.map((priority) => ({
    value: priority,
    label: t(`common.priority.${priority}`),
    icon: <PriorityIcon priority={priority} decorative />,
  }));

interface StatusPickerProps {
  project: ProjectDetail;
  value: string;
  /** Offers every status. For new issues, which no transition rule applies to. */
  free?: boolean;
  onChange: (statusId: string) => void;
  trigger: ReactElement;
}

/** Offers only the statuses that the transition rules allow from here. */
export function StatusPicker({ project, value, free, onChange, trigger }: StatusPickerProps) {
  const options = statusOptions(project).filter(
    (option) => free || canChangeStatus(project, value, option.value),
  );
  return (
    <OptionPicker
      label={t("issues.field.status")}
      options={options}
      value={[value]}
      onChange={([next]) => next && next !== value && onChange(next)}
      trigger={trigger}
    />
  );
}

export function PriorityPicker(props: {
  value: Priority;
  onChange: (priority: Priority) => void;
  trigger: ReactElement;
}) {
  return (
    <OptionPicker
      label={t("issues.field.priority")}
      options={priorityOptions()}
      value={[props.value]}
      onChange={([next]) => {
        const priority = priorities.find((item) => item === next);
        if (priority && priority !== props.value) props.onChange(priority);
      }}
      trigger={props.trigger}
    />
  );
}

export function TypePicker(props: {
  project: ProjectDetail;
  value: string;
  onChange: (typeId: string) => void;
  trigger: ReactElement;
}) {
  return (
    <OptionPicker
      label={t("issues.field.type")}
      options={typeOptions(props.project)}
      value={[props.value]}
      onChange={([next]) => next && next !== props.value && props.onChange(next)}
      trigger={props.trigger}
    />
  );
}

interface LabelPickerProps extends PopupProps {
  value: string[];
  onChange: (labelIds: string[]) => void;
  trigger: ReactElement;
}

/** A missing label can be created on the spot. */
export function LabelPicker({ value, onChange, ...popup }: LabelPickerProps) {
  const workspace = useWorkspace();
  const access = useWorkspaceAccess(workspace);
  const labels = useLabels(workspace.id).data ?? [];
  const create = useCreateLabel(workspace.id);
  const add = (name: string) => {
    const color = colors[labels.length % colors.length] ?? "gray";
    create.mutate({ name, color }, { onSuccess: (label) => onChange([...value, label.id]) });
  };
  return (
    <OptionPicker
      multiple
      label={t("issues.field.labels")}
      options={labels.map((label) => ({
        value: label.id,
        label: label.name,
        icon: <ColorDot color={label.color} />,
      }))}
      value={value}
      onChange={onChange}
      onCreate={access.writeShared ? add : undefined}
      {...popup}
    />
  );
}

interface SprintPickerProps extends PopupProps {
  projectId: string;
  /** Undefined when several issues differ. */
  value: string | null | undefined;
  /** "" means no sprint. */
  onChange: (sprintId: string) => void;
  trigger: ReactElement;
}

export function SprintPicker({ projectId, value, onChange, ...popup }: SprintPickerProps) {
  const sprints = useSprints(projectId);
  const current = value === null ? "" : value;
  const options = openSprints(sprints.data).map((sprint) => ({
    value: sprint.id,
    label: sprint.name,
  }));
  return (
    <OptionPicker
      label={t("issues.field.sprint")}
      options={[none(t("issues.none.sprint")), ...options]}
      value={current === undefined ? [] : [current]}
      onChange={([next = ""]) => next !== current && onChange(next)}
      {...popup}
    />
  );
}

/** Planned releases first. The icon says whether a version is out. */
export const releaseOptions = (releases: Release[] | undefined): Option[] =>
  sortReleases(releases ?? []).map((release) => {
    const Icon = release.state === "planned" ? Package : PackageCheck;
    return {
      value: release.id,
      label: release.name,
      icon: (
        <Icon
          role="img"
          aria-label={t(`planning.release.${release.state}`)}
          className="text-muted-foreground"
        />
      ),
    };
  });

/** A release that is missing can be created on the spot. */
export function ReleasePicker(props: {
  projectId: string;
  value: string[];
  onChange: (releaseIds: string[]) => void;
  trigger: ReactElement;
}) {
  const workspace = useWorkspace();
  const releases = useReleases(props.projectId).data;
  const save = useSaveRelease(workspace.id, props.projectId);
  const offered = releases?.filter(
    (release) => release.state !== "archived" || props.value.includes(release.id),
  );
  return (
    <OptionPicker
      multiple
      label={t("issues.field.releases")}
      options={releaseOptions(offered)}
      value={props.value}
      onChange={props.onChange}
      onCreate={(name) =>
        save.mutate(
          { input: { name } },
          { onSuccess: (release) => props.onChange([...props.value, release.id]) },
        )
      }
      emptyText={releases?.length === 0 ? t("issues.picker.firstRelease") : undefined}
      trigger={props.trigger}
    />
  );
}

/** What is known of every issue that can be chosen. */
export type IssueChoice = Pick<Issue, "id" | "key" | "title">;

interface IssuePickerProps extends PopupProps {
  label: string;
  /** Stands in the empty field instead of the usual text. */
  placeholder?: string;
  /** Likely ones, above the others until something is typed. Undefined items are on their way. */
  first?: { label: string; rest: string; items: IssueChoice[] | undefined };
  /** Limits the choice, for example to one project. */
  query?: IssueQuery;
  /** IDs that cannot be chosen, such as the issue itself. */
  exclude?: string[];
  /** Offers "none" with this text, which answers null. */
  noneLabel?: string;
  onSelect: (issue: IssueChoice | null) => void;
  trigger: ReactElement;
  /** The side of the trigger that the list is in line with. */
  align?: "start" | "end";
}

/** Finds an issue by key or words. Shows the latest ones before anything is typed. */
export function IssuePicker({
  trigger,
  align = "start",
  defaultOpen,
  onOpenChange,
  ...content
}: IssuePickerProps) {
  const { open, setOpen, instant } = usePopup({ defaultOpen, onOpenChange });
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>{trigger}</PopoverTrigger>
      <PopoverContent
        align={align}
        instant={instant}
        className="w-96 max-w-[calc(100vw-2rem)] p-0"
        aria-label={content.label}
      >
        <IssueSearch {...content} onDone={() => setOpen(false)} />
      </PopoverContent>
    </Popover>
  );
}

function IssueSearch({
  label,
  query = {},
  exclude = [],
  noneLabel,
  placeholder = t("issues.picker.searchIssues"),
  first,
  onSelect,
  onDone,
}: Omit<IssuePickerProps, "trigger" | keyof PopupProps> & { onDone: () => void }) {
  const workspace = useWorkspace();
  const [text, setText] = useState("");
  const q = useDebounced(text.trim());
  const issues = useIssues(workspace.id, {
    ...query,
    q: q || undefined,
    sort: "updated",
    limit: 20 + exclude.length,
  });
  const likely = (!q && first?.items) || [];
  const found =
    issues.data?.items.filter(
      (issue) => !exclude.includes(issue.id) && !likely.some(({ id }) => id === issue.id),
    ) ?? [];
  // All at once, so that nothing moves under the pointer.
  const waits = issues.isPending || (!q && first !== undefined && first.items === undefined);

  const withNone = noneLabel !== undefined && !q;
  const active = useActiveItem([
    ...(withNone ? ["none"] : []),
    ...(waits ? [] : [...likely, ...found].map((issue) => issue.id)),
  ]);

  const choose = (issue: IssueChoice | null) => {
    onSelect(issue);
    onDone();
  };

  const item = (issue: IssueChoice) => (
    <CommandItem key={issue.id} value={issue.id} onSelect={() => choose(issue)}>
      <span className="shrink-0 text-muted-foreground text-xs tabular-nums">{issue.key}</span>
      <span className="truncate">{issue.title}</span>
    </CommandItem>
  );

  return (
    <Command {...active} shouldFilter={false} loop>
      <CommandInput
        value={text}
        onValueChange={setText}
        placeholder={placeholder}
        aria-label={label}
      />
      <CommandList>
        {waits && <ListSkeleton rows={4} />}
        {issues.isError && (
          <ErrorState error={issues.error} onRetry={() => void issues.refetch()} className="py-4" />
        )}
        {!waits && likely.length > 0 && (
          <CommandGroup heading={first?.label}>{likely.map(item)}</CommandGroup>
        )}
        {issues.data && !waits && <CommandEmpty>{t("common.noResults")}</CommandEmpty>}
        <CommandGroup heading={likely.length > 0 && found.length > 0 ? first?.rest : undefined}>
          {withNone && (
            <CommandItem value="none" onSelect={() => choose(null)}>
              <CircleSlash aria-hidden="true" className="text-muted-foreground" />
              {noneLabel}
            </CommandItem>
          )}
          {!waits && found.map(item)}
        </CommandGroup>
      </CommandList>
    </Command>
  );
}
