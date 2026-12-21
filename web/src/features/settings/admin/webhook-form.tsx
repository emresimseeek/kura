import { useState } from "react";
import { useAdminWorkspace, useAdminWorkspaces, useSaveWebhook } from "@/api/admin";
import type { Webhook } from "@/api/types";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import { t } from "@/i18n";
import { CheckRow, CopyField, Form, SelectField } from "../components/form";

export function WebhookForm({ webhook, onDone }: { webhook: Webhook | null; onDone: () => void }) {
  const save = useSaveWebhook();
  const workspaces = useAdminWorkspaces().data ?? [];
  const [chosen, setChosen] = useState(webhook?.workspace_id ?? "");
  const workspaceId = chosen || (workspaces[0]?.id ?? "");
  const [projectId, setProjectId] = useState(webhook?.project_id ?? "");
  const [agentId, setAgentId] = useState(webhook?.agent_id ?? "");
  const [name, setName] = useState(webhook?.name ?? "");
  const [url, setUrl] = useState(webhook?.url ?? "");
  const [enabled, setEnabled] = useState(webhook?.enabled ?? true);

  if (save.data?.secret) {
    return (
      <div className="grid gap-4">
        <CopyField label={t("settings.webhooks.secret")} value={save.data.secret} once />
        <Button onClick={onDone}>{t("settings.done")}</Button>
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
      disabled={!workspaceId}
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
          ...agents.map((member) => ({ value: member.user.id, label: member.user.name })),
        ]}
      />
    </>
  );
}
