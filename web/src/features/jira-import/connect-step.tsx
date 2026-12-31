import { FolderKanban, RefreshCw, Trash2 } from "lucide-react";
import { useId, useState } from "react";
import { toast } from "sonner";
import {
  useConnectImport,
  useImportSourceProjects,
  useStartImportCheck,
  useUpdateImportToken,
} from "@/api/imports";
import type {
  ImportConnection,
  ImportRun,
  ImportSourceKind,
  ImportSourceProject,
} from "@/api/types";
import { LabeledChoice } from "@/components/choice";
import { EmptyState } from "@/components/empty-state";
import { ErrorState, FormError } from "@/components/error-state";
import { Section } from "@/components/layout";
import { TextField } from "@/components/text-field";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Field, FieldDescription, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { RowsSkeleton } from "@/features/settings/skeletons";
import { t } from "@/i18n";
import { jiraErrorMessages } from "./format";

export function ConnectForm({
  workspaceId,
  onConnected,
}: {
  workspaceId: string;
  onConnected: (connection: ImportConnection) => void;
}) {
  const [kind, setKind] = useState<ImportSourceKind>("jira_cloud");
  const [address, setAddress] = useState("");
  const [account, setAccount] = useState("");
  const [token, setToken] = useState("");
  const connect = useConnectImport(workspaceId);

  const isCloud = kind === "jira_cloud";
  const canSubmit =
    address.trim() !== "" && token.trim() !== "" && (!isCloud || account.trim() !== "");

  return (
    <Section title={t("imports.jira.connect.title")} description={t("imports.jira.connect.hint")}>
      <form
        className="mt-2 grid grid-cols-1 gap-4"
        onSubmit={(event) => {
          event.preventDefault();
          const trimmedToken = token.trim();
          if (!canSubmit || !trimmedToken) return;
          connect.mutate(
            {
              kind,
              address: address.trim(),
              account: isCloud ? account.trim() : "",
              token: trimmedToken,
            },
            {
              onSuccess: (connection) => {
                setToken("");
                onConnected(connection);
              },
            },
          );
        }}
      >
        <LabeledChoice<ImportSourceKind>
          label={t("imports.jira.connect.kind")}
          value={kind}
          onChange={(next) => {
            setKind(next);
            connect.reset();
          }}
          options={[
            { value: "jira_cloud", label: t("imports.jira.connect.kind.jira_cloud") },
            { value: "jira_server", label: t("imports.jira.connect.kind.jira_server") },
          ]}
        />
        <TextField
          label={t("imports.jira.connect.address")}
          description={t("imports.jira.connect.addressHint")}
          placeholder={t(
            isCloud
              ? "imports.jira.connect.addressPlaceholder.cloud"
              : "imports.jira.connect.addressPlaceholder.server",
          )}
          type="url"
          value={address}
          autoComplete="off"
          required
          onChange={(event) => setAddress(event.target.value)}
        />
        {isCloud && (
          <TextField
            label={t("imports.jira.connect.account")}
            description={t("imports.jira.connect.accountHint")}
            type="email"
            placeholder="you@example.com"
            value={account}
            autoComplete="off"
            required
            onChange={(event) => setAccount(event.target.value)}
          />
        )}
        <TextField
          label={t(
            isCloud
              ? "imports.jira.connect.tokenLabel.cloud"
              : "imports.jira.connect.tokenLabel.server",
          )}
          description={t("imports.jira.connect.tokenHint")}
          type="password"
          value={token}
          autoComplete="new-password"
          required
          onChange={(event) => setToken(event.target.value)}
        />
        <FormError error={connect.error} messages={jiraErrorMessages(connect.error)} />
        <Button
          type="submit"
          className="justify-self-start"
          pending={connect.isPending}
          disabled={!canSubmit}
        >
          {t("imports.jira.connect.submit")}
        </Button>
      </form>
    </Section>
  );
}

/** Always starts empty; clears immediately after saving so a token is never pre-filled. */
export function ReplaceTokenForm({
  workspaceId,
  connection,
  onSaved,
}: {
  workspaceId: string;
  connection: ImportConnection;
  onSaved?: (connection: ImportConnection) => void;
}) {
  const [token, setToken] = useState("");
  const update = useUpdateImportToken(workspaceId);
  return (
    <Section
      title={t("imports.jira.replaceToken.title")}
      description={t("imports.jira.replaceToken.hint", { address: connection.address })}
      level={3}
    >
      <form
        className="mt-2 grid grid-cols-1 gap-4"
        onSubmit={(event) => {
          event.preventDefault();
          const trimmed = token.trim();
          if (!trimmed) return;
          update.mutate(
            { connectionId: connection.id, token: trimmed },
            {
              onSuccess: (updated) => {
                setToken("");
                toast.success(t("imports.jira.replaceToken.saved"));
                onSaved?.(updated);
              },
            },
          );
        }}
      >
        <TextField
          label={t("imports.jira.connect.token")}
          description={t("imports.jira.connect.tokenHint")}
          type="password"
          value={token}
          autoComplete="new-password"
          required
          onChange={(event) => setToken(event.target.value)}
        />
        <FormError error={update.error} messages={jiraErrorMessages(update.error)} />
        <Button
          type="submit"
          className="justify-self-start"
          pending={update.isPending}
          disabled={token.trim() === ""}
        >
          {t("imports.jira.replaceToken.submit")}
        </Button>
      </form>
    </Section>
  );
}

