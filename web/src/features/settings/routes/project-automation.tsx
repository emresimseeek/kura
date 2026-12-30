import { Link, useParams, useSearch } from "@tanstack/react-router";
import { Zap } from "lucide-react";
import { useAutomation } from "@/api/automations";
import { ApiError } from "@/api/client";
import { canWriteProject } from "@/api/projects";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { Button } from "@/components/ui/button";
import { useProject, useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { AutomationRulePage } from "../automations/rule-form";
import { SettingsPage } from "../settings-page";
import { AutomationRuleSkeleton } from "../skeletons";

/** Creates a new automation or opens an existing one (read-only when the viewer cannot write). */
export default function ProjectAutomationRoute() {
  const { automationId } = useParams({ strict: false });
  const { tab } = useSearch({ strict: false });
  const project = useProject();
  const workspace = useWorkspace();
  const canWrite = canWriteProject(project);
  const locked = !canWrite || project.archived_at !== null;

  const listLink = (
    <Link
      to="/settings/w/$slug/p/$projectKey/automations"
      params={{ slug: workspace.slug, projectKey: project.key }}
      className="hover:text-foreground"
    >
      {t("settings.page.automations")}
    </Link>
  );

  const backAction = (
    <Button asChild variant="outline">
      <Link
        to="/settings/w/$slug/p/$projectKey/automations"
        params={{ slug: workspace.slug, projectKey: project.key }}
      >
        {t("settings.automations.all")}
      </Link>
    </Button>
  );

  if (!automationId) {
    if (locked) {
      return (
        <SettingsPage
          back
          title={t("settings.automations.add")}
          crumbs={[{ id: "automations", node: listLink }]}
        >
          <EmptyState
            icon={Zap}
            title={t("settings.automations.readOnlyTitle")}
            description={
              project.archived_at !== null
                ? t("settings.automations.archived")
                : t("settings.automations.readOnly")
            }
            action={backAction}
          />
        </SettingsPage>
      );
    }
    return <AutomationRulePage key="new" rule={null} />;
  }

  return (
    <ExistingAutomation
      automationId={automationId}
      readOnly={locked}
      initialTab={tab === "runs" ? "runs" : "edit"}
      listLink={listLink}
      backAction={backAction}
    />
  );
}

function ExistingAutomation({
  automationId,
  readOnly,
  initialTab,
  listLink,
  backAction,
}: {
  automationId: string;
  readOnly: boolean;
  initialTab: "edit" | "runs";
  listLink: React.ReactNode;
  backAction: React.ReactNode;
}) {
  const project = useProject();
  const query = useAutomation(project.id, automationId);

  if (query.data !== undefined) {
    return (
      <AutomationRulePage
        key={query.data.id}
        rule={query.data}
        readOnly={readOnly}
        initialTab={initialTab}
      />
    );
  }

  if (query.isError) {
    const missing = query.error instanceof ApiError && query.error.code === "not_found";
    return (
      <SettingsPage
        back
        title={t(missing ? "settings.automations.gone" : "settings.page.automations")}
        crumbs={[{ id: "automations", node: listLink }]}
      >
        {missing ? (
          <EmptyState
            icon={Zap}
            title={t("settings.automations.gone")}
            description={t("settings.automations.goneHint")}
            action={backAction}
          />
        ) : (
          <ErrorState error={query.error} onRetry={() => void query.refetch()} />
        )}
      </SettingsPage>
    );
  }

  return (
    <SettingsPage
      raw
      back
      unplaced
      title={t("settings.page.automations")}
      crumbs={[{ id: "automations", node: listLink }]}
    >
      <AutomationRuleSkeleton />
    </SettingsPage>
  );
}
