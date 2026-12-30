import { Link, useParams, useSearch } from "@tanstack/react-router";
import { Zap } from "lucide-react";
import { useState } from "react";
import { useAccount } from "@/api/account";
import { useAutomation } from "@/api/automations";
import { ApiError } from "@/api/client";
import { useLabels } from "@/api/labels";
import { useMembers } from "@/api/members";
import { canWriteProject } from "@/api/projects";
import type { Automation } from "@/api/types";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { Button } from "@/components/ui/button";
import { useProject, useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import {
  type AutomationExampleId,
  isAutomationExampleId,
  resolveAutomationExample,
} from "../automations/examples";
import { AutomationRulePage } from "../automations/rule-form";
import { SettingsPage } from "../settings-page";
import { AutomationRuleSkeleton } from "../skeletons";

/** Creates a new automation or opens an existing one (read-only when the viewer cannot write). */
export default function ProjectAutomationRoute() {
  const { automationId } = useParams({ strict: false });
  const { tab, example } = useSearch({ strict: false });
  const project = useProject();
  const workspace = useWorkspace();
  const canWrite = canWriteProject(project);
  const locked = !canWrite || project.archived_at !== null;
  const exampleId = isAutomationExampleId(example) ? example : undefined;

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
    return (
      <NewAutomation
        key={`new:${project.id}:${exampleId ?? ""}`}
        exampleId={exampleId}
        readOnly={locked}
        listLink={listLink}
        backAction={backAction}
      />
    );
  }

  return (
    <ExistingAutomation
      key={automationId}
      automationId={automationId}
      readOnly={locked}
      initialTab={tab === "runs" ? "runs" : "edit"}
      listLink={listLink}
      backAction={backAction}
    />
  );
}

function NewAutomation({
  exampleId,
  readOnly,
  listLink,
  backAction,
}: {
  exampleId?: AutomationExampleId;
  readOnly: boolean;
  listLink: React.ReactNode;
  backAction: React.ReactNode;
}) {
  const project = useProject();
  const workspace = useWorkspace();
  const account = useAccount();
  const labelsQuery = useLabels(workspace.id);
  const membersQuery = useMembers(workspace.id);
  const examplePending =
    (exampleId === "urgent-bug-agent" && membersQuery.isPending) ||
    (exampleId === "status-add-label" && labelsQuery.isPending);
  // Latch once settled so mounting AutomationRulePage cannot cycle back to the skeleton on query errors.
  const [exampleReady, setExampleReady] = useState(!examplePending);
  if (!examplePending && !exampleReady) {
    setExampleReady(true);
  }
  // Keep the form mounted once opened so losing write access or archiving never drops a draft.
  const [formOpened, setFormOpened] = useState(!readOnly);
  if (!readOnly && !formOpened) {
    setFormOpened(true);
  }

  if (formOpened) {
    if (!exampleReady) {
      return (
        <SettingsPage
          raw
          back
          title={t("settings.automations.add")}
          crumbs={[{ id: "automations", node: listLink }]}
        >
          <AutomationRuleSkeleton />
        </SettingsPage>
      );
    }
    const resolved = exampleId
      ? resolveAutomationExample(exampleId, {
          project,
          labels: labelsQuery.data,
          members: membersQuery.data,
          meId: account.id,
        })
      : null;
    return (
      <AutomationRulePage rule={null} readOnly={readOnly} initialExample={resolved ?? undefined} />
    );
  }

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
  // Keep the last loaded rule once opened so a 403/404 cache clear never unmounts an active draft.
  const [kept, setKept] = useState<Automation | undefined>(query.data);
  if (query.data !== undefined && query.data !== kept) {
    setKept(query.data);
  }
  const current = query.data ?? kept;

  if (current !== undefined) {
    return (
      <AutomationRulePage
        key={current.id}
        rule={current}
        remoteError={query.data === undefined && query.isError ? query.error : null}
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
