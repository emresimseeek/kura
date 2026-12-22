import { Link } from "@tanstack/react-router";
import { CircleAlert, ExternalLink, GitBranch, History, RefreshCw, Trash2 } from "lucide-react";
import { type ReactNode, useState } from "react";
import {
  useDisconnectRepo,
  useGitAccounts,
  useProjectRepos,
  useReadRepo,
  useUpdateRepo,
} from "@/api/git";
import type { ProjectRepo, ReleaseSource, RepoChange } from "@/api/types";
import { canManageWorkspace } from "@/api/workspaces";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { EmptyState } from "@/components/empty-state";
import { Section } from "@/components/layout";
import { RelativeTime } from "@/components/relative-time";
import { RowMenu } from "@/components/row-menu";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import { DropdownMenuItem, DropdownMenuSeparator } from "@/components/ui/dropdown-menu";
import { FieldGroup } from "@/components/ui/field";
import { useProject, useWorkspace } from "@/features/shell";
import { t, translateDetail } from "@/i18n";
import { formatRelative } from "@/lib/format";
import { Form, Modal, SelectField, SwitchRow } from "../components/form";
import { Facts, Loaded } from "../components/layout";
import { ConnectRepoForm, useStatusOptions } from "../git/connect-repo";
import { useManage } from "../project/use-manage";
import { SettingsPage } from "../settings-page";
import { RepoSkeleton } from "../skeletons";

export default function ProjectCodeRoute() {
  const workspace = useWorkspace();
  const project = useProject();
  const { manage, notice } = useManage();
  // The list of repositories can have names that somebody who only leads the project does not know.
  const chooses = manage && canManageWorkspace(workspace);
  const repos = useProjectRepos(project.id);
  const accounts = useGitAccounts(workspace.id, chooses);
  // An app can do more than a token, so it is offered first.
  const usable = (accounts.data ?? [])
    .filter((account) => account.state === "ok")
    .sort((a, b) => a.kind.localeCompare(b.kind));
  const [choosing, setChoosing] = useState(false);
  const choose = () => setChoosing(true);
  const offered = chooses && usable.length > 0;
  const loading = chooses && accounts.isPending;

  return (
    <SettingsPage
      title={t("settings.page.code")}
      description={notice}
      actions={offered && <Button onClick={choose}>{t("git.repo.connect")}</Button>}
    >
      <Loaded
        query={{ ...repos, data: loading ? undefined : repos.data }}
        skeleton={<RepoSkeleton />}
      >
        {(data) =>
          data.length > 0 ? (
            data.map((repo) => (
              <Repo
                key={repo.id}
                repo={repo}
                giver={data.find((other) => other.follows_releases && other.id !== repo.id)?.name}
                onAgain={offered ? choose : undefined}
              />
            ))
          ) : (
            <EmptyState
              icon={GitBranch}
              title={t("git.repo.empty")}
              description={
                chooses && !offered
                  ? t("git.repo.noAccount")
                  : manage && !chooses
                    ? t("git.repo.ask")
                    : t("git.repo.emptyHint")
              }
              action={
                offered ? (
                  <Button variant="outline" onClick={choose}>
                    {t("git.repo.connect")}
                  </Button>
                ) : (
                  chooses && (
                    <Button variant="outline" asChild>
                      <Link to="/settings/w/$slug/github" params={{ slug: workspace.slug }}>
                        {t("git.repo.toWorkspace")}
                      </Link>
                    </Button>
                  )
                )
              }
            />
          )
        }
      </Loaded>
      <Modal open={choosing} onOpenChange={setChoosing} title={t("git.repo.connect")}>
        <ConnectRepoForm
          accounts={usable}
          repos={repos.data ?? []}
          onDone={() => setChoosing(false)}
        />
      </Modal>
    </SettingsPage>
  );
}

/** Why nothing new comes from a repository, or undefined. */
function troubleOf(repo: ProjectRepo): string | undefined {
  if (repo.account_state === null) return t("git.repo.trouble.gone");
  if (repo.account_state !== "ok") return t("git.repo.trouble.account");
  if (repo.state === "no_access") return t("git.repo.trouble.noAccess");
  if (repo.failing_since !== null) {
    return t("git.repo.trouble.failing", { when: formatRelative(repo.failing_since) });
  }
  // The round worked, but not all of it.
  if (repo.last_error) return translateDetail(repo.last_error) ?? repo.last_error;
}

