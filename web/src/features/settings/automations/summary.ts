import type {
  Automation,
  AutomationAction,
  AutomationTrigger,
  CustomField,
  IssueLinkKind,
  IssueType,
  Label,
  Person,
  Priority,
  Release,
  Sprint,
  Status,
  StatusCategory,
} from "@/api/types";
import { repeatText } from "@/features/issues/detail/repeat";
import { t } from "@/i18n";
import { personName } from "@/lib/person";

export interface AutomationLookup {
  statuses?: Pick<Status, "id" | "name">[];
  types?: Pick<IssueType, "id" | "name">[];
  labels?: Pick<Label, "id" | "name">[];
  sprints?: Pick<Sprint, "id" | "name">[];
  releases?: Pick<Release, "id" | "name">[];
  fields?: Pick<CustomField, "id" | "name">[];
  users?: Pick<Person, "id" | "name" | "kind" | "owner_name">[];
}

const knownPriorities = new Set<string>(["none", "low", "medium", "high", "urgent"]);
const knownCategories = new Set<string>(["backlog", "todo", "in_progress", "done"]);
const knownFields = new Set<string>([
  "title",
  "description",
  "type_id",
  "status_id",
  "priority",
  "assignee_id",
  "parent_id",
  "sprint_id",
  "estimate",
  "start_date",
  "due_date",
  "label_ids",
  "release_ids",
  "links",
]);
const linkKinds = new Set<string>([
  "blocks",
  "blocked_by",
  "relates",
  "duplicates",
  "duplicated_by",
]);

function byName(items: { id: string; name: string }[] | undefined, value: string): string {
  return items?.find((item) => item.id === value)?.name ?? value;
}

function userText(users: AutomationLookup["users"], value: string): string {
  if (value === "me") return t("settings.automations.condition.me");
  if (value === "none") return t("settings.automations.condition.none");
  const found = users?.find((u) => u.id === value);
  return found ? personName(found) : value;
}

function fieldLabel(field: string, lookup: AutomationLookup): string {
  if (field.startsWith("field:")) {
    return byName(lookup.fields, field.slice(6));
  }
  if (knownFields.has(field)) {
    return t(`settings.automations.field.${field}` as "settings.automations.field.status_id");
  }
  if (field === "label_id") return t("settings.automations.condition.label_id");
  if (field === "category") return t("settings.automations.condition.category");
  return field;
}

function valueLabel(field: string, raw: string, lookup: AutomationLookup): string {
  if (raw === "none") return t("settings.automations.condition.none");
  switch (field) {
    case "status_id":
      return byName(lookup.statuses, raw);
    case "type_id":
      return byName(lookup.types, raw);
    case "label_id":
    case "label_ids":
    case "add_label_ids":
    case "remove_label_ids":
      return byName(lookup.labels, raw);
    case "sprint_id":
      return byName(lookup.sprints, raw);
    case "release_ids":
      return byName(lookup.releases, raw);
    case "assignee_id":
      return userText(lookup.users, raw);
    case "priority":
      return knownPriorities.has(raw) ? t(`common.priority.${raw as Priority}`) : raw;
    case "category":
      return knownCategories.has(raw) ? t(`common.category.${raw as StatusCategory}`) : raw;
    default:
      return raw;
  }
}

function joinOr(items: string[], field: string, lookup: AutomationLookup): string {
  return items
    .map((item) => valueLabel(field, item, lookup))
    .join(t("settings.automations.summary.or"));
}

