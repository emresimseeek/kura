import { FileText } from "lucide-react";
import { useState } from "react";
import { useWorkspaceAccess } from "@/api/members";
import { useProjects } from "@/api/projects";
import { EmptyState } from "@/components/empty-state";
import { useWorkspace } from "@/features/shell";
import { TemplateManager } from "@/features/wiki";
import { t } from "@/i18n";
import { SelectField } from "../components/form";
import { Loaded } from "../components/layout";
import { SettingsPage } from "../settings-page";

export default function WorkspaceTemplatesRoute() {
  const workspace = useWorkspace();
  const access = useWorkspaceAccess(workspace);
  const projects = useProjects(workspace.id);
  const [chosen, setChosen] = useState<string>();
  return (
    <SettingsPage title={t("settings.page.templates")}>
      <Loaded
        query={{ ...projects, data: access.limited === undefined ? undefined : projects.data }}
      >
        {(data) => {
          // Someone limited to some projects does not see the templates of the workspace.
          const projectId = chosen ?? (access.limited ? data[0]?.id : "");
          if (projectId === undefined) {
            return (
              <EmptyState
                icon={FileText}
                title={t("common.project.emptyTitle")}
                description={t("common.project.emptyLimited")}
              />
            );
          }
          return (
            <>
              <div className="mb-4 max-w-xs">
                <SelectField
                  label={t("settings.templates.scope")}
                  value={projectId}
                  onChange={setChosen}
                  options={[
                    ...(access.limited
                      ? []
                      : [{ value: "", label: t("settings.templates.workspace") }]),
                    ...data.map((project) => ({ value: project.id, label: project.name })),
                  ]}
                />
              </div>
              <TemplateManager
                key={projectId}
                workspaceId={workspace.id}
                writeShared={access.writeShared}
                projectId={projectId || undefined}
              />
            </>
          );
        }}
      </Loaded>
    </SettingsPage>
  );
}
