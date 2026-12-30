import { useQueries, useQueryClient } from "@tanstack/react-query";
import { useRef, useState } from "react";
import { adminSettingsQuery, useAdminSettings, useSaveAdminSettings } from "@/api/admin";
import { useInstance, useProviderText } from "@/api/instance";
import { canWriteProject, projectsQuery } from "@/api/projects";
import type { AdminSettings, WorkspaceCreation } from "@/api/types";
import { useWorkspaces } from "@/api/workspaces";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { FormError } from "@/components/error-state";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import { FieldGroup } from "@/components/ui/field";
import { t, translateDetail } from "@/i18n";
import { CheckRow, Form, SelectField } from "../components/form";
import { Loaded } from "../components/layout";
import { SettingsPage } from "../settings-page";
import { InstanceSkeleton } from "../skeletons";

const minJobStepsDays = 1;
const maxJobStepsDays = 3650;

function parseJobStepsDays(raw: string): number | null {
  const trimmed = raw.trim();
  if (!/^\d+$/.test(trimmed)) return null;
  const parsed = Number(trimmed);
  if (!Number.isSafeInteger(parsed) || parsed < minJobStepsDays || parsed > maxJobStepsDays) {
    return null;
  }
  return parsed;
}

export default function AdminSettingsRoute() {
  const settings = useAdminSettings();
  return (
    <SettingsPage title={t("settings.page.settings")}>
      <Loaded query={settings} skeleton={<InstanceSkeleton />}>
        {(data) => <Fields settings={data} />}
      </Loaded>
    </SettingsPage>
  );
}

