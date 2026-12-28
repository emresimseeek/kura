import { useState } from "react";
import {
  useNotificationSettings,
  useSaveNotificationRule,
  useSaveNotificationSettings,
} from "@/api/account";
import { useInstance } from "@/api/instance";
import { useProjects } from "@/api/projects";
import type { NotificationRule, NotificationSettings, Workspace } from "@/api/types";
import { useWorkspaces } from "@/api/workspaces";
import { FormError } from "@/components/error-state";
import { Section } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { FieldGroup, FieldLegend, FieldSet } from "@/components/ui/field";
import { t } from "@/i18n";
import { CheckRow, Form, Modal, SelectField, SwitchRow } from "../components/form";
import { EditDelete, Loaded, Row, RowText, rowsClass } from "../components/layout";
import { kinds } from "../components/measures";
import { SettingsPage } from "../settings-page";
import { NotificationsSkeleton } from "../skeletons";

const reminders = [60, 240, 1440, 2880, 10080];

function reminderLabel(minutes: number) {
  if (minutes % 1440 === 0) return t("settings.notifications.days", { count: minutes / 1440 });
  if (minutes % 60 === 0) return t("settings.notifications.hours", { count: minutes / 60 });
  return t("settings.notifications.minutes", { count: minutes });
}

export default function NotificationsRoute() {
  const settings = useNotificationSettings();
  return (
    <SettingsPage title={t("settings.page.notifications")}>
      <Loaded query={settings} skeleton={<NotificationsSkeleton />}>
        {(data) => (
          <>
            <Personal settings={data} />
            <PerWorkspace settings={data} />
          </>
        )}
      </Loaded>
    </SettingsPage>
  );
}

function Personal({ settings }: { settings: NotificationSettings }) {
  const save = useSaveNotificationSettings();
  const email = useInstance().data?.email ?? false;
  const minutes = [...new Set([...reminders, settings.due_reminder_minutes])].sort((a, b) => a - b);

  return (
    <Section title={t("settings.notifications.kinds")}>
      <FieldGroup>
        <FieldSet className="gap-2">
          <FieldLegend className="sr-only">{t("settings.notifications.kinds")}</FieldLegend>
          {kinds.map((kind) => (
            <CheckRow
              key={kind}
              label={t(`settings.notifications.kind.${kind}`)}
              checked={settings.kinds.includes(kind)}
              disabled={save.isPending}
              onChange={(on) =>
                save.mutate({
                  kinds: on
                    ? [...settings.kinds, kind]
                    : settings.kinds.filter((item) => item !== kind),
                })
              }
            />
          ))}
        </FieldSet>
        <SwitchRow
          label={t("settings.notifications.email")}
          description={email ? undefined : t("settings.notifications.noEmail")}
          checked={settings.email}
          disabled={!email || save.isPending}
          onChange={(on) => save.mutate({ email: on })}
        />
        <SelectField
          label={t("settings.notifications.reminder")}
          value={String(settings.due_reminder_minutes)}
          options={minutes.map((value) => ({ value: String(value), label: reminderLabel(value) }))}
          onChange={(value) => save.mutate({ due_reminder_minutes: Number(value) })}
        />
        <FormError error={save.error} />
      </FieldGroup>
    </Section>
  );
}

function PerWorkspace({ settings }: { settings: NotificationSettings }) {
  const workspaces = useWorkspaces().data ?? [];
  const [editing, setEditing] = useState<Workspace | null>(null);
  const ruleOf = (id: string) => settings.workspaces.find((rule) => rule.workspace_id === id);
  if (workspaces.length === 0) return null;

  return (
    <Section title={t("settings.notifications.perWorkspace")}>
      <ul className={rowsClass}>
        {workspaces.map((workspace) => {
          const rule = ruleOf(workspace.id);
          const state = !rule ? "usesDefault" : rule.enabled ? "custom" : "silenced";
          return (
            <Row key={workspace.id}>
              <RowText title={workspace.name} meta={t(`settings.notifications.${state}`)} />
              <EditDelete name={workspace.name} onEdit={() => setEditing(workspace)} />
            </Row>
          );
        })}
      </ul>
      <Modal
        open={editing !== null}
        onOpenChange={() => setEditing(null)}
        title={editing?.name ?? ""}
      >
        {editing && (
          <RuleForm
            workspaceId={editing.id}
            rule={ruleOf(editing.id)}
            personalEmail={settings.email}
            onDone={() => setEditing(null)}
          />
        )}
      </Modal>
    </Section>
  );
}

function RuleForm({
  workspaceId,
  rule,
  personalEmail,
  onDone,
}: {
  workspaceId: string;
  rule: NotificationRule | undefined;
  /** A new rule starts with what applied until now. */
  personalEmail: boolean;
  onDone: () => void;
}) {
  const save = useSaveNotificationRule(workspaceId);
  const canMail = useInstance().data?.email ?? false;
  const projects = useProjects(workspaceId).data ?? [];
  const [enabled, setEnabled] = useState(rule?.enabled ?? true);
  const [email, setEmail] = useState(rule?.email ?? personalEmail);
  const [chosen, setChosen] = useState<string[] | null>(rule?.project_ids ?? null);

  return (
    <Form
      onSubmit={async () => {
        await save.mutateAsync({ enabled, email, project_ids: chosen });
        onDone();
      }}
      submitLabel={t("common.save")}
      pending={save.isPending}
      error={save.error}
      disabled={enabled && chosen?.length === 0}
    >
      <CheckRow
        label={t("settings.notifications.enabled")}
        checked={enabled}
        onChange={setEnabled}
      />
      {enabled && (
        <>
          <CheckRow
            label={t("settings.notifications.ruleEmail")}
            description={canMail ? undefined : t("settings.notifications.noEmail")}
            checked={email}
            disabled={!canMail}
            onChange={setEmail}
          />
          <CheckRow
            label={t("settings.notifications.allProjects")}
            checked={chosen === null}
            onChange={(all) => setChosen(all ? null : [])}
          />
          {chosen?.length === 0 && (
            <p className="text-muted-foreground">{t("settings.notifications.chooseProject")}</p>
          )}
          {chosen &&
            projects.map((project) => (
              <CheckRow
                key={project.id}
                label={project.name}
                checked={chosen.includes(project.id)}
                onChange={(on) =>
                  setChosen(on ? [...chosen, project.id] : chosen.filter((id) => id !== project.id))
                }
              />
            ))}
        </>
      )}
      {rule && (
        <Button
          type="button"
          variant="outline"
          pending={save.isPending && save.variables === null}
          className="justify-self-start"
          onClick={() => save.mutate(null, { onSuccess: onDone })}
        >
          {t("settings.notifications.useDefault")}
        </Button>
      )}
    </Form>
  );
}
