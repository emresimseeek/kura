import { useQueryClient } from "@tanstack/react-query";
import { useEffect, useEffectEvent } from "react";
import { toast } from "sonner";
import { useAccount } from "@/api/account";
import { issueQuery, type TakenBack, useUndo } from "@/api/issues";
import { type Change, canUndo, onChangeTold } from "@/api/last-change";
import { peopleQuery } from "@/api/members";
import { projectQuery } from "@/api/projects";
import type { Person, UndoSkipped } from "@/api/types";
import { useWorkspace } from "@/features/shell";
import { isFocusTaken, useShortcut } from "@/hooks/use-shortcut";
import { type MessageKey, t } from "@/i18n";
import { trashToast } from "./bulk-result";

const names: Record<string, Extract<MessageKey, `issues.field.${string}`>> = {
  title: "issues.field.title",
  type_id: "issues.field.type",
  status_id: "issues.field.status",
  priority: "issues.field.priority",
  assignee_id: "issues.field.assignee",
  parent_id: "issues.field.parent",
  sprint_id: "issues.field.sprint",
  label_ids: "issues.field.labels",
  release_ids: "issues.field.releases",
  start_date: "issues.field.start",
  due_date: "issues.field.due",
  estimate: "issues.field.estimate",
  recurrence: "issues.field.repeat",
};

/** So many reasons fit into a toast. */
const shownReasons = 4;

/** Takes the last change back, or the given one, and says what came of it. */
export function useUndoLast(): (change?: Change) => void {
  const workspace = useWorkspace();
  const queryClient = useQueryClient();
  const account = useAccount();
  const undo = useUndo();

  const reason = ({ reason, by }: UndoSkipped, what: string, people: Person[]) => {
    if (reason !== "changed") return t(`issues.undo.${reason}`, { what });
    if (by === account.id) return t("issues.undo.changedByYou", { what });
    const name = people.find(({ id }) => id === by)?.name;
    return name ? t("issues.undo.changedBy", { what, name }) : t("issues.undo.changed", { what });
  };

  /** Where the issue is now is what most people want to know. */
  const oneBack = async (id: string, key: string, fields: string[]) => {
    if (!fields.includes("status_id")) return t("issues.undo.one", { key });
    const issue = await queryClient.fetchQuery({ ...issueQuery(workspace.id, id), staleTime: 0 });
    const project = await queryClient.ensureQueryData(projectQuery(issue.project_id));
    const status = project.statuses.find((item) => item.id === issue.status_id);
    return status
      ? t("issues.undo.status", { key, status: status.name })
      : t("issues.undo.one", { key });
  };

  const say = async ({ change, changed, skipped }: TakenBack) => {
    const [first] = changed;
    const [stays] = skipped;
    if (!first && !stays) return void toast(t("issues.undo.nothing"));
    if (change.trashed.length > 0) toast.dismiss(trashToast(change.trashed));
    if (!stays) {
      const count = changed.length;
      if (change.trashed.length > 0) {
        const { name } = change;
        toast.success(
          count === 1 && name
            ? t("issues.undo.restored", { key: name })
            : t("issues.undo.restoredMany", { count }),
        );
      } else if (first && count === 1) {
        const plain = t("issues.undo.one", { key: first.key });
        toast.success(await oneBack(first.id, first.key, first.fields).catch(() => plain));
      } else toast.success(t("issues.undo.many", { count }));
      return;
    }

    const people = await queryClient.ensureQueryData(peopleQuery(workspace.id)).catch(() => []);
    // An issue that the person can no longer see has no key, and counts all the same.
    const hidden = skipped.filter(({ key }) => !key).length;
    const kept = new Set(skipped.flatMap(({ key }) => key || []));
    const whole = changed.filter(({ key }) => !kept.has(key)).length;
    const total = whole + kept.size + hidden;
    const isOne = total === 1 && hidden === 0;
    const reasons = skipped.map((item) => {
      const name = names[item.field];
      const field = name && t(name);
      if (!item.key) return reason(item, t("issues.undo.hidden"), people);
      if (isOne) return reason(item, field ?? item.key, people);
      // The issue is still there. What it had in this field is not.
      const what = item.reason === "gone" && field ? `${item.key}, ${field}` : item.key;
      return reason(item, what, people);
    });
    const lines = [...new Set(reasons)];
    const more = lines.length - shownReasons;
    const title = isOne
      ? t(first ? "issues.undo.partlyOne" : "issues.undo.stays", { key: stays.key })
      : t("issues.undo.partly", { done: whole, total });
    toast(title, {
      description: (
        <>
          {lines.slice(0, shownReasons).map((line) => (
            <p key={line}>{line}</p>
          ))}
          {more > 0 && <p>{t("issues.undo.more", { count: more })}</p>}
        </>
      ),
    });
  };

  return (change) => {
    closeOffer();
    // A failure is shown as a toast by the query client.
    undo.mutateAsync(change).then(
      (result) => (result ? say(result) : void toast(t("issues.undo.nothing"))),
      () => {},
    );
  };
}

let offered: { change: Change; id: number } | null = null;
let offers = 0;

function closeOffer() {
  if (offered) toast.dismiss(`undo-${offered.id}`);
  offered = null;
}

/**
 * Answers the key, and offers to take back what is easily done by mistake: a change of several
 * issues, archiving and finishing. The key does the same after every other change.
 */
export function UndoHost() {
  const undo = useUndoLast();
  useShortcut("undo", () => undo(), { when: () => canUndo() && !isFocusTaken() });

  const offer = useEffectEvent((change: Change) => {
    const count = change.issues.size + change.others;
    const key = change.name;
    const text = () => {
      if (change.did === "archived") {
        return count === 1 && key
          ? t("issues.undo.offerArchived", { key })
          : t("issues.undo.offerArchivedMany", { count });
      }
      if (count > 1) return t("issues.undo.offer", { count });
      return change.did === "finished" && key ? t("issues.undo.offerFinished", { key }) : null;
    };
    const message = count > 0 && text();
    if (!message) return;
    // Each answer to one change makes its toast say more. Another change gets one of its own.
    if (offered?.change !== change) {
      closeOffer();
      offers += 1;
      offered = { change, id: offers };
    }
    toast.success(message, {
      id: `undo-${offered.id}`,
      action: { label: t("issues.action.undo"), onClick: () => undo(change) },
    });
  });
  useEffect(() => onChangeTold((change) => offer(change)), []);
  return null;
}