function Fields({ settings }: { settings: AdminSettings }) {
  const queryClient = useQueryClient();
  const save = useSaveAdminSettings();
  const reenable = useSaveAdminSettings();
  const email = useInstance().data?.email ?? false;
  const textOf = useProviderText();
  const workspaces = useWorkspaces().data ?? [];
  const projectLists = useQueries({
    queries: workspaces.map((workspace) => projectsQuery(workspace.id)),
  });
  const [base, setBase] = useState(settings);
  const [draft, setDraft] = useState(settings);
  const [jobStepsText, setJobStepsText] = useState(String(settings.job_steps_days));
  const [jobStepsError, setJobStepsError] = useState<string>();
  const [checking, setChecking] = useState(false);
  const [checkError, setCheckError] = useState<unknown>(null);
  const [confirm, setConfirm] = useState<{ days: number; before: number } | null>(null);
  const jobStepsRef = useRef<HTMLInputElement>(null);
  const jobStepsDirtyRef = useRef(false);
  const savingConfirmRef = useRef(false);
  const confirmWait = useRef<((saved: boolean) => void) | null>(null);
  const change = (next: Partial<AdminSettings>) => {
    save.reset();
    reenable.reset();
    setCheckError(null);
    setDraft({ ...draft, ...next });
  };

  const projectOptions = [{ value: "", label: t("settings.instance.reportsNone") }];
  const seenProjects = new Set<string>();
  workspaces.forEach((workspace, index) => {
    for (const project of projectLists[index]?.data ?? []) {
      if (!canWriteProject(project)) continue;
      seenProjects.add(project.id);
      const name = `${project.name} (${project.key})`;
      projectOptions.push({
        value: project.id,
        label: workspaces.length > 1 ? `${workspace.name} / ${name}` : name,
      });
    }
  });
  if (draft.reports_project_id && !seenProjects.has(draft.reports_project_id)) {
    const isCurrentOff =
      draft.reports_project_id === base.reports_project_id && !base.reports_enabled;
    projectOptions.push({
      value: draft.reports_project_id,
      label: t(
        isCurrentOff ? "settings.instance.reportsCurrentOff" : "settings.instance.reportsCurrent",
      ),
    });
  }

  const isUnchangedOff =
    draft.reports_project_id === base.reports_project_id &&
    base.reports_project_id !== "" &&
    !base.reports_enabled;
  const reportsReason =
    isUnchangedOff && base.reports_reason
      ? (translateDetail(base.reports_reason) ?? base.reports_reason)
      : undefined;
  const canReenableReports = isUnchangedOff && seenProjects.has(base.reports_project_id);

  const reenableReports = async () => {
    save.reset();
    setCheckError(null);
    try {
      const saved = await reenable.mutateAsync({
        reports_project_id: base.reports_project_id,
      });
      const nextFields = {
        reports_project_id: saved.reports_project_id,
        reports_enabled: saved.reports_enabled,
        reports_reason: saved.reports_reason,
        job_steps_days: saved.job_steps_days,
      };
      setBase((prev) => ({ ...prev, ...nextFields }));
      setDraft((prev) => ({ ...prev, ...nextFields }));
      if (!jobStepsDirtyRef.current) {
        setJobStepsText(String(saved.job_steps_days));
      }
    } catch {
      // FormError shows the failure beside the button.
    }
  };

  const persist = async (parsedDays: number, sendJobSteps: boolean) => {
    const {
      reports_enabled: _enabled,
      reports_reason: _reason,
      reports_project_id,
      job_steps_days: _jobStepsDays,
      ...rest
    } = draft;
    const saved = await save.mutateAsync({
      ...rest,
      ...(reports_project_id !== base.reports_project_id ? { reports_project_id } : {}),
      ...(sendJobSteps ? { job_steps_days: parsedDays } : {}),
    });
    setBase(saved);
    setDraft(saved);
    setJobStepsText(String(saved.job_steps_days));
    jobStepsDirtyRef.current = false;
    setJobStepsError(undefined);
    return saved;
  };

  const submit = async () => {
    reenable.reset();
    save.reset();
    setCheckError(null);
    const parsedDays = parseJobStepsDays(jobStepsText);
    if (parsedDays === null) {
      setJobStepsError(t("settings.instance.jobStepsDaysInvalid"));
      jobStepsRef.current?.focus();
      return false;
    }
    setJobStepsError(undefined);
    if (parsedDays !== base.job_steps_days) {
      setChecking(true);
      let current: AdminSettings;
      try {
        current = await queryClient.fetchQuery({
          ...adminSettingsQuery,
          staleTime: 0,
          retry: false,
        });
      } catch (failure) {
        setCheckError(failure);
        return false;
      } finally {
        setChecking(false);
      }
      if (parsedDays < current.job_steps_days) {
        return new Promise<boolean>((resolve) => {
          confirmWait.current = resolve;
          setConfirm({ days: parsedDays, before: current.job_steps_days });
        });
      }
      await persist(parsedDays, parsedDays !== current.job_steps_days);
      return true;
    }
    await persist(parsedDays, false);
    return true;
  };

  const closeConfirm = (open: boolean) => {
    if (open) return;
    // Allow onDone to close after success (confirmWait.current is already null)
    // even if its closure still sees save.isPending as true.
    if (confirmWait.current && (savingConfirmRef.current || save.isPending)) return;
    setConfirm(null);
    if (confirmWait.current) {
      save.reset();
      confirmWait.current(false);
      confirmWait.current = null;
    }
  };

  const confirmShorten = async () => {
    if (confirm === null) return;
    savingConfirmRef.current = true;
    try {
      await persist(confirm.days, true);
      confirmWait.current?.(true);
      confirmWait.current = null;
    } finally {
      savingConfirmRef.current = false;
    }
  };

  return (
    <>
      <Form
        inline
        noValidate
        onSubmit={submit}
        submitLabel={t("settings.instance.save")}
        pending={checking || save.isPending}
        disabled={reenable.isPending}
        error={confirm === null ? (checkError ?? save.error) : null}
      >
        <FieldGroup>
          <TextField
            label={t("settings.instance.name")}
            description={t("settings.instance.nameHint")}
            maxLength={80}
            value={draft.name}
            onChange={(event) => change({ name: event.target.value })}
          />
          <CheckRow
            label={t("settings.instance.openSignUp")}
            checked={draft.registration === "open"}
            onChange={(open) => change({ registration: open ? "open" : "closed" })}
          />
          <CheckRow
            label={t("settings.instance.google")}
            description={t("settings.instance.providerHint")}
            checked={draft.google}
            onChange={(google) => change({ google })}
          />
          <CheckRow
            label={t("settings.instance.github")}
            description={t("settings.instance.providerHint")}
            checked={draft.github}
            onChange={(github) => change({ github })}
          />
          <CheckRow
            label={textOf("settings.instance.oidc", "oidc")}
            description={t("settings.instance.oidcHint")}
            checked={draft.oidc}
            onChange={(oidc) => change({ oidc })}
          />
          {draft.oidc && (
            <CheckRow
              label={textOf("settings.instance.oidcJoin", "oidc")}
              description={t("settings.instance.oidcJoinHint")}
              checked={draft.oidc_join}
              onChange={(oidc_join) => change({ oidc_join })}
            />
          )}
          <CheckRow
            label={t("settings.instance.verify")}
            description={email ? undefined : t("settings.notifications.noEmail")}
            disabled={!email && !draft.require_email_verification}
            checked={draft.require_email_verification}
            onChange={(require_email_verification) => change({ require_email_verification })}
          />
          <SelectField
            label={t("settings.instance.creation")}
            value={draft.workspace_creation}
            options={(["everyone", "admins"] as const).map((value) => ({
              value,
              label: t(`settings.instance.${value}`),
            }))}
            onChange={(value) => change({ workspace_creation: value as WorkspaceCreation })}
          />
          <CheckRow
            label={t("settings.instance.versionCheck")}
            description={t("settings.instance.versionCheckHint")}
            checked={draft.version_check}
            onChange={(version_check) => change({ version_check })}
          />
          <TextField
            ref={jobStepsRef}
            label={t("settings.instance.jobStepsDays")}
            description={t("settings.instance.jobStepsDaysHint")}
            type="number"
            inputMode="numeric"
            min={minJobStepsDays}
            max={maxJobStepsDays}
            step={1}
            value={jobStepsText}
            error={jobStepsError}
            className="tabular-nums"
            onChange={(event) => {
              save.reset();
              reenable.reset();
              setCheckError(null);
              setJobStepsError(undefined);
              jobStepsDirtyRef.current = event.target.value !== String(base.job_steps_days);
              setJobStepsText(event.target.value);
            }}
          />
          <div className="grid gap-2">
            <SelectField
              label={t("settings.instance.reportsProject")}
              description={
                <>
                  {t("settings.instance.reportsProjectHint")}
                  {reportsReason && (
                    <span className="mt-1 block text-destructive">{reportsReason}</span>
                  )}
                </>
              }
              value={draft.reports_project_id}
              options={projectOptions}
              onChange={(value) => change({ reports_project_id: value })}
            />
            {canReenableReports && (
              <div className="flex flex-col items-start gap-2">
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  pending={reenable.isPending}
                  disabled={checking || save.isPending}
                  onClick={() => void reenableReports()}
                >
                  {t("settings.instance.reportsReenable")}
                </Button>
                <FormError error={reenable.error} />
              </div>
            )}
            {reenable.isSuccess && base.reports_enabled && (
              <p role="status" className="text-muted-foreground text-sm">
                {t("settings.instance.reportsReenabled")}
              </p>
            )}
          </div>
        </FieldGroup>
        {save.isSuccess && <p role="status">{t("settings.saved")}</p>}
      </Form>
      {confirm !== null && (
        <ConfirmDialog
          open
          onOpenChange={closeConfirm}
          title={t("settings.instance.jobStepsDaysConfirmTitle", { count: confirm.days })}
          description={t("settings.instance.jobStepsDaysConfirmBody", {
            before: confirm.before,
            count: confirm.days,
          })}
          confirmLabel={t("settings.instance.jobStepsDaysConfirm")}
          onConfirm={confirmShorten}
        />
      )}
    </>
  );
}
