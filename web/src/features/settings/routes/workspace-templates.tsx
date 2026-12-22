import { FileText } from "lucide-react";
import { useState } from "react";
import { useWorkspaceAccess } from "@/api/members";
import { useProjects } from "@/api/projects";
import { Choice } from "@/components/choice";
import { EmptyState } from "@/components/empty-state";
import { useWorkspace } from "@/features/shell";
import { TemplateManager } from "@/features/wiki";
import { t } from "@/i18n";
import { Loaded } from "../components/layout";
import { SettingsPage } from "../settings-page";
import { TemplateRowsSkeleton, TemplatesSkeleton } from "../skeletons";

export default function WorkspaceTemplatesRoute() {
  const workspace = useWorkspace();
  const access = useWorkspaceAccess(workspace);
  const projects = useProjects(workspace.id);
  const [chosen, setChosen] = useState<string>();
  return (
    <SettingsPage title={t("settings.page.templates")}>
      <Loaded
        skeleton={<TemplatesSkeleton />}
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
            <div className="grid grid-cols-1 gap-4">
              <Choice
                label={t("settings.templates.scope")}
                className="w-full"
                value={projectId}
                onChange={setChosen}
                options={[
                  ...(access.limited
                    ? []
                    : [{ value: "", label: t("settings.templates.workspace") }]),
                  ...data.map((project) => ({ value: project.id, label: project.name })),
                ]}
              />
              <TemplateManager
                key={projectId}
                skeleton={<TemplateRowsSkeleton />}
                workspaceId={workspace.id}
                writeShared={access.writeShared}
                projectId={projectId || undefined}
              />
            </div>
          );
        }}
      </Loaded>
    </SettingsPage>
  );
}
