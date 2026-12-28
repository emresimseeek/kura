import { Link } from "@tanstack/react-router";
import {
  CircleAlert,
  CircleDot,
  ExternalLink,
  GitBranch,
  History,
  Inbox,
  Plus,
  RefreshCw,
  Trash2,
} from "lucide-react";
import { type ReactNode, useState } from "react";
import {
  useAddProjectRepoAddress,
  useDeleteProjectRepoAddress,
  useDisconnectRepo,
  useGitAccounts,
  useProjectRepoAddresses,
  useProjectRepos,
  useReadRepo,
  useUpdateRepo,
} from "@/api/git";
import { canWriteProject } from "@/api/projects";
import type { ProjectRepo, ReleaseSource, RepoChange } from "@/api/types";
import { canManageWorkspace } from "@/api/workspaces";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { EmptyState } from "@/components/empty-state";
import { IconButton } from "@/components/icon-button";
import { Section } from "@/components/layout";
import { RelativeTime } from "@/components/relative-time";
import { RowMenu } from "@/components/row-menu";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import { DropdownMenuItem, DropdownMenuSeparator } from "@/components/ui/dropdown-menu";
import { FieldGroup } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { useProject, useWorkspace } from "@/features/shell";
import { t, translateDetail } from "@/i18n";
import { errorMessage } from "@/lib/errors";
import { formatRelative } from "@/lib/format";
import { cn } from "@/lib/utils";
import { Form, Modal, SelectField, SwitchRow } from "../components/form";
import { Facts, Loaded } from "../components/layout";
import { switchRowClass } from "../components/measures";
import { ConnectRepoForm, useStatusOptions } from "../git/connect-repo";
import { TakeIssuesForm } from "../git/take-issues";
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
      howTo="code"
      description={notice}
      actions={
        offered && (
          <Button onClick={choose}>
            <Plus aria-hidden="true" className="bar-icon" />
            {t("git.repo.connect")}
          </Button>
        )
      }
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
      <RepoAddressesSection projectId={project.id} manage={manage} />
    </SettingsPage>
  );
}