function pastOf({ past, past_done: done, past_total: total }: ProjectRepo): string | undefined {
  if (past === "waiting" || (past === "running" && total === 0)) {
    return t("git.repo.past.waiting");
  }
  if (past === "running") return t("git.repo.past.running", { done, total });
}

function buildOf(repo: ProjectRepo): ReactNode {
  if (repo.account_kind === "token") return t("git.repo.build.appOnly");
  if (repo.build_state === null) return t("git.repo.build.none");
  const text = t(`git.repo.build.${repo.build_state}`);
  const className = repo.build_state === "failed" ? "text-destructive" : undefined;
  if (!repo.build_url) return <span className={className}>{text}</span>;
  return (
    <a
      href={repo.build_url}
      target="_blank"
      rel="noreferrer"
      className={`rounded-sm underline underline-offset-2 outline-none focus-visible:ring-2 focus-visible:ring-ring ${className ?? ""}`}
    >
      {text}
    </a>
  );
}

function Repo({
  repo,
  giver,
  onAgain,
}: {
  repo: ProjectRepo;
  /** The other repository that the releases come from. */
  giver?: string;
  onAgain?: () => void;
}) {
  const workspace = useWorkspace();
  const project = useProject();
  const { manage } = useManage();
  const update = useUpdateRepo(project.id);
  const read = useReadRepo(project.id);
  const disconnect = useDisconnectRepo(workspace.id, project.id);
  const statuses = useStatusOptions();
  const [open, setOpen] = useState<"branch" | "past" | "disconnect" | null>(null);
  const close = () => setOpen(null);
  const { name, default_branch: main } = repo;
  const gone = repo.account_state === null;
  const trouble = troubleOf(repo);
  const past = pastOf(repo);
  const fixed = !manage || update.isPending;
  const change = (next: RepoChange) => update.mutate({ id: repo.id, ...next });

  return (
    <Section
      title={name}
      actions={
        manage && (
          <>
            {gone && onAgain && (
              <Button variant="outline" size="sm" onClick={onAgain}>
                {t("git.repo.again")}
              </Button>
            )}
            {repo.account_state === "ok" && (
              <Button
                variant="outline"
                size="sm"
                pending={read.isPending}
                onClick={() => read.mutate(repo)}
              >
                <RefreshCw aria-hidden="true" />
                {t("git.repo.look")}
              </Button>
            )}
            {repo.account_state !== "ok" && !(gone && onAgain) && canManageWorkspace(workspace) && (
              <Button variant="outline" size="sm" asChild>
                <Link to="/settings/w/$slug/github" params={{ slug: workspace.slug }}>
                  {t("git.repo.toWorkspace")}
                </Link>
              </Button>
            )}
            <RowMenu label={t("common.actionsFor", { name })} className="text-muted-foreground">
              <DropdownMenuItem asChild>
                <a href={repo.url} target="_blank" rel="noreferrer">
                  <ExternalLink aria-hidden="true" />
                  {t("git.repo.open")}
                </a>
              </DropdownMenuItem>
              {!gone && canManageWorkspace(workspace) && (
                <DropdownMenuItem onSelect={() => setOpen("branch")}>
                  <GitBranch aria-hidden="true" />
                  {t("git.repo.changeBranch")}
                </DropdownMenuItem>
              )}
              {!gone && repo.follows_releases && !past && (
                <DropdownMenuItem onSelect={() => setOpen("past")}>
                  <History aria-hidden="true" />
                  {t("git.repo.pastAgain")}
                </DropdownMenuItem>
              )}
              <DropdownMenuSeparator />
              <DropdownMenuItem variant="destructive" onSelect={() => setOpen("disconnect")}>
                <Trash2 aria-hidden="true" />
                {t("git.disconnect")}
              </DropdownMenuItem>
            </RowMenu>
          </>
        )
      }
    >
      <div className="grid gap-6">
        <div className="grid gap-2">
          {trouble && (
            <p role="status" className="flex items-start gap-1.5 text-destructive">
              <CircleAlert aria-hidden="true" className="mt-0.5 size-4 shrink-0" />
              {trouble}
            </p>
          )}
          <Facts
            items={[
              [
                t("git.repo.lastLook"),
                repo.read_at === null ? (
                  t("git.repo.never")
                ) : (
                  <RelativeTime key="read" value={repo.read_at} />
                ),
              ],
              ...(trouble
                ? []
                : ([
                    [
                      t("git.repo.news"),
                      t(
                        repo.messages && repo.last_message_at !== null
                          ? "git.repo.news.atOnce"
                          : "git.repo.news.slow",
                      ),
                    ],
                  ] as [string, ReactNode][])),
              [t("git.repo.branch"), repo.branch ?? t("git.repo.default", { name: main })],
              [t("git.repo.build"), buildOf(repo)],
              ...(past ? ([[t("git.repo.pastLabel"), past]] as [string, ReactNode][]) : []),
            ]}
          />
        </div>
        <SwitchRow
          label={t("git.repo.follow")}
          description={
            giver ? t("git.repo.followOther", { name: giver }) : t("git.repo.followHint")
          }
          checked={repo.follows_releases}
          disabled={fixed || gone || giver !== undefined}
          onChange={(follows_releases) => change({ follows_releases })}
        />
        <FieldGroup>
          {repo.follows_releases && (
            <SelectField
              label={t("git.repo.source")}
              value={repo.release_source}
              disabled={fixed || gone}
              options={(["releases", "tags"] as const).map((value) => ({
                value,
                label: t(`git.repo.source.${value}`),
              }))}
              onChange={(value) => change({ release_source: value as ReleaseSource })}
            />
          )}
          <SelectField
            label={t("git.repo.opened")}
            description={repo.opened_status_gone && t("git.repo.statusGone")}
            value={repo.opened_status_gone ? "" : (repo.opened_status_id ?? "")}
            disabled={fixed}
            options={statuses}
            onChange={(opened_status_id) => change({ opened_status_id })}
          />
          <SelectField
            label={t("git.repo.merged")}
            description={repo.merged_status_gone && t("git.repo.statusGone")}
            value={repo.merged_status_gone ? "" : (repo.merged_status_id ?? "")}
            disabled={fixed}
            options={statuses}
            onChange={(merged_status_id) => change({ merged_status_id })}
          />
        </FieldGroup>
      </div>
      <Modal open={open === "branch"} onOpenChange={close} title={t("git.repo.changeBranch")}>
        <BranchForm repo={repo} onDone={close} />
      </Modal>
      <ConfirmDialog
        open={open === "past"}
        onOpenChange={close}
        title={t("git.repo.pastAgain")}
        description={t("git.repo.pastAgainHint", { name })}
        confirmLabel={t("git.repo.past")}
        destructive={false}
        onConfirm={() => update.mutateAsync({ id: repo.id, take_past: true })}
      />
      <ConfirmDialog
        open={open === "disconnect"}
        onOpenChange={close}
        title={t("git.disconnectAccount", { name })}
        description={t("git.repo.disconnectHint")}
        confirmLabel={t("git.disconnect")}
        onConfirm={() => disconnect.mutateAsync(repo.id)}
      />
    </Section>
  );
}

function BranchForm({ repo, onDone }: { repo: ProjectRepo; onDone: () => void }) {
  const update = useUpdateRepo(repo.project_id);
  const [branch, setBranch] = useState(repo.branch ?? "");
  return (
    <Form
      onSubmit={async () => {
        await update.mutateAsync({ id: repo.id, branch: branch.trim() });
        onDone();
      }}
      submitLabel={t("git.repo.saveBranch")}
      pending={update.isPending}
      error={update.error}
    >
      <TextField
        label={t("git.repo.branch")}
        description={t("git.repo.branchHint", { name: repo.default_branch })}
        placeholder={repo.default_branch}
        maxLength={255}
        autoComplete="off"
        autoCapitalize="none"
        spellCheck={false}
        value={branch}
        onChange={(event) => setBranch(event.target.value)}
      />
    </Form>
  );
}
