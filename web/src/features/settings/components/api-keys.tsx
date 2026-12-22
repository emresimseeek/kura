import { useQueries } from "@tanstack/react-query";
import { KeyRound, Trash2 } from "lucide-react";
import { useState } from "react";
import { useApiKeys, useCreateApiKey, useRevokeApiKey } from "@/api/account";
import { projectsQuery } from "@/api/projects";
import type { ApiKey, ApiKeyScope, Project } from "@/api/types";
import { useWorkspaces } from "@/api/workspaces";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { IconButton } from "@/components/icon-button";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import { FieldLegend, FieldSet } from "@/components/ui/field";
import { RadioGroup } from "@/components/ui/radio-group";
import { TopBarActions } from "@/features/shell";
import { t } from "@/i18n";
import { formatDateTime } from "@/lib/format";
import { CheckRow, CopyField, DoneFooter, Form, Modal, RadioRow, SelectField } from "./form";
import { Loaded, Rows, RowText } from "./layout";

/** Every project the signed-in person can see, across workspaces. */
function useAllProjects(): Project[] {
  const workspaces = useWorkspaces().data ?? [];
  const lists = useQueries({ queries: workspaces.map((item) => projectsQuery(item.id)) });
  return lists.flatMap((list) => list.data ?? []);
}

/** API keys of the signed-in person, or of the agent with userId. */
export function ApiKeys({ userId }: { userId?: string }) {
  const keys = useApiKeys(userId);
  const projects = useAllProjects();
  const revoke = useRevokeApiKey();
  const [creating, setCreating] = useState(false);
  const [revoking, setRevoking] = useState<ApiKey | null>(null);

  const create = (
    <Button variant="outline" onClick={() => setCreating(true)}>
      {t("settings.keys.create")}
    </Button>
  );
  const projectNames = (key: ApiKey) => {
    if (!key.limited) return t("settings.keys.allProjects");
    const names = key.project_ids.map((id) => projects.find((item) => item.id === id)?.name ?? id);
    return names.join(", ") || t("settings.keys.noProjects");
  };

  return (
    <div className="grid grid-cols-1 gap-2">
      {!userId && (
        <TopBarActions>
          <Button onClick={() => setCreating(true)}>{t("settings.keys.create")}</Button>
        </TopBarActions>
      )}
      <Loaded query={keys}>
        {(data) => (
          <>
            {userId && data.length > 0 && <div>{create}</div>}
            <Rows
              items={data}
              rowKey={(key) => key.id}
              empty={{
                icon: KeyRound,
                title: t("settings.keys.empty"),
                description: t("settings.keys.emptyHint"),
                action: create,
              }}
            >
              {(key) => (
                <>
                  <RowText
                    title={
                      <>
                        {key.name} <code className="text-muted-foreground">{key.prefix}…</code>
                      </>
                    }
                    meta={
                      <>
                        {key.scopes.map((scope) => t(`settings.keys.scope.${scope}`)).join(", ")}
                        {" · "}
                        {projectNames(key)}
                        {" · "}
                        {t("settings.lastUsed")}:{" "}
                        {key.last_used_at ? formatDateTime(key.last_used_at) : t("settings.never")}
                        {" · "}
                        {t("settings.expires")}:{" "}
                        {key.expires_at ? formatDateTime(key.expires_at) : t("settings.never")}
                      </>
                    }
                  />
                  <IconButton
                    edge="end"
                    className="text-muted-foreground"
                    label={t("settings.keys.revokeItem", { name: key.name })}
                    onClick={() => setRevoking(key)}
                  >
                    <Trash2 aria-hidden="true" />
                  </IconButton>
                </>
              )}
            </Rows>
          </>
        )}
      </Loaded>
      <Modal open={creating} onOpenChange={setCreating} title={t("settings.keys.create")}>
        <NewKey userId={userId} projects={projects} onDone={() => setCreating(false)} />
      </Modal>
      <ConfirmDialog
        open={revoking !== null}
        onOpenChange={() => setRevoking(null)}
        title={t("settings.keys.revokeTitle", { name: revoking?.name ?? "" })}
        description={t("settings.keys.revokeHint")}
        confirmLabel={t("settings.revoke")}
        onConfirm={() => revoke.mutateAsync(revoking?.id ?? "")}
      />
    </div>
  );
}