/** Repository addresses (owner/name or URL on any host) used by wake hooks without GitHub. */
function RepoAddressesSection({ projectId, manage }: { projectId: string; manage: boolean }) {
  const query = useProjectRepoAddresses(projectId);
  const addAddress = useAddProjectRepoAddress(projectId);
  const deleteAddress = useDeleteProjectRepoAddress(projectId);
  const [address, setAddress] = useState("");
  const [error, setError] = useState<string | null>(null);

  const handleAdd = async (event: React.FormEvent) => {
    event.preventDefault();
    const clean = address.trim();
    if (!clean) return;
    setError(null);
    try {
      await addAddress.mutateAsync(clean);
      setAddress("");
    } catch (err) {
      setError(errorMessage(err));
    }
  };

  const handleRemove = async (id: string) => {
    setError(null);
    try {
      await deleteAddress.mutateAsync(id);
    } catch (err) {
      setError(errorMessage(err));
    }
  };

  return (
    <Section title={t("git.addresses.title")} description={t("git.addresses.hint")}>
      <div className="grid gap-3">
        {manage && (
          <form
            onSubmit={(event) => void handleAdd(event)}
            className="flex flex-wrap items-start gap-2"
          >
            <Input
              value={address}
              onChange={(event) => setAddress(event.target.value)}
              placeholder={t("git.addresses.placeholder")}
              aria-label={t("git.addresses.label")}
              maxLength={300}
              autoComplete="off"
              autoCapitalize="none"
              spellCheck={false}
              className="h-9 min-w-[200px] max-w-md flex-1 font-mono text-[12.5px]"
            />
            <Button
              type="submit"
              variant="outline"
              size="sm"
              className="h-9"
              pending={addAddress.isPending}
              disabled={!address.trim()}
            >
              <Plus aria-hidden="true" />
              {t("git.addresses.add")}
            </Button>
          </form>
        )}

        {error && (
          <p role="alert" className="text-destructive text-xs">
            {error}
          </p>
        )}

        {query.isError ? (
          <p role="alert" className="text-destructive text-xs">
            {errorMessage(query.error)}
          </p>
        ) : query.isPending ? null : query.data.length === 0 ? (
          <p className="text-muted-foreground text-[13px]">{t("git.addresses.empty")}</p>
        ) : (
          <ul className="divide-y border-t">
            {query.data.map((item) => (
              <li key={item.id} className="flex min-h-10 items-center gap-3 py-1.5 text-[13px]">
                <code className="min-w-0 flex-1 break-all font-mono text-[12.5px]">
                  {item.address}
                </code>
                {manage && (
                  <IconButton
                    label={t("git.addresses.remove", { address: item.address })}
                    edge="end"
                    pending={deleteAddress.isPending && deleteAddress.variables === item.id}
                    disabled={deleteAddress.isPending}
                    onClick={() => void handleRemove(item.id)}
                  >
                    <Trash2 aria-hidden="true" />
                  </IconButton>
                )}
              </li>
            ))}
          </ul>
        )}
      </div>
    </Section>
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
  const [open, setOpen] = useState<"branch" | "past" | "issues" | "disconnect" | null>(null);
  const close = () => setOpen(null);
  const { name, default_branch: main } = repo;
  const gone = repo.account_state === null;
  const trouble = troubleOf(repo);
  const past = pastOf(repo);
  const fixed = !manage || update.isPending;
  const change = (next: RepoChange) => update.mutate({ id: repo.id, ...next });
  // Declined issues can still be accepted, so the way there stays while nothing waits.
  const box = followedIssues(repo) && !repo.private && canWriteProject(project) && (
    <Link
      to="/w/$slug/p/$projectKey/from-github"
      params={{ slug: workspace.slug, projectKey: project.key }}
    >
      <Inbox aria-hidden="true" />
      {t("git.issues.box")}
    </Link>
  );

  return (
    <Section
      title={name}
      actions={
        !manage ? (
          box && (
            <Button variant="outline" size="sm" asChild>
              {box}
            </Button>
          )
        ) : (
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
              {!gone && followedIssues(repo) && !isTaking(repo) && (
                <DropdownMenuItem onSelect={() => setOpen("issues")}>
                  <CircleDot aria-hidden="true" />
                  {t("git.issues.takeMore")}
                </DropdownMenuItem>
              )}
              {box && <DropdownMenuItem asChild>{box}</DropdownMenuItem>}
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
          {repo.missing_permissions.length > 0 && (
            <p role="status" className="text-[var(--tag-amber)] text-xs">
              {t("git.missingPermissions", { permissions: repo.missing_permissions.join(", ") })}
              {repo.permissions_url && (
                <>
                  {" "}
                  <a
                    href={repo.permissions_url}
                    target="_blank"
                    rel="noreferrer"
                    className="underline underline-offset-2 hover:text-foreground"
                  >
                    {t("git.approveOnGitHub")}
                  </a>
                </>
              )}
            </p>
          )}
          {repo.missing_events.length > 0 && (
            <p role="status" className="text-[var(--tag-amber)] text-xs">
              {t("git.missingEvents", { events: repo.missing_events.join(", ") })}
              {repo.permissions_url && (
                <>
                  {" "}
                  <a
                    href={repo.permissions_url}
                    target="_blank"
                    rel="noreferrer"
                    className="underline underline-offset-2 hover:text-foreground"
                  >
                    {t("git.approveOnGitHub")}
                  </a>
                </>
              )}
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
          disabled={!manage || gone || giver !== undefined}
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
        <IssuesRow
          repo={repo}
          disabled={!manage || gone}
          onTake={() => setOpen("issues")}
          onChange={(follows_issues) => change({ follows_issues })}
        />
      </div>
      <Modal
        open={open === "issues"}
        onOpenChange={close}
        title={t(followedIssues(repo) ? "git.issues.takeMore" : "git.issues.take")}
        description={t("git.take.hint")}
        // Held at the top, so what one chooses from stays in place when the numbers arrive.
        className="top-4 translate-y-0 sm:top-[8dvh] sm:max-h-[84dvh]"
      >
        <TakeIssuesForm repo={repo} onDone={close} />
      </Modal>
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

/** Whether the project follows the issues of the repository, or did so before. */
const followedIssues = (repo: ProjectRepo) => repo.follows_issues || repo.issues_past !== "off";

const isTaking = ({ issues_past: past }: ProjectRepo) => past === "waiting" || past === "running";

/** The first time a dialog asks which issues come. After that a switch is enough. */
function IssuesRow({
  repo,
  disabled,
  onTake,
  onChange,
}: {
  repo: ProjectRepo;
  disabled: boolean;
  onTake: () => void;
  onChange: (follows: boolean) => void;
}) {
  if (followedIssues(repo)) {
    return (
      <SwitchRow
        label={t("git.issues.follow")}
        description={<span role="status">{issuesState(repo)}</span>}
        checked={repo.follows_issues}
        disabled={disabled}
        onChange={onChange}
      />
    );
  }
  return (
    // Where there is no room beside the text, the button stands below it.
    <div className={cn(switchRowClass, "@max-xl:flex-col @max-xl:gap-2")}>
      <div className="min-w-0">
        <p className="font-medium">{t("git.issues.follow")}</p>
        <p className="text-muted-foreground">{t("git.issues.followHint")}</p>
      </div>
      <Button variant="outline" disabled={disabled} onClick={onTake}>
        {t("git.issues.take")}
      </Button>
    </div>
  );
}

function issuesState(repo: ProjectRepo): string {
  const { issues_past: past, issues_done: done, issues_total: total } = repo;
  if (past === "waiting" || (past === "running" && total === 0)) return t("git.issues.starting");
  if (past === "running") return t("git.issues.running", { done, total });
  if (!repo.follows_issues) return t("git.issues.stopped");
  return done > 0 ? t("git.issues.done", { count: done }) : t("git.issues.following");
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
