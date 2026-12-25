import { Link } from "@tanstack/react-router";
import { useState } from "react";
import { useProjectRepos } from "@/api/git";
import { useUpdateIssue } from "@/api/issues";
import { useAddProjectLeakAllow } from "@/api/runners";
import type { AgentJob } from "@/api/types";
import { Choice } from "@/components/choice";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { TextField } from "@/components/text-field";
import { Form, Modal } from "@/features/settings/components/form";
import { t } from "@/i18n";
import { errorMessage } from "@/lib/errors";
import { cn } from "@/lib/utils";

/** Quick modal to allow a repository-relative path or glob through the commit secret guard. */
export function AllowPathDialog({
  open,
  onOpenChange,
  projectId,
  onAllowed,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  projectId: string;
  onAllowed?: () => void;
}) {
  const add = useAddProjectLeakAllow(projectId);
  const [pattern, setPattern] = useState("");
  const [error, setError] = useState<string | null>(null);

  return (
    <Modal
      open={open}
      onOpenChange={(next) => {
        if (!next) {
          setPattern("");
          setError(null);
        }
        onOpenChange(next);
      }}
      title={t("agents.project.leakAllows.title")}
    >
      <Form
        submitLabel={t("agents.project.leakAllows.add")}
        pending={add.isPending}
        disabled={!pattern.trim()}
        onSubmit={async () => {
          setError(null);
          try {
            await add.mutateAsync(pattern.trim());
            setPattern("");
            onAllowed?.();
            onOpenChange(false);
          } catch (err) {
            setError(errorMessage(err));
          }
        }}
      >
        <TextField
          label={t("agents.project.leakAllows.pattern")}
          description={t("agents.project.leakAllows.hint")}
          placeholder={t("agents.project.leakAllows.placeholder")}
          value={pattern}
          onChange={(event) => setPattern(event.target.value)}
          className="font-mono text-[12.5px]"
        />
        {error && <p className="text-[var(--tag-red)] text-xs">{error}</p>}
      </Form>
    </Modal>
  );
}

/** Quick modal to choose which repository an issue uses (or explicitly none). */
export function ChooseRepoDialog({
  open,
  onOpenChange,
  projectId,
  issueId,
  currentRepoId,
  currentRepoNone,
  onSaved,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  projectId: string;
  issueId: string;
  currentRepoId?: string | null;
  currentRepoNone?: boolean;
  onSaved?: () => void;
}) {
  const reposQuery = useProjectRepos(projectId);
  const update = useUpdateIssue();
  const [choice, setChoice] = useState<string>(
    currentRepoNone ? "__none__" : (currentRepoId ?? "__none__"),
  );
  const [error, setError] = useState<string | null>(null);

  const repos = reposQuery.data ?? [];
  const options = [
    ...repos.map((r) => ({ value: r.repo_id, label: r.name })),
    { value: "__none__", label: t("agents.run.wait.repoNone") },
  ];

  return (
    <Modal open={open} onOpenChange={onOpenChange} title={t("agents.run.wait.chooseRepo")}>
      <Form
        submitLabel={t("settings.save")}
        pending={update.isPending}
        onSubmit={async () => {
          setError(null);
          try {
            if (choice === "__none__") {
              await update.mutateAsync({ id: issueId, repo_none: true });
            } else {
              await update.mutateAsync({ id: issueId, repo_id: choice, repo_none: false });
            }
            onSaved?.();
            onOpenChange(false);
          } catch (err) {
            setError(errorMessage(err));
          }
        }}
      >
        <div className="grid gap-1.5">
          <span className="font-medium text-sm">{t("issues.field.repo")}</span>
          <Choice
            label={t("issues.field.repo")}
            value={choice}
            options={options}
            className="w-full"
            onChange={setChoice}
          />
        </div>
        {error && <p className="text-[var(--tag-red)] text-xs">{error}</p>}
      </Form>
    </Modal>
  );
}

/** Confirmation before retrying a job on a fresh session and numbered branch. */
export function FreshRetryDialog({
  open,
  onOpenChange,
  issueKey,
  onConfirm,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  issueKey: string;
  onConfirm: () => Promise<unknown>;
}) {
  return (
    <ConfirmDialog
      open={open}
      onOpenChange={onOpenChange}
      title={t("agents.composer.retryFreshTitle", { key: issueKey })}
      description={t("agents.composer.retryFreshDescription", { key: issueKey })}
      confirmLabel={t("agents.composer.retryFresh")}
      onConfirm={onConfirm}
    />
  );
}

/** Single calm repair link for dynamic runner/concurrency wait causes. */
export function WaitCauseAction({
  job,
  slug,
  projectKey,
  className,
}: {
  job: Pick<AgentJob, "wait_cause" | "runner_id" | "agent_id" | "program">;
  slug: string;
  projectKey: string;
  className?: string;
}) {
  const linkClass = cn(
    "shrink-0 text-foreground underline decoration-foreground/30 underline-offset-4 hover:decoration-foreground",
    className,
  );
  switch (job.wait_cause) {
    case "runner_full":
      return (
        <Link
          to="/settings/runners"
          hash={job.runner_id ? `runner-${job.runner_id}-max-jobs` : undefined}
          className={linkClass}
        >
          {t("agents.run.wait.action.runnerFull")}
        </Link>
      );
    case "quiet_hours":
      return (
        <Link
          to="/settings/runners"
          hash={job.runner_id ? `runner-${job.runner_id}-quiet-hours` : undefined}
          className={linkClass}
        >
          {t("agents.run.wait.action.quietHours")}
        </Link>
      );
    case "runner_paused":
    case "runner_away":
      return (
        <Link
          to="/settings/runners"
          hash={job.runner_id ? `runner-${job.runner_id}` : undefined}
          className={linkClass}
        >
          {t(
            job.wait_cause === "runner_paused"
              ? "agents.run.wait.action.runnerPaused"
              : "agents.run.wait.action.runnerAway",
          )}
        </Link>
      );
    case "signed_out":
      return (
        <Link
          to="/settings/runners"
          search={
            {
              signIn: job.program,
              runner: job.runner_id ?? undefined,
              back: `/w/${slug}/p/${projectKey}/agents`,
            } as never
          }
          className={linkClass}
        >
          {t("agents.run.wait.action.signedOut")}
        </Link>
      );
    case "agent_full":
      if (!job.agent_id) return null;
      return (
        <Link
          to="/w/$slug/p/$projectKey/agents"
          params={{ slug, projectKey }}
          search={{ view: "list", agent: job.agent_id, tab: "settings" }}
          className={linkClass}
        >
          {t("agents.run.wait.action.agentFull")}
        </Link>
      );
    case "project_full":
      return (
        <Link
          to="/settings/w/$slug/p/$projectKey/agents"
          params={{ slug, projectKey }}
          hash="project-agents-at-once"
          className={linkClass}
        >
          {t("agents.run.wait.action.projectFull")}
        </Link>
      );
    default:
      return null;
  }
}
