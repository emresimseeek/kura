import { useQueries } from "@tanstack/react-query";
import { useState } from "react";
import { projectQuery, useProjects } from "@/api/projects";
import { useProjectIncomplete, useRequireDates, useRequireDatesEverywhere } from "@/api/standards";
import type { ProjectDetail, ProjectStandard } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { FormError } from "@/components/error-state";
import { useProject, useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { listText } from "@/lib/format";
import { SwitchRow } from "../components/form";

const asksForDates = ({ fields }: ProjectStandard) =>
  fields.includes("start_date") && fields.includes("due_date");

const asksForSomething = ({ fields, sections }: ProjectStandard) =>
  fields.length > 0 || sections.some((section) => section.required);

/**
 * The ready choice for those who want dates on new issues and nothing else. Where the workspace asks
 * for them, it leaves the project out or takes it back in.
 */
export function DatesSwitch({
  standards,
  manage,
}: {
  /** Undefined until they are loaded. */
  standards: ProjectStandard[] | undefined;
  manage: boolean;
}) {
  const workspace = useWorkspace();
  const project = useProject();
  const require = useRequireDates(project.id);
  const [asking, setAsking] = useState(false);
  const on = project.standards_enabled;
  // The count is for the wiki pages. Issues that are there already are left alone.
  const pages = useProjectIncomplete(project.id, asking && !on);
  const count = pages.isFetching ? undefined : pages.data?.pages;

  const parts = new Set(
    project.types.filter((type) => type.level === "subtask").map((type) => type.id),
  );
  const asked = standards?.filter((item) => !parts.has(item.type_id)) ?? [];
  const own = on && asked.length > 0 && asked.every(asksForDates);
  const checked = own || project.dates_from !== null;
  const shared = workspace.dates_from !== null;
  const ownToo =
    !on && standards?.some((item) => item.source === "project" && asksForSomething(item));
  const narrows =
    on &&
    asked.some((item) => item.asks_from === null && asksForSomething(item) && !asksForDates(item));

  return (
    <div className="grid gap-2">
      <SwitchRow
        label={t("standards.dates.label")}
        description={
          <>
            {project.dates_from !== null && (
              <span className="block">{t("standards.dates.shared")}</span>
            )}
            {shared && !checked ? t("standards.dates.left") : t("standards.dates.hint")}
          </>
        }
        checked={checked}
        disabled={!manage || !standards || require.isPending}
        onChange={(next) => {
          if (next && !shared && (!on || narrows)) setAsking(true);
          else require.mutate(next);
        }}
      />
      {!asking && <FormError error={require.error} />}
      <ConfirmDialog
        open={asking}
        onOpenChange={setAsking}
        destructive={false}
        title={t("standards.dates.confirmTitle")}
        description={
          <div className="grid gap-2">
            <p>{t(on ? "standards.dates.narrows" : "standards.dates.turnsOn")}</p>
            {ownToo && <p>{t("standards.dates.ownToo")}</p>}
            {count !== undefined && count > 0 && <p>{t("standards.dates.pages", { count })}</p>}
          </div>
        }
        confirmLabel={t("standards.dates.confirm")}
        onConfirm={() => require.mutateAsync(true)}
      />
    </div>
  );
}

/** Whether new issues of every type need both dates already. Subtasks never do. */
const asksAlready = ({ types, required_fields }: ProjectDetail) =>
  types
    .filter((type) => type.level !== "subtask")
    .every((type) =>
      (["start_date", "due_date"] as const).every((name) =>
        required_fields[type.id]?.includes(name),
      ),
    );

/** The same choice for every project of the workspace, also for those made later. */
export function WorkspaceDatesSwitch({ manage }: { manage: boolean }) {
  const workspace = useWorkspace();
  const require = useRequireDatesEverywhere(workspace.id);
  const [asking, setAsking] = useState(false);
  /** What is asked, and for which projects. It stays as it was while the answer is carried out. */
  const [question, setQuestion] = useState<{ on: boolean; names?: string[] }>({ on: true });
  const on = workspace.dates_from !== null;
  const projects = useProjects(workspace.id);
  const left = projects.data?.filter((project) => project.dates === "off") ?? [];

  // The question says where it changes something. One that cannot be loaded is named to be safe.
  const others = projects.data?.filter((project) => project.dates !== "off") ?? [];
  const details = useQueries({
    queries: asking && question.on ? others.map((project) => projectQuery(project.id)) : [],
  });
  const waiting = question.on && question.names === undefined;
  if (asking && waiting && !projects.isPending && details.every((detail) => !detail.isPending)) {
    const newly = others.filter((_, index) => {
      const project = details[index]?.data;
      return !project || !asksAlready(project);
    });
    setQuestion({ on: true, names: newly.map((project) => project.name) });
  }

  return (
    <div className="grid gap-2">
      <SwitchRow
        label={t("standards.dates.label")}
        description={
          <>
            {t("standards.dates.hint")} {t("standards.dates.every")}
            {on && left.length > 0 && (
              <span className="block">
                {t("standards.dates.leftOut", { names: listText(left.map(({ name }) => name)) })}
              </span>
            )}
          </>
        }
        checked={on}
        disabled={!manage || require.isPending}
        onChange={(next) => {
          setQuestion({ on: next });
          setAsking(true);
        }}
      />
      <ConfirmDialog
        open={asking}
        onOpenChange={setAsking}
        destructive={false}
        title={t(question.on ? "standards.dates.everyTitle" : "standards.dates.stopTitle")}
        description={
          <p aria-live="polite">
            {!question.on
              ? t("standards.dates.stops")
              : !question.names
                ? t("common.loading")
                : question.names.length > 0
                  ? t("standards.dates.newly", { names: listText(question.names) })
                  : t("standards.dates.newlyNone")}
          </p>
        }
        confirmLabel={t(question.on ? "standards.dates.confirm" : "standards.dates.stop")}
        disabled={waiting}
        onConfirm={() => require.mutateAsync(question.on)}
      />
    </div>
  );
}
