import { useCallback, useMemo } from "react";
import { checksIssues } from "@/api/standards";
import type { ProjectDetail } from "@/api/types";
import {
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
} from "@/components/ui/dropdown-menu";
import { t } from "@/i18n";
import { persisted } from "@/lib/persisted";
import { DisplaySwitch } from "./display-menu";

const names = [
  "type",
  "key",
  "status",
  "priority",
  "assignee",
  "labels",
  "due",
  "standard",
  "children",
  "checklist",
  "pull_request",
  "start",
  "estimate",
  "sprint",
  "parent",
  "reporter",
  "comments",
  "created",
  "updated",
] as const;
type BuiltIn = (typeof names)[number];
/** What a card or row can show next to the title. Custom fields go by their ID. */
export type FieldName = BuiltIn | `field:${string}`;

/** Stays the same object until the choice changes, so memoized cards and rows stay put. */
export type ShownFields = ReadonlySet<FieldName>;

const hiddenAtFirst: ReadonlySet<FieldName> = new Set([
  "start",
  "estimate",
  "sprint",
  "parent",
  "reporter",
  "comments",
  "created",
  "updated",
]);
const shownAtFirst = (name: FieldName) => !hiddenAtFirst.has(name) && !name.startsWith("field:");

type Choices = Record<string, boolean>;

/** What was switched on or off, by view. */
const stored = persisted<Record<string, Choices>>("fields", {});

function fieldLabel(name: BuiltIn): string {
  switch (name) {
    case "key":
      return t("issues.field.key");
    case "children":
      return t("issues.children.title");
    case "checklist":
      return t("issues.field.checklist");
    case "pull_request":
      return t("extras.pr.label");
    case "comments":
      return t("issues.comments.title");
    case "created":
      return t("issues.field.created");
    case "updated":
      return t("issues.field.updated");
    case "standard":
      return t("issues.mark.incomplete");
    default:
      return t(`issues.field.${name}`);
  }
}

interface FieldChoice {
  shown: ShownFields;
  options: { name: FieldName; label: string }[];
  /** Whether something differs from what a view starts with. */
  changed: boolean;
  toggle: (name: FieldName, on: boolean) => void;
  reset: () => void;
}

/**
 * What cards and rows show, chosen for each project and view and remembered in this browser.
 * On screens with several projects, place is the ID of the workspace and project is left out.
 * withStandards says whether any of them checks issues.
 */
export function useShownFields(
  view: "board" | "list" | "backlog" | "my-issues" | "all-issues",
  place: string,
  project?: ProjectDetail,
  withStandards = project !== undefined && checksIssues(project),
): FieldChoice {
  const id = `${place}/${view}`;
  const choices = stored.use()[id];
  const fields = project?.fields;
  const withSprints = project?.sprints_enabled ?? false;

  const available = useMemo(() => {
    const missing = new Set<BuiltIn>();
    // The columns of the board already are the statuses.
    if (view === "board") missing.add("status");
    if (!withSprints) missing.add("sprint");
    if (!withStandards) missing.add("standard");
    if (!fields) missing.add("parent");
    return [
      ...names.filter((name) => !missing.has(name)),
      ...(fields ?? []).map((field) => `field:${field.id}` as const),
    ];
  }, [view, fields, withSprints, withStandards]);

  const shown = useMemo(
    () => new Set(available.filter((name) => choices?.[name] ?? shownAtFirst(name))),
    [available, choices],
  );

  const toggle = useCallback(
    (name: FieldName, on: boolean) => {
      const { [id]: before, ...others } = stored.get();
      const { [name]: _, ...rest } = before ?? {};
      stored.set({ ...others, [id]: on === shownAtFirst(name) ? rest : { ...rest, [name]: on } });
    },
    [id],
  );
  const reset = useCallback(() => {
    const { [id]: _, ...others } = stored.get();
    stored.set(others);
  }, [id]);

  const labelOf = (name: FieldName) => {
    const builtIn = names.find((item) => item === name);
    if (builtIn) return fieldLabel(builtIn);
    return fields?.find((field) => name === `field:${field.id}`)?.name ?? "";
  };
  return {
    shown,
    options: available.map((name) => ({ name, label: labelOf(name) })),
    changed: available.some((name) => shown.has(name) !== shownAtFirst(name)),
    toggle,
    reset,
  };
}

/** For the display menu. */
export function FieldsMenu({ label, choice }: { label: string; choice: FieldChoice }) {
  const { shown, options, changed, toggle, reset } = choice;
  return (
    <DropdownMenuSub>
      <DropdownMenuSubTrigger>{label}</DropdownMenuSubTrigger>
      <DropdownMenuSubContent className="max-h-(--radix-dropdown-menu-content-available-height) w-56 overflow-y-auto">
        {options.map(({ name, label: text }) => (
          <DisplaySwitch
            key={name}
            label={text}
            checked={shown.has(name)}
            onChange={(on) => toggle(name, on)}
          />
        ))}
        {changed && (
          <>
            <DropdownMenuSeparator />
            <DropdownMenuItem
              onSelect={(event) => {
                event.preventDefault();
                reset();
              }}
            >
              {t("issues.display.reset")}
            </DropdownMenuItem>
          </>
        )}
      </DropdownMenuSubContent>
    </DropdownMenuSub>
  );
}
