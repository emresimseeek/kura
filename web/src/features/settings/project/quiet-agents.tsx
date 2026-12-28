import { useUpdateProject } from "@/api/projects";
import type { ProjectDetail } from "@/api/types";
import { t } from "@/i18n";
import { SelectField, SwitchRow } from "../components/form";

/** What the server accepts, in minutes. */
const quietTimes = [0, 30, 60, 120, 240];

const timeText = (minutes: number) => {
  if (minutes === 0) return t("settings.quiet.never");
  return minutes < 60
    ? t("settings.quiet.minutes", { count: minutes })
    : t("settings.quiet.hours", { count: minutes / 60 });
};

/** When an agent that works on an issue counts as quiet, and what happens then. */
export function QuietAgents({ project, locked }: { project: ProjectDetail; locked: boolean }) {
  const update = useUpdateProject(project.id);
  const minutes = project.agent_quiet_minutes;
  const disabled = locked || update.isPending;
  return (
    <>
      <SelectField
        label={t("settings.quiet.after")}
        description={t("settings.quiet.afterHint")}
        disabled={disabled}
        value={String(minutes)}
        options={quietTimes.map((time) => ({ value: String(time), label: timeText(time) }))}
        onChange={(value) => update.mutate({ agent_quiet_minutes: Number(value) })}
      />
      <SwitchRow
        label={t("settings.quiet.takeBack")}
        description={
          minutes === 0
            ? t("settings.quiet.takeBackOff")
            : t("settings.quiet.takeBackHint", { time: timeText(minutes * 2) })
        }
        checked={project.agent_take_back && minutes > 0}
        disabled={disabled || minutes === 0}
        onChange={(agent_take_back) => update.mutate({ agent_take_back })}
      />
    </>
  );
}
