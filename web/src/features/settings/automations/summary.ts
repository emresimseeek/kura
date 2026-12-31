import type {
  AgentState,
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
  fields?: (Pick<CustomField, "id" | "name"> & { type?: CustomField["type"] })[];
  users?: Pick<Person, "id" | "name" | "kind" | "owner_name">[];
  issues?: { id: string; key: string }[];
}

const knownPriorities = new Set<string>(["none", "low", "medium", "high", "urgent"]);
const knownCategories = new Set<string>(["backlog", "todo", "in_progress", "done"]);
const knownAgentStates = new Set<string>([
  "needs_approval",
  "queued",
  "working",
  "not_started",
  "quiet",
  "waiting",
  "stopped",
]);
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
const datePattern = /^\d{4}-\d{2}-\d{2}$/;

function byName(items: { id: string; name: string }[] | undefined, value: string): string {
  return (
    items?.find((item) => item.id === value)?.name ?? t("settings.automations.summary.unknown")
  );
}

function customField(id: string, lookup: AutomationLookup) {
  return lookup.fields?.find((item) => item.id === id);
}

function customFieldLabel(id: string, lookup: AutomationLookup): string {
  return customField(id, lookup)?.name ?? t("settings.automations.summary.customField");
}

function userText(users: AutomationLookup["users"], value: string, field: string): string {
  if (value === "me") return t("settings.automations.condition.me");
  if (value === "none") {
    return t(
      field === "assignee_id"
        ? "settings.automations.condition.unassigned"
        : "settings.automations.condition.none",
    );
  }
  const found = users?.find((u) => u.id === value);
  return found ? personName(found) : t("common.unknownUser");
}

function fieldLabel(field: string, lookup: AutomationLookup): string {
  if (field.startsWith("field:") || field.startsWith("field.")) {
    return customFieldLabel(field.slice(6), lookup);
  }
  if (knownFields.has(field)) {
    return t(`settings.automations.field.${field}` as "settings.automations.field.status_id");
  }
  switch (field) {
    case "label_id":
      return t("settings.automations.condition.label_id");
    case "category":
      return t("settings.automations.condition.category");
    case "q":
      return t("settings.automations.condition.q");
    case "release_id":
      return t("settings.automations.condition.release_id");
    case "reporter_id":
      return t("issues.field.reporter");
    case "agent_state":
      return t("settings.automations.condition.agent_state");
    default:
      return field;
  }
}

