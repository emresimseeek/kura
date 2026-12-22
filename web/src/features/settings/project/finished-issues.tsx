import { useState } from "react";
import { useArchivableCount, useUpdateProject } from "@/api/projects";
import type { ParentDone } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { Section } from "@/components/layout";
import { useProject } from "@/features/shell";
import { t } from "@/i18n";
import { errorMessage } from "@/lib/errors";
import { ChoiceRow } from "../components/form";
import { useManage } from "./use-manage";

const parentDone: ParentDone[] = ["off", "tell", "finish"];

/** What the server accepts. */
const archiveAfter = [0, 7, 14, 30, 90];

/** What the project does by itself when issues are finished. */
export function FinishedIssues() {
  const project = useProject();
  const { manage } = useManage();
  const update = useUpdateProject(project.id);
  const [asking, setAsking] = useState<number | null>(null);
  const days = project.archive_after_days;

  const choose = (next: number) => {
    // Only more archiving than before takes something away at once.
    if (next > 0 && (days === 0 || next < days)) setAsking(next);
    else if (next !== days) update.mutate({ archive_after_days: next });
  };

  return (
    <Section title={t("settings.finished.title")}>
      <div className="grid gap-4">
        <ChoiceRow
          label={t("settings.parentDone.title")}
          description={t("settings.parentDone.hint")}
          disabled={!manage || update.isPending}
          value={project.parent_done}
          options={parentDone.map((value) => ({ value, label: t(`settings.parentDone.${value}`) }))}
          onChange={(parent_done) => update.mutate({ parent_done })}
        />
        <ChoiceRow
          label={t("settings.archiveAfter.title")}
          description={t("settings.archiveAfter.hint")}
          disabled={!manage || update.isPending}
          value={String(days)}
          options={archiveAfter.map((count) => ({
            value: String(count),
            label: count
              ? t("settings.archiveAfter.days", { count })
              : t("settings.archiveAfter.off"),
          }))}
          onChange={(value) => choose(Number(value))}
        />
      </div>
      {asking !== null && (
        <ArchiveAfterDialog
          projectId={project.id}
          days={asking}
          onClose={() => setAsking(null)}
          onConfirm={() => update.mutateAsync({ archive_after_days: asking })}
        />
      )}
    </Section>
  );
}

function ArchiveAfterDialog({
  projectId,
  days,
  onClose,
  onConfirm,
}: {
  projectId: string;
  days: number;
  onClose: () => void;
  onConfirm: () => Promise<unknown>;
}) {
  const count = useArchivableCount(projectId, days);
  const now = () => {
    if (count.isError) return errorMessage(count.error);
    if (count.data === undefined) return t("common.loading");
    if (count.data === 0) return t("settings.archiveAfter.none");
    const text = t("settings.archiveAfter.now", { count: count.data });
    return `${text} ${t("settings.archiveAfter.later")}`;
  };
  return (
    <ConfirmDialog
      open
      onOpenChange={(open) => !open && onClose()}
      destructive={false}
      title={t("settings.archiveAfter.confirm", { count: days })}
      description={now()}
      confirmLabel={t("settings.archiveAfter.submit")}
      disabled={count.data === undefined}
      onConfirm={onConfirm}
    />
  );
}
