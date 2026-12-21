import { useQueries } from "@tanstack/react-query";
import { useState } from "react";
import { useCalendarFeed, useCreateCalendarFeed, useDeleteCalendarFeed } from "@/api/account";
import { projectsQuery } from "@/api/projects";
import type { CalendarFeed } from "@/api/types";
import { useWorkspaces } from "@/api/workspaces";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { FormError } from "@/components/error-state";
import { Button } from "@/components/ui/button";
import { t } from "@/i18n";
import { CopyField, SelectField } from "../components/form";
import { Loaded } from "../components/layout";
import { SettingsPage } from "../settings-page";

export default function CalendarFeedRoute() {
  const feed = useCalendarFeed();
  return (
    <SettingsPage title={t("settings.page.calendar")} description={t("settings.calendar.hint")}>
      <Loaded query={feed}>{(data) => <Feed feed={data} />}</Loaded>
    </SettingsPage>
  );
}

function Feed({ feed }: { feed: CalendarFeed }) {
  const workspaces = useWorkspaces().data ?? [];
  const lists = useQueries({ queries: workspaces.map((item) => projectsQuery(item.id)) });
  const projects = lists.flatMap((list) => list.data ?? []);
  const create = useCreateCalendarFeed();
  const remove = useDeleteCalendarFeed();
  const [projectId, setProjectId] = useState(feed.project_id ?? "");
  const [asking, setAsking] = useState<"replace" | "delete" | null>(null);
  const make = () => create.mutateAsync(projectId || undefined);

  return (
    <div className="grid max-w-md gap-4">
      {create.data?.url ? (
        <CopyField label={t("settings.calendar.url")} value={create.data.url} once />
      ) : (
        feed.active && <p>{t("settings.calendar.active")}</p>
      )}
      <SelectField
        label={t("settings.calendar.scope")}
        value={projectId}
        onChange={setProjectId}
        options={[
          { value: "", label: t("settings.calendar.mine") },
          ...projects.map((project) => ({ value: project.id, label: project.name })),
        ]}
      />
      <FormError error={create.error} />
      <div className="flex flex-wrap gap-2">
        <Button
          pending={create.isPending}
          onClick={() =>
            feed.active ? setAsking("replace") : create.mutate(projectId || undefined)
          }
        >
          {feed.active ? t("settings.calendar.replace") : t("settings.calendar.create")}
        </Button>
        {feed.active && (
          <Button variant="destructive" onClick={() => setAsking("delete")}>
            {t("settings.calendar.delete")}
          </Button>
        )}
      </div>
      <ConfirmDialog
        open={asking !== null}
        onOpenChange={() => setAsking(null)}
        title={t(`settings.calendar.${asking ?? "delete"}`)}
        description={t("settings.calendar.replaceHint")}
        confirmLabel={t(`settings.calendar.${asking ?? "delete"}`)}
        onConfirm={async () => {
          if (asking === "replace") return make();
          await remove.mutateAsync();
          create.reset();
        }}
      />
    </div>
  );
}