function valueLabel(field: string, raw: string, lookup: AutomationLookup): string {
  const isCustomCondition = field.startsWith("field.");
  const isCustomTrigger = field.startsWith("field:");
  if (isCustomCondition || isCustomTrigger) {
    if (isCustomTrigger && raw === "none") {
      return t("settings.automations.condition.none");
    }
    const meta = customField(field.slice(6), lookup);
    if (meta?.type === "checkbox") {
      if (raw === "true") return t("issues.filter.checked");
      if (raw === "false") return t("issues.filter.unchecked");
    }
    if (meta?.type === "user") {
      if (isCustomCondition && raw === "none") return raw;
      return userText(lookup.users, raw, field);
    }
    return raw;
  }
  if (raw === "none") {
    if (field === "agent_state") return t("issues.filter.noAgent");
    return t(
      field === "assignee_id"
        ? "settings.automations.condition.unassigned"
        : "settings.automations.condition.none",
    );
  }
  switch (field) {
    case "parent_id":
      return (
        lookup.issues?.find((item) => item.id === raw)?.key ??
        t("settings.automations.summary.unknown")
      );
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
      return raw === "active" ? t("issues.filter.activeSprint") : byName(lookup.sprints, raw);
    case "release_id":
    case "release_ids":
      return byName(lookup.releases, raw);
    case "assignee_id":
    case "reporter_id":
      return userText(lookup.users, raw, field);
    case "priority":
      return knownPriorities.has(raw) ? t(`common.priority.${raw as Priority}`) : raw;
    case "category":
      return knownCategories.has(raw) ? t(`common.category.${raw as StatusCategory}`) : raw;
    case "standard":
      if (raw === "incomplete") return t("issues.filter.incomplete");
      if (raw === "complete") return t("issues.filter.complete");
      return raw;
    case "agent_state":
      return knownAgentStates.has(raw)
        ? t(`issues.agent.${raw as AgentState}` as "issues.agent.working")
        : raw;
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

  if (trigger.on === "pull.opened" && trigger.author?.trim()) {
    return t("settings.automations.summary.on.pull.openedBy", { author: trigger.author.trim() });
  }

  return (
    t(
      `settings.automations.summary.on.${trigger.on}` as "settings.automations.summary.on.issue.created",
    ) + bySuffix
  );
}

function humanizePlaceholders(text: string): string {
  return text
    .replaceAll("{{date}}", t("settings.automations.summary.today"))
    .replaceAll("{{key}}", t("settings.automations.summary.issueKey"))
    .replaceAll("{{title}}", t("settings.automations.summary.issueTitle"));
}

function conditionPart(key: string, raw: string, lookup: AutomationLookup): string | null {
  if (key === "q") {
    return t("settings.automations.summary.condIs", {
      field: t("settings.automations.condition.q"),
      value: raw,
    });
  }
  if (key === "ready") {
    return raw === "true" ? t("issues.filter.ready") : null;
  }
  const negated = raw.startsWith("!");
  const body = negated ? raw.slice(1) : raw;

  if (key === "blocked") {
    const yes = negated ? body === "false" : body === "true";
    return t(yes ? "issues.filter.blocked" : "issues.filter.notBlocked");
  }
  if (key === "due_date" && (body === "none" || body === "any")) {
    const empty = negated ? body === "any" : body === "none";
    return t(
      empty ? "settings.automations.summary.noDueDate" : "settings.automations.summary.hasDueDate",
    );
  }
  if (key === "start_date" && (body === "none" || body === "any")) {
    const empty = negated ? body === "any" : body === "none";
    return t(
      empty
        ? "settings.automations.summary.noStartDate"
        : "settings.automations.summary.hasStartDate",
    );
  }
  if (key === "standard") {
    const value = valueLabel(key, body, lookup);
    return t(
      negated ? "settings.automations.summary.condIsNot" : "settings.automations.summary.condIs",
      { field: t("issues.filter.standard"), value },
    );
  }

  const rangeKeys: Record<string, { label: () => string; side: "since" | "until" }> = {
    due_from: { label: () => t("settings.automations.field.due_date"), side: "since" },
    due_to: { label: () => t("settings.automations.field.due_date"), side: "until" },
    start_from: { label: () => t("settings.automations.field.start_date"), side: "since" },
    start_to: { label: () => t("settings.automations.field.start_date"), side: "until" },
    created_from: { label: () => t("issues.field.created"), side: "since" },
    created_to: { label: () => t("issues.field.created"), side: "until" },
    finished_from: { label: () => t("issues.filter.finished"), side: "since" },
    finished_to: { label: () => t("issues.filter.finished"), side: "until" },
  };
  const range = Object.hasOwn(rangeKeys, key) ? rangeKeys[key] : undefined;
  if (range) {
    const bound = t(range.side === "since" ? "issues.filter.since" : "issues.filter.until", {
      value: body,
    });
    return t("settings.automations.summary.range", { field: range.label(), bound });
  }

  if (key.startsWith("field_empty.")) {
    const empty = negated ? body === "false" : body === "true";
    return t(
      empty
        ? "settings.automations.summary.fieldEmpty"
        : "settings.automations.summary.fieldNotEmpty",
      { field: customFieldLabel(key.slice(12), lookup) },
    );
  }
  if (key.startsWith("field_from.")) {
    const isDate = datePattern.test(body);
    const bound = t(isDate ? "issues.filter.since" : "issues.filter.min", { value: body });
    return t("settings.automations.summary.range", {
      field: customFieldLabel(key.slice(11), lookup),
      bound,
    });
  }
  if (key.startsWith("field_to.")) {
    const isDate = datePattern.test(body);
    const bound = t(isDate ? "issues.filter.until" : "issues.filter.max", { value: body });
    return t("settings.automations.summary.range", {
      field: customFieldLabel(key.slice(9), lookup),
      bound,
    });
  }

  const items = body.split(/(?<!\\),/).map((item) => item.replaceAll("\\,", ","));
  const value = items
    .map((item) => valueLabel(key, item, lookup))
    .join(t("settings.automations.summary.or"));
  const field = fieldLabel(key, lookup);
  return t(
    negated ? "settings.automations.summary.condIsNot" : "settings.automations.summary.condIs",
    { field, value },
  );
}

function conditionText(condition: Record<string, string>, lookup: AutomationLookup): string {
  const parts: string[] = [];
  for (const [key, raw] of Object.entries(condition)) {
    if (!raw) continue;
    const part = conditionPart(key, raw, lookup);
    if (part) parts.push(part);
  }
  return parts.join(t("settings.automations.summary.and"));
}

function recipientLabel(value: string, lookup: AutomationLookup): string {
  if (value === "assignee") return t("settings.automations.notify.assignee");
  if (value === "reporter") return t("settings.automations.notify.reporter");
  if (value === "managers") return t("settings.automations.notify.managers");
  return userText(lookup.users, value, "notify");
}

function actionText(action: AutomationAction, lookup: AutomationLookup): string {
  switch (action.do) {
    case "set": {
      const setFields: string[] = [];
      const otherParts: string[] = [];
      if (action.status_id) {
        setFields.push(
          t("settings.automations.summary.set.status_id", {
            value: valueLabel("status_id", action.status_id, lookup),
          }),
        );
      }
      if (action.type_id) {
        setFields.push(
          t("settings.automations.summary.set.type_id", {
            value: valueLabel("type_id", action.type_id, lookup),
          }),
        );
      }
      if (action.priority) {
        setFields.push(
          t("settings.automations.summary.set.priority", {
            value: valueLabel("priority", action.priority, lookup),
          }),
        );
      }
      if (action.assignee_id) {
        setFields.push(
          t("settings.automations.summary.set.assignee_id", {
            value: valueLabel("assignee_id", action.assignee_id, lookup),
          }),
        );
      }
      if (action.sprint_id) {
        const value = valueLabel("sprint_id", action.sprint_id, lookup);
        if (/^sprint\b/i.test(value)) {
          otherParts.push(t("settings.automations.summary.set.sprint_id_named", { value }));
        } else {
          setFields.push(t("settings.automations.summary.set.sprint_id", { value }));
        }
      }
      if (action.due_in_days !== undefined) {
        setFields.push(
          t("settings.automations.summary.set.due_in_days", { count: action.due_in_days }),
        );
      }
      if (action.add_label_ids && action.add_label_ids.length > 0) {
        otherParts.push(
          t("settings.automations.summary.set.add_label_ids", {
            value: action.add_label_ids.map((id) => valueLabel("label_id", id, lookup)).join(", "),
          }),
        );
      }
      if (action.remove_label_ids && action.remove_label_ids.length > 0) {
        otherParts.push(
          t("settings.automations.summary.set.remove_label_ids", {
            value: action.remove_label_ids
              .map((id) => valueLabel("label_id", id, lookup))
              .join(", "),
          }),
        );
      }
      if (setFields.length === 0 && otherParts.length === 0) {
        return t("settings.automations.action.set");
      }
      const parts: string[] = [];
      if (setFields.length > 0) {
        parts.push(t("settings.automations.summary.action.set", { fields: setFields.join(", ") }));
      }
      parts.push(...otherParts);
      return parts.join(", ");
    }
    case "comment":
      return t("settings.automations.summary.action.comment");
    case "create_issue":
      return t(
        action.child
          ? "settings.automations.summary.action.create_child"
          : "settings.automations.summary.action.create_issue",
        { title: action.title ? humanizePlaceholders(action.title) : "…" },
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
      if (action.agent_id === "assignee") {
        return t("settings.automations.summary.action.start_assigned_agent");
      }
      return t("settings.automations.summary.action.start_agent", {
        agent: userText(lookup.users, action.agent_id, "agent_id"),
      });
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