export function ProjectsStep({
  workspaceId,
  connection,
  onChecked,
  onRemoveConnection,
}: {
  workspaceId: string;
  connection: ImportConnection;
  onChecked: (run: ImportRun) => void;
  onRemoveConnection: () => void;
}) {
  const projects = useImportSourceProjects(connection.id, connection.has_token);
  const startCheck = useStartImportCheck(workspaceId);
  const [targetKeys, setTargetKeys] = useState<Record<string, string>>({});
  const [checkingKey, setCheckingKey] = useState<string | null>(null);

  const keyFor = (project: ImportSourceProject) =>
    targetKeys[project.key] ?? (project.key_valid ? project.key : project.suggested_key);

  const runCheck = (project: ImportSourceProject) => {
    const targetKey = keyFor(project).trim().toUpperCase();
    setCheckingKey(project.key);
    startCheck.mutate(
      {
        connectionId: connection.id,
        input: {
          source_key: project.key,
          target_key: targetKey || undefined,
          outside: true,
        },
      },
      {
        onSettled: () => setCheckingKey(null),
        onSuccess: onChecked,
      },
    );
  };

  return (
    <div className="grid grid-cols-1 gap-8">
      <Section
        title={t("imports.jira.projects.title")}
        description={`${connection.address}${connection.account ? ` · ${connection.account}` : ""} — ${t("imports.jira.projects.hint")}`}
      >
        <div className="flex flex-wrap items-center gap-2">
          {connection.has_token && (
            <Button
              variant="outline"
              size="sm"
              onClick={() => void projects.refetch()}
              disabled={projects.isFetching}
            >
              <RefreshCw aria-hidden="true" />
              {t("imports.jira.projects.refresh")}
            </Button>
          )}
          <Button variant="outline" size="sm" onClick={onRemoveConnection}>
            <Trash2 aria-hidden="true" />
            {t("imports.jira.removeConnection")}
          </Button>
        </div>
        {!connection.has_token && (
          <ReplaceTokenForm workspaceId={workspaceId} connection={connection} />
        )}
        {connection.has_token && projects.isPending && <RowsSkeleton two rows={3} icons={0} />}
        {connection.has_token && projects.isError && (
          <div className="grid grid-cols-1 gap-6">
            <ErrorState
              error={projects.error}
              messages={jiraErrorMessages(projects.error)}
              onRetry={() => void projects.refetch()}
            />
            <ReplaceTokenForm workspaceId={workspaceId} connection={connection} />
          </div>
        )}
        {connection.has_token && projects.data && projects.data.length === 0 && (
          <EmptyState icon={FolderKanban} title={t("imports.jira.projects.empty")} />
        )}
        {connection.has_token && projects.data && projects.data.length > 0 && (
          <div className="grid grid-cols-1 gap-4">
            <FormError error={startCheck.error} messages={jiraErrorMessages(startCheck.error)} />
            <ul className="divide-y border-y">
              {projects.data.map((project) => {
                const value = keyFor(project);
                const issue =
                  !project.key_valid && project.key_issue
                    ? t(
                        project.key_issue === "taken"
                          ? "imports.jira.projects.keyIssue.taken"
                          : "imports.jira.projects.keyIssue.invalid",
                        { key: project.key, suggested: project.suggested_key },
                      )
                    : undefined;
                return (
                  <li key={project.id} className="grid min-w-0 grid-cols-1 gap-3 py-4">
                    <div className="flex min-w-0 flex-wrap items-center gap-2">
                      <span className="font-medium break-words">
                        {project.key} · {project.name}
                      </span>
                      {project.archived && (
                        <Badge variant="outline">{t("imports.jira.projects.archived")}</Badge>
                      )}
                    </div>
                    {project.description && (
                      <p className="text-muted-foreground text-sm break-words">
                        {project.description}
                      </p>
                    )}
                    {issue && <p className="text-sm text-[var(--tag-amber)]">{issue}</p>}
                    <ProjectKeyRow
                      value={value}
                      checking={checkingKey === project.key && startCheck.isPending}
                      disabled={startCheck.isPending}
                      onChange={(next) =>
                        setTargetKeys((prev) => ({
                          ...prev,
                          [project.key]: next,
                        }))
                      }
                      onCheck={() => runCheck(project)}
                    />
                  </li>
                );
              })}
            </ul>
          </div>
        )}
      </Section>
    </div>
  );
}

function ProjectKeyRow({
  value,
  checking,
  disabled,
  onChange,
  onCheck,
}: {
  value: string;
  checking: boolean;
  disabled: boolean;
  onChange: (value: string) => void;
  onCheck: () => void;
}) {
  const inputId = useId();
  const hintId = `${inputId}-hint`;
  return (
    <Field className="min-w-0">
      <FieldLabel htmlFor={inputId}>{t("imports.jira.projects.targetKey")}</FieldLabel>
      <div className="grid min-w-0 grid-cols-1 gap-3 @xl:grid-cols-[minmax(0,1fr)_auto] @xl:items-center">
        <Input
          id={inputId}
          aria-describedby={hintId}
          value={value}
          maxLength={10}
          onChange={(event) => onChange(event.target.value.toUpperCase())}
        />
        <Button pending={checking} disabled={disabled} onClick={onCheck}>
          {t("imports.jira.projects.check")}
        </Button>
      </div>
      <FieldDescription id={hintId}>{t("imports.jira.projects.targetKeyHint")}</FieldDescription>
    </Field>
  );
}