const scopeNames: ApiKeyScope[] = ["read", "write", "delete"];
const expiryDays = [7, 30, 90, 365];

function NewKey({
  userId,
  projects,
  onDone,
}: {
  userId?: string;
  projects: Project[];
  onDone: () => void;
}) {
  const create = useCreateApiKey();
  const [name, setName] = useState("");
  const [scopes, setScopes] = useState<ApiKeyScope[]>(["read", "write"]);
  const [all, setAll] = useState(true);
  const [chosen, setChosen] = useState<string[]>([]);
  const [days, setDays] = useState("90");

  if (create.data) {
    return (
      <div className="grid gap-4">
        <CopyField label={t("settings.keys.token")} value={create.data.token} once />
        <DoneFooter onDone={onDone} />
      </div>
    );
  }
  const toggle = <T,>(list: T[], item: T, on: boolean) =>
    on ? [...list, item] : list.filter((other) => other !== item);

  return (
    <Form
      onSubmit={() =>
        create.mutateAsync({
          user_id: userId,
          name,
          scopes,
          // None means all, also those made later.
          project_ids: all ? [] : chosen,
          expires_at: days ? Date.now() + Number(days) * 86_400_000 : undefined,
        })
      }
      submitLabel={t("settings.keys.create")}
      pending={create.isPending}
      error={create.error}
      disabled={!all && chosen.length === 0}
    >
      <TextField
        label={t("settings.name")}
        required
        maxLength={60}
        value={name}
        onChange={(event) => setName(event.target.value)}
      />
      <FieldSet className="gap-2">
        <FieldLegend variant="label">{t("settings.keys.scopes")}</FieldLegend>
        {scopeNames.map((scope) => (
          <CheckRow
            key={scope}
            label={t(`settings.keys.scope.${scope}`)}
            checked={scopes.includes(scope)}
            // Every key can read.
            disabled={scope === "read"}
            onChange={(on) => setScopes(toggle(scopes, scope, on))}
          />
        ))}
      </FieldSet>
      <FieldSet className="gap-2">
        <FieldLegend variant="label">{t("settings.keys.projects")}</FieldLegend>
        <RadioGroup
          aria-label={t("settings.keys.projects")}
          value={all ? "all" : "chosen"}
          onValueChange={(value) => setAll(value === "all")}
        >
          <RadioRow
            value="all"
            label={t("settings.keys.allProjects")}
            description={t("settings.keys.allProjectsHint")}
          />
          <RadioRow
            value="chosen"
            label={t("settings.members.limit")}
            description={!all && chosen.length === 0 ? t("settings.keys.chooseProject") : undefined}
            disabled={projects.length === 0}
          />
        </RadioGroup>
        {!all && (
          <div className="ml-6 grid max-h-40 gap-2 overflow-y-auto">
            {projects.map((project) => (
              <CheckRow
                key={project.id}
                label={`${project.name} (${project.key})`}
                checked={chosen.includes(project.id)}
                onChange={(on) => setChosen(toggle(chosen, project.id, on))}
              />
            ))}
          </div>
        )}
      </FieldSet>
      <SelectField
        label={t("settings.keys.expiry")}
        value={days}
        onChange={setDays}
        options={[
          ...expiryDays.map((value) => ({
            value: String(value),
            label: t("settings.keys.days", { count: value }),
          })),
          { value: "", label: t("settings.keys.noExpiry") },
        ]}
      />
    </Form>
  );
}
