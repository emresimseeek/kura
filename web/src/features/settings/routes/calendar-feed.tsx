import { useQueries } from "@tanstack/react-query";
import { useState } from "react";
import { useCalendarFeed, useCreateCalendarFeed, useDeleteCalendarFeed } from "@/api/account";
import { projectsQuery } from "@/api/projects";
import type { CalendarFeed } from "@/api/types";
import { useWorkspaces } from "@/api/workspaces";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { FormError } from "@/components/error-state";
import { Section } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { t } from "@/i18n";
import { CopyField, SelectField } from "../components/form";
import { Loaded } from "../components/layout";
import { SettingsPage } from "../settings-page";
import { CalendarFeedSkeleton } from "../skeletons";

export default function CalendarFeedRoute() {
  const feed = useCalendarFeed();
  return (
    <SettingsPage title={t("settings.page.calendar")} description={t("settings.calendar.hint")}>
      <Loaded query={feed} skeleton={<CalendarFeedSkeleton />}>
        {(data) => <Feed feed={data} />}
      </Loaded>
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
  const [dialog, setDialog] = useState<{ open: boolean; kind: "replace" | "delete" }>({
    open: false,
    kind: "delete",
  });
  const make = () => create.mutateAsync(projectId || undefined);

  return (
    <>
      <div className="grid grid-cols-1 gap-4 *:data-[slot=button]:justify-self-start">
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
        <Button
          pending={create.isPending}
          onClick={() =>
            feed.active
              ? setDialog({ open: true, kind: "replace" })
              : create.mutate(projectId || undefined)
          }
        >
          {feed.active ? t("settings.calendar.replace") : t("settings.calendar.create")}
        </Button>
      </div>
      {feed.active && (
        <Section
          title={t("settings.calendar.delete")}
          description={t("settings.calendar.deleteHint")}
        >
          <Button variant="outline" onClick={() => setDialog({ open: true, kind: "delete" })}>
            {t("settings.calendar.delete")}
          </Button>
        </Section>
      )}
      <ConfirmDialog
        open={dialog.open}
        onOpenChange={(open) => {
          if (!open) setDialog((prev) => ({ ...prev, open: false }));
        }}
        title={t(`settings.calendar.${dialog.kind}`)}
        description={t("settings.calendar.replaceHint")}
        confirmLabel={t(`settings.calendar.${dialog.kind}`)}
        onConfirm={async () => {
          if (dialog.kind === "replace") return make();
          await remove.mutateAsync();
          create.reset();
        }}
      />
    </>
  );
}
