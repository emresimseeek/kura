import { useState } from "react";
import { useAdminWorkspace, useAdminWorkspaces, useSaveWebhook } from "@/api/admin";
import type { AgentWebhookKind, Webhook, WebhookKind } from "@/api/types";
import { TextField } from "@/components/text-field";
import { lastWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { isProgramAgent, personName } from "@/lib/person";
import { CheckRow, CopyField, DoneFooter, Form, SelectField } from "../components/form";

/** What a webhook for one agent can ask for. A stop is the only one that does not wake it. */
const agentKinds: readonly AgentWebhookKind[] = [
  "agent.assigned",
  "mentioned",
  "comment.created",
  "agent.stopped",
];
const kinds: readonly WebhookKind[] = [
  "agent.assigned",
  "agent.approval_needed",
  "issue.created",
  "issue.assigned",
  "issue.status",
  "issue.updated",
  "issue.deleted",
  "issue.due",
  "issue.overdue",
  "comment.created",
  "mentioned",
  "page.published",
  "page.updated",
  "page.deleted",
  "sprint.started",
  "sprint.closed",
  "release.released",
];

export function WebhookForm({ webhook, onDone }: { webhook: Webhook | null; onDone: () => void }) {
  const save = useSaveWebhook();
  const workspaces = useAdminWorkspaces().data ?? [];
  const [chosen, setChosen] = useState(webhook?.workspace_id ?? "");
  const last = workspaces.find((item) => item.slug === lastWorkspace.get());
  const workspaceId = chosen || (last ?? workspaces[0])?.id || "";
  const [projectId, setProjectId] = useState(webhook?.project_id ?? "");
  const [agentId, setAgentId] = useState(webhook?.agent_id ?? "");
  const [name, setName] = useState(webhook?.name ?? "");
  const [url, setUrl] = useState(webhook?.url ?? "");
  const [enabled, setEnabled] = useState(webhook?.enabled ?? true);
  const [events, setEvents] = useState<readonly WebhookKind[]>(
    webhook?.event_kinds ?? ["agent.assigned"],
  );
  const offered = agentId ? agentKinds : kinds;
  const asked = offered.filter((kind) => events.includes(kind));

  if (save.data?.secret) {
    return (
      <div className="grid gap-4">
        <CopyField label={t("settings.webhooks.secret")} value={save.data.secret} once />
        <DoneFooter onDone={onDone} />
      </div>
    );
  }
  const submit = async () => {
    const saved = await save.mutateAsync({
      id: webhook?.id,
      workspace_id: webhook ? undefined : workspaceId,
      project_id: projectId,
      agent_id: agentId,
      name,
      url,
      event_kinds: asked,
      enabled,
    });
    if (!saved.secret) onDone();
  };

  return (
    <Form
      onSubmit={submit}
      submitLabel={webhook ? t("settings.webhooks.save") : t("settings.webhooks.create")}
      pending={save.isPending}
      error={save.error}
      disabled={!workspaceId || asked.length === 0}
    >
      <TextField
        label={t("settings.name")}
        required
        maxLength={80}
        autoComplete="off"
        value={name}
        onChange={(event) => setName(event.target.value)}
      />
      <TextField
        label={t("settings.webhooks.url")}
        type="url"
        required
        value={url}
        onChange={(event) => setUrl(event.target.value)}
      />
      {!webhook && (
        <SelectField
          label={t("settings.chooseWorkspace")}
          value={workspaceId}
          options={workspaces.map((item) => ({ value: item.id, label: item.name }))}
          onChange={(next) => {
            setChosen(next);
            setProjectId("");
            setAgentId("");
          }}
        />
      )}
      {workspaceId && (
        <Targets
          workspaceId={workspaceId}
          projectId={projectId}
          agentId={agentId}
          onProject={setProjectId}
          onAgent={setAgentId}
        />
      )}
      <fieldset className="grid min-w-0 gap-2">
        <legend className="mb-2 font-medium">{t("settings.webhooks.events")}</legend>
        {agentId && <p className="text-muted-foreground">{t("settings.webhooks.wakes")}</p>}
        <div className="grid gap-2 sm:grid-cols-2">
          {offered.map((kind) => (
            <CheckRow
              key={kind}
              label={t(`settings.webhooks.event.${kind}`)}
              checked={asked.includes(kind)}
              onChange={(on) =>
                setEvents(on ? [...events, kind] : events.filter((item) => item !== kind))
              }
            />
          ))}
        </div>
      </fieldset>
      <CheckRow label={t("settings.webhooks.enabled")} checked={enabled} onChange={setEnabled} />
    </Form>
  );
}

/** Which project and agent the webhook is for. */
function Targets({
  workspaceId,
  projectId,
  agentId,
  onProject,
  onAgent,
}: {
  workspaceId: string;
  projectId: string;
  agentId: string;
  onProject: (id: string) => void;
  onAgent: (id: string) => void;
}) {
  const workspace = useAdminWorkspace(workspaceId).data;
  const agents = workspace?.members.filter((member) => member.user.kind === "agent") ?? [];
  return (
    <>
      <SelectField
        label={t("settings.chooseProject")}
        value={projectId}
        onChange={onProject}
        options={[
          { value: "", label: t("settings.webhooks.allProjects") },
          ...(workspace?.projects ?? []).map((item) => ({ value: item.id, label: item.name })),
        ]}
      />
      <SelectField
        label={t("settings.webhooks.agent")}
        value={agentId}
        onChange={onAgent}
        options={[
          { value: "", label: t("settings.webhooks.anyAgent") },
          ...agents.map((member) => ({
            value: member.user.id,
            label: `${personName(member.user)} · ${isProgramAgent(member.user) ? t("common.program") : t("common.agent")}`,
          })),
        ]}
      />
    </>
  );
}