function triggerText(trigger: AutomationTrigger, lookup: AutomationLookup): string {
  const bySuffix =
    trigger.by === "people"
      ? t("settings.automations.summary.by.people")
      : trigger.by === "agents"
        ? t("settings.automations.summary.by.agents")
        : "";

  if (trigger.on === "schedule") {
    const every = repeatText(trigger.every || "1d") ?? trigger.every ?? "";
    return t("settings.automations.summary.scheduleAt", { every, time: trigger.time || "09:00" });
  }

  if (trigger.on === "issue.changed" && trigger.field) {
    const field = fieldLabel(trigger.field, lookup);
    const hasFrom = Boolean(trigger.from && trigger.from.length > 0);
    const hasTo = Boolean(trigger.to && trigger.to.length > 0);
    const isList = trigger.field === "label_ids" || trigger.field === "release_ids";

    let phrase: string;
    if (isList) {
      if (hasFrom && hasTo) {
        phrase = t("settings.automations.summary.listChanged", {
          field,
          from: joinOr(trigger.from ?? [], trigger.field, lookup),
          to: joinOr(trigger.to ?? [], trigger.field, lookup),
        });
      } else if (hasTo) {
        phrase = t("settings.automations.summary.listAdded", {
          field,
          to: joinOr(trigger.to ?? [], trigger.field, lookup),
        });
      } else if (hasFrom) {
        phrase = t("settings.automations.summary.listRemoved", {
          field,
          from: joinOr(trigger.from ?? [], trigger.field, lookup),
        });
      } else {
        phrase = t("settings.automations.summary.fieldChanges", { field });
      }
    } else if (hasFrom && hasTo) {
      phrase = t("settings.automations.summary.fieldChangesFromTo", {
        field,
        from: joinOr(trigger.from ?? [], trigger.field, lookup),
        to: joinOr(trigger.to ?? [], trigger.field, lookup),
      });
    } else if (hasTo) {
      phrase = t("settings.automations.summary.fieldBecomes", {
        field,
        to: joinOr(trigger.to ?? [], trigger.field, lookup),
      });
    } else if (hasFrom) {
      phrase = t("settings.automations.summary.fieldChangesFrom", {
        field,
        from: joinOr(trigger.from ?? [], trigger.field, lookup),
      });
    } else {
      phrase = t("settings.automations.summary.fieldChanges", { field });
    }
    return phrase + bySuffix;
  }

  return (
    t(
      `settings.automations.summary.on.${trigger.on}` as "settings.automations.summary.on.issue.created",
    ) + bySuffix
  );
}

function conditionText(condition: Record<string, string>, lookup: AutomationLookup): string {
  const parts: string[] = [];
  for (const [key, raw] of Object.entries(condition)) {
    if (!raw) continue;
    const negated = raw.startsWith("!");
    const body = negated ? raw.slice(1) : raw;
    const items = body.split(/(?<!\\),/).map((item) => item.replaceAll("\\,", ","));
    const value = items
      .map((item) => valueLabel(key, item, lookup))
      .join(t("settings.automations.summary.or"));
    const field = fieldLabel(key, lookup);
    parts.push(
      t(
        negated ? "settings.automations.summary.condIsNot" : "settings.automations.summary.condIs",
        {
          field,
          value,
        },
      ),
    );
  }
  return parts.join(t("settings.automations.summary.and"));
}

function recipientLabel(value: string, lookup: AutomationLookup): string {
  if (value === "assignee") return t("settings.automations.notify.assignee");
  if (value === "reporter") return t("settings.automations.notify.reporter");
  if (value === "managers") return t("settings.automations.notify.managers");
  return userText(lookup.users, value);
}

