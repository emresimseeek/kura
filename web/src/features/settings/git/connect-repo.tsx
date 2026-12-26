import { ChevronDown, CircleAlert, Lock } from "lucide-react";
import { useState } from "react";
import { useConnectRepo, useGitRepoChoices, useRepoPreview } from "@/api/git";
import type { GitAccount, GitRepoChoice, ProjectRepo, RepoPreview } from "@/api/types";
import { FormError } from "@/components/error-state";
import { StatusIcon } from "@/components/issue-icons";
import { Line, Waiting } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { Field, FieldDescription, FieldLabel } from "@/components/ui/field";
import { OptionPicker } from "@/features/issues/picker";
import { useProject, useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { CheckRow, Form, SelectField } from "../components/form";

/** The statuses that a pull request can move its issues to. */
export function useStatusOptions() {
  return [
    { value: "", label: t("git.repo.leave") },
    ...useProject().statuses.map((status) => ({
      value: status.id,
      label: (
        <span className="flex min-w-0 items-center gap-2">
          <StatusIcon status={status} decorative />
          <span className="truncate">{status.name}</span>
        </span>
      ),
    })),
  ];
}

/** Connects a repository to the project. Before that it says what will happen. */
export function ConnectRepoForm({
  accounts,
  repos,
  onDone,
}: {
  accounts: GitAccount[];
  repos: ProjectRepo[];
  onDone: () => void;
}) {
  const workspace = useWorkspace();
  const project = useProject();
  const [accountId, setAccountId] = useState(accounts[0]?.id);
  const account = accounts.find((item) => item.id === accountId);
  const [repo, setRepo] = useState<GitRepoChoice | null>(null);
  const choices = useGitRepoChoices(workspace.id, accountId);
  const chosen =
    repo && accountId ? { account_id: accountId, external_id: repo.external_id } : null;
  const preview = useRepoPreview(project.id, chosen);
  const connect = useConnectRepo(workspace.id, project.id);
  const statuses = useStatusOptions();
  // A repository whose account was disconnected can be chosen again.
  const working = repos.filter((item) => item.account_state !== null);
  const giver = working.find((item) => item.follows_releases && item.name !== repo?.name);
  const [follow, setFollow] = useState(true);
  const [past, setPast] = useState(true);
  const [opened, setOpened] = useState<string | null>(null);
  const [merged, setMerged] = useState<string | null>(null);
  const openedTo = opened ?? preview.data?.opened_status_id ?? "";
  const mergedTo = merged ?? preview.data?.merged_status_id ?? "";
  const follows = follow && !giver;

  const options = (choices.data ?? [])
    .filter((item) => !working.some((other) => other.name === item.name))
    .map((item) => ({
      value: String(item.external_id),
      label: item.name,
      icon: item.private ? (
        <Lock aria-hidden="true" className="text-muted-foreground" />
      ) : (
        <span className="size-4 shrink-0" />
      ),
    }));

  return (
    <Form
      onSubmit={async () => {
        if (!chosen) return;
        await connect.mutateAsync({
          ...chosen,
          follows_releases: follows,
          take_past: follows && past,
          opened_status_id: openedTo,
          merged_status_id: mergedTo,
        });
        onDone();
      }}
      submitLabel={t("git.form.connect")}
      pending={connect.isPending}
      error={connect.error}
      disabled={!preview.data}
    >
      {accounts.length > 1 && (
        <SelectField
          label={t("git.repo.account")}
          value={accountId ?? ""}
          options={accounts.map((item) => ({
            value: item.id,
            label: item.kind === "token" ? `${item.name} (${t("git.token")})` : item.name,
          }))}
          onChange={(next) => {
            setAccountId(next);
            setRepo(null);
          }}
        />
      )}
      <Field>
        <FieldLabel asChild>
          <span>{t("git.repo.repository")}</span>
        </FieldLabel>
        <OptionPicker
          wide
          label={t("git.repo.repository")}
          options={options}
          value={repo ? [String(repo.external_id)] : []}
          emptyText={choices.isPending ? t("common.loading") : t("git.repo.none")}
          onChange={([next]) => {
            setRepo(choices.data?.find((item) => String(item.external_id) === next) ?? null);
            setOpened(null);
            setMerged(null);
            connect.reset();
          }}
          trigger={
            <Button
              type="button"
              variant="outline"
              className="w-full justify-between font-normal"
              aria-label={`${t("git.repo.repository")}: ${repo?.name ?? t("common.none")}`}
            >
              <span className="truncate">{repo?.name ?? t("git.repo.choose")}</span>
              <ChevronDown aria-hidden="true" className="text-muted-foreground" />
            </Button>
          }
        />
        <FormError error={choices.error} />
        {!repo && account?.install_url && (
          <FieldDescription>
            <a href={account.install_url} target="_blank" rel="noreferrer">
              {t("git.repo.missing")}
            </a>
          </FieldDescription>
        )}
      </Field>
      {chosen && (
        <>
          <FormError error={preview.error} />
          {preview.data ? (
            <Found preview={preview.data} takes={follows && past} />
          ) : (
            preview.isPending && (
              <Waiting>
                <Line width="70%" />
              </Waiting>
            )
          )}
          <div className="grid gap-3">
            <CheckRow
              label={t("git.repo.follow")}
              description={
                giver ? t("git.repo.followOther", { name: giver.name }) : t("git.repo.followHint")
              }
              checked={follows}
              disabled={giver !== undefined}
              onChange={setFollow}
            />
            {follows && (
              <CheckRow
                label={t("git.repo.past")}
                description={t("git.repo.pastHint")}
                checked={past}
                onChange={setPast}
              />
            )}
          </div>
          <SelectField
            label={t("git.repo.opened")}
            value={openedTo}
            options={statuses}
            onChange={setOpened}
          />
          <SelectField
            label={t("git.repo.merged")}
            value={mergedTo}
            options={statuses}
            onChange={setMerged}
          />
        </>
      )}
    </Form>
  );
}

function Found({ preview, takes }: { preview: RepoPreview; takes: boolean }) {
  const { releases, matched, added, drafts, prereleases } = preview;
  const found =
    releases === 0
      ? [t("git.repo.found.none")]
      : [
          t(`git.repo.found.${preview.release_source}`, { count: releases }),
          matched > 0 && t("git.repo.matched", { count: matched }),
          takes && added > 0 && t("git.repo.added", { count: added }),
          drafts > 0 && t("git.repo.drafts", { count: drafts }),
          prereleases > 0 && t("git.repo.prereleases", { count: prereleases }),
        ];
  return (
    <div role="status" className="grid gap-2">
      <p>{found.filter(Boolean).join(" ")}</p>
      {preview.wider_readers && (
        <p className="flex items-start gap-1.5">
          <CircleAlert aria-hidden="true" className="mt-0.5 size-4 shrink-0" />
          {t("git.repo.wider")}
        </p>
      )}
    </div>
  );
}
