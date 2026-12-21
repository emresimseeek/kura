import { useNavigate } from "@tanstack/react-router";
import { useState } from "react";
import { useDeleteProject, useUpdateProject } from "@/api/projects";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { projectIcons } from "@/components/project-icon";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import { useProject, useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { Form, SwitchRow, TextAreaField } from "../components/form";
import { IconField } from "../components/icon-field";
import { Section } from "../components/layout";
import { useManage } from "../project/use-manage";
import { SettingsPage } from "../settings-page";

export default function ProjectGeneralRoute() {
  const workspace = useWorkspace();
  const project = useProject();
  const navigate = useNavigate();
  const { manage, notice } = useManage();
  const update = useUpdateProject(project.id);
  const remove = useDeleteProject(workspace.id);
  const [name, setName] = useState(project.name);
  const [key, setKey] = useState(project.key);
  const [description, setDescription] = useState(project.description);
  const [icon, setIcon] = useState(project.icon);
  const [asking, setAsking] = useState<"archive" | "delete" | null>(null);
  const archived = project.archived_at !== null;

  const save = async () => {
    const saved = await update.mutateAsync({ name, key, description, icon });
    if (saved.key !== project.key) {
      await navigate({
        to: "/settings/w/$slug/p/$projectKey/general",
        params: { slug: workspace.slug, projectKey: saved.key },
      });
    }
  };
  const locked = !manage || archived;

  return (
    <SettingsPage title={t("settings.page.general")} description={notice}>
      <div className="max-w-md pb-6">
        <Form
          inline
          onSubmit={save}
          submitLabel={t("settings.project.save")}
          pending={update.isPending}
          disabled={locked}
        >
          <TextField
            label={t("settings.name")}
            required
            maxLength={80}
            disabled={locked}
            value={name}
            onChange={(event) => setName(event.target.value)}
          />
          <TextField
            label={t("settings.project.key")}
            required
            maxLength={10}
            pattern="[A-Z][A-Z0-9]{1,9}"
            title={t("common.project.keyInvalid")}
            disabled={locked}
            value={key}
            onChange={(event) => setKey(event.target.value.toUpperCase())}
          />
          <TextAreaField
            label={t("settings.description")}
            disabled={locked}
            value={description}
            onChange={(event) => setDescription(event.target.value)}
          />
          {!locked && <IconField value={icon} onChange={setIcon} icons={projectIcons} />}
        </Form>
      </div>
      <Section title={t("settings.project.approval")}>
        <SwitchRow
          label={t("settings.project.approval")}
          description={t("settings.project.approvalHint")}
          checked={project.agent_approval}
          disabled={locked || update.isPending}
          onChange={(agent_approval) => update.mutate({ agent_approval })}
        />
      </Section>
      {manage && (
        <>
          <Section
            title={t("settings.project.archive")}
            description={t("settings.project.archiveHint")}
          >
            {archived ? (
              <Button
                variant="outline"
                pending={update.isPending}
                onClick={() => update.mutate({ archived: false })}
              >
                {t("settings.project.unarchive")}
              </Button>
            ) : (
              <Button variant="outline" onClick={() => setAsking("archive")}>
                {t("settings.project.archive")}
              </Button>
            )}
          </Section>
          <Section
            title={t("settings.project.delete")}
            description={t("settings.project.deleteHint")}
          >
            <Button variant="destructive" onClick={() => setAsking("delete")}>
              {t("settings.project.delete")}
            </Button>
          </Section>
        </>
      )}
      <ConfirmDialog
        open={asking === "archive"}
        onOpenChange={() => setAsking(null)}
        title={t("settings.project.archive")}
        description={t("settings.project.archiveHint")}
        confirmLabel={t("settings.project.archive")}
        onConfirm={() => update.mutateAsync({ archived: true })}
      />
      <ConfirmDialog
        open={asking === "delete"}
        onOpenChange={() => setAsking(null)}
        title={t("settings.project.delete")}
        description={t("settings.project.deleteHint")}
        confirmLabel={t("settings.project.delete")}
        confirmText={project.name}
        onConfirm={async () => {
          await navigate({ to: "/settings/w/$slug/general", params: { slug: workspace.slug } });
          await remove.mutateAsync(project.id);
        }}
      />
    </SettingsPage>
  );
}