function actionText(action: AutomationAction, lookup: AutomationLookup): string {
  switch (action.do) {
    case "set": {
      const fields: string[] = [];
      if (action.status_id) {
        fields.push(
          t("settings.automations.summary.set.status_id", {
            value: valueLabel("status_id", action.status_id, lookup),
          }),
        );
      }
      if (action.type_id) {
        fields.push(
          t("settings.automations.summary.set.type_id", {
            value: valueLabel("type_id", action.type_id, lookup),
          }),
        );
      }
      if (action.priority) {
        fields.push(
          t("settings.automations.summary.set.priority", {
            value: valueLabel("priority", action.priority, lookup),
          }),
        );
      }
      if (action.assignee_id) {
        fields.push(
          t("settings.automations.summary.set.assignee_id", {
            value: valueLabel("assignee_id", action.assignee_id, lookup),
          }),
        );
      }
      if (action.sprint_id) {
        fields.push(
          t("settings.automations.summary.set.sprint_id", {
            value: valueLabel("sprint_id", action.sprint_id, lookup),
          }),
        );
      }
      if (action.add_label_ids && action.add_label_ids.length > 0) {
        fields.push(
          t("settings.automations.summary.set.add_label_ids", {
            value: action.add_label_ids.map((id) => valueLabel("label_id", id, lookup)).join(", "),
          }),
        );
      }
      if (action.remove_label_ids && action.remove_label_ids.length > 0) {
        fields.push(
          t("settings.automations.summary.set.remove_label_ids", {
            value: action.remove_label_ids
              .map((id) => valueLabel("label_id", id, lookup))
              .join(", "),
          }),
        );
      }
      if (action.due_in_days !== undefined) {
        fields.push(
          t("settings.automations.summary.set.due_in_days", { count: action.due_in_days }),
        );
      }
      if (fields.length === 0) return t("settings.automations.action.set");
      return t("settings.automations.summary.action.set", { fields: fields.join(", ") });
    }
    case "comment":
      return t("settings.automations.summary.action.comment");
    case "create_issue":
      return t(
        action.child
          ? "settings.automations.summary.action.create_child"
          : "settings.automations.summary.action.create_issue",
        { title: action.title || "…" },
      );
    case "link": {
      const kind = linkKinds.has(action.kind)
        ? t(`issues.links.${action.kind as IssueLinkKind}`)
        : action.kind;
      return t("settings.automations.summary.action.link", { kind, issue: action.issue_id || "…" });
    }
    case "notify": {
      const to = action.to.map((item) => recipientLabel(item, lookup)).join(", ") || "…";
      return t("settings.automations.summary.action.notify", { to });
    }
    case "start_agent": {
      const agent =
        action.agent_id === "assignee"
          ? t("settings.automations.agent.assignee")
          : userText(lookup.users, action.agent_id);
      return t("settings.automations.summary.action.start_agent", { agent });
    }
  }
}

/** Formats a stored trigger/condition value using human names from lookup when known. */
export function summarizeValue(field: string, raw: string, lookup: AutomationLookup): string {
  return valueLabel(field, raw, lookup);
}

/** Turns a trigger into a short readable phrase. */
export function summarizeTrigger(
  trigger: AutomationTrigger,
  lookup: AutomationLookup = {},
): string {
  const text = triggerText(trigger, lookup);
  return text.charAt(0).toUpperCase() + text.slice(1);
}

/** Turns one automation action into a short readable phrase. */
export function summarizeAction(action: AutomationAction, lookup: AutomationLookup = {}): string {
  const text = actionText(action, lookup);
  return text.charAt(0).toUpperCase() + text.slice(1);
}

/** Turns an automation rule into one short readable sentence. */
export function summarizeAutomation(
  rule: Pick<Automation, "trigger" | "condition" | "actions">,
  lookup: AutomationLookup = {},
): string {
  const text = sentence(rule, lookup);
  // Without the language: "issue" would begin with a dotted capital in Turkish.
  return text.charAt(0).toUpperCase() + text.slice(1);
}

function sentence(
  rule: Pick<Automation, "trigger" | "condition" | "actions">,
  lookup: AutomationLookup,
): string {
  const when = triggerText(rule.trigger, lookup);
  const condition = conditionText(rule.condition ?? {}, lookup);
  const actions = rule.actions.map((action) => actionText(action, lookup)).join(", ") || "—";
  if (rule.trigger.on === "schedule") {
    return condition
      ? t("settings.automations.summary.clockIf", { when, condition, actions })
      : t("settings.automations.summary.clock", { when, actions });
  }
  return condition
    ? t("settings.automations.summary.sentenceIf", { when, condition, actions })
    : t("settings.automations.summary.sentence", { when, actions });
}
