import { useState } from "react";
import { useProjects } from "@/api/projects";
import { useWorkspace } from "@/features/shell";
import { TemplateManager } from "@/features/wiki";
import { t } from "@/i18n";
import { SelectField } from "../components/form";
import { SettingsPage } from "../settings-page";

export default function WorkspaceTemplatesRoute() {
  const workspace = useWorkspace();
  const projects = useProjects(workspace.id).data ?? [];
  const [projectId, setProjectId] = useState("");
  return (
    <SettingsPage title={t("settings.page.templates")}>
      <div className="mb-4 max-w-xs">
        <SelectField
          label={t("settings.templates.scope")}
          value={projectId}
          onChange={setProjectId}
          options={[
            { value: "", label: t("settings.templates.workspace") },
            ...projects.map((project) => ({ value: project.id, label: project.name })),
          ]}
        />
      </div>
      <TemplateManager
        key={projectId}
        workspaceId={workspace.id}
        projectId={projectId || undefined}
      />
    </SettingsPage>
  );
}
