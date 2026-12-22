import { ChevronDown, ChevronRight, Link2 } from "lucide-react";
import { type ReactNode, useMemo, useState } from "react";
import { toast } from "sonner";
import { useLinkChange, useReleaseCode, useReleaseRepo, useUnlinkChange } from "@/api/git";
import type { CodeChange, CodeIssue, Issue, Release, ReleaseCode } from "@/api/types";
import { ErrorState } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { StatusIcon } from "@/components/issue-icons";
import { BuildMark, ChangeIcon, changeName } from "@/features/issue-extras";
import { type IssueChoice, IssuePicker, PanelLink } from "@/features/issues";
import { useProject } from "@/features/shell";
import { changeLink, issueGroup, releaseHead, useFocusNext } from "@/hooks/use-focus-next";
import { t } from "@/i18n";
import { formatNumber } from "@/lib/format";
import { cn } from "@/lib/utils";
import { useKeptState } from "./kept";
import { type CodeParts, codeParts } from "./release-code";
import { Fold, ShowAll } from "./release-issue-group";
import { factLinkClass, issueRowClass } from "./release-parts";

/** The code of a release as its screens need it. */
export interface KnownCode extends CodeParts {
  code: ReleaseCode;
}

interface LoadedCode {
  known?: KnownCode;
  waiting: boolean;
  /** Stays while it is asked for again, so that its button keeps its place and the focus. */
  error: unknown;
  retrying: boolean;
  retry: () => void;
}

/**
 * The code of a release, or without one what came since the last. waiting is true until it is known
 * whether there is any, so that nothing comes in between what already stands there. After that it
 * stays false for this release, because what stands there must not go away again. A project without
 * a repository has none and is asked no further.
 */
export function useCode(
  release: Release | undefined,
  leftOut: boolean,
  /** False while it is not known yet which release it is about. */
  ready = true,
): LoadedCode {
  const project = useProject();
  const repo = useReleaseRepo(project.id);
  // What came out keeps its code when the repository is disconnected.
  const wanted = repo === undefined ? undefined : repo !== null || (release?.change_count ?? 0) > 0;
  const query = useReleaseCode(project.id, release?.id, ready && wanted === true);
  const code = wanted ? query.data : undefined;
  const id = release?.id ?? null;
  const known = useMemo(
    () => code && code.state !== "none" && { code, ...codeParts(code, id, leftOut) },
    [code, id, leftOut],
  );
  const focusNext = useFocusNext();
  // Undefined until something stands there.
  const [stands, setStands] = useState<string | null>();
  const waiting =
    !ready || (stands !== id && (wanted === undefined || (wanted && query.isPending)));
  if (!waiting && stands !== id) setStands(id);
  const [failure, setFailure] = useState<unknown>(null);
  if (query.error && query.error !== failure) setFailure(query.error);
  return {
    known: known || undefined,
    waiting,
    error: wanted && !query.data ? (query.error ?? (query.isFetching ? failure : null)) : null,
    retrying: query.isFetching,
    retry: () => {
      // The button goes away once the code is there.
      focusNext(issueGroup, releaseHead);
      void query.refetch();
    },
  };
}

const link =
  "relative z-1 rounded-sm underline-offset-4 outline-none hover:text-foreground hover:underline focus-visible:ring-2 focus-visible:ring-ring";
const quiet = "shrink-0 text-muted-foreground text-xs tabular-nums";

/** How many of them stand in a row. The issue itself has all. */
const firstRefs = 2;

/** The pull requests and commits of one issue at the end of its row. Those on their way say so. */
function ChangeRefs({ changes }: { changes: CodeChange[] }) {
  const more = changes.length - firstRefs;
  const failed = changes.some(
    ({ state, build_state }) => state !== "merged" && build_state === "failed",
  );
  return (
    <span className={cn(quiet, "flex items-center gap-2", !failed && "@max-xl:hidden")}>
      {failed && <BuildMark state="failed" compact />}
      {changes.slice(0, firstRefs).map((change) => (
        <a
          key={change.id}
          href={change.url}
          target="_blank"
          rel="noreferrer"
          title={change.title}
          className={cn(link, "inline-flex items-center gap-1 @max-xl:hidden [&_svg]:size-3.5")}
        >
          {change.state !== "merged" && <ChangeIcon change={change} />}
          {change.state !== "merged" && (
            <span className="sr-only">{t(`extras.pr.${change.state}`)} </span>
          )}
          {changeName(change)}
        </a>
      ))}
      <More count={more} className="@max-xl:hidden" />
    </span>
  );
}

/** How many of them the row leaves out. */
function More({ count, className }: { count: number; className?: string }) {
  if (count <= 0) return null;
  return (
    <span className={className} title={t("extras.code.more", { count })}>
      +{formatNumber(count)}
    </span>
  );
}

/** What the code says about an issue of the release: where it is, or that something does not fit. */
export function codeFact(known: KnownCode, issue: Issue, releases: Release[]) {
  const early = known.code.comes_with.find((item) => item.issue_id === issue.id);
  const changes = known.byIssue.get(issue.id);
  const out =
    early && releases.some(({ id, state }) => id === early.release.id && state !== "planned");
  return (
    <>
      {early && (
        <span className="shrink-0 text-xs">
          {t(out ? "planning.release.cameWith" : "planning.release.comesWith", {
            name: early.release.name,
          })}
        </span>
      )}
      {changes && <ChangeRefs changes={changes} />}
      {!changes && !early && known.code.no_code.includes(issue.id) && (
        <span className="shrink-0 text-xs">{t("planning.release.noCode")}</span>
      )}
    </>
  );
}

/** The columns of Changes. With little room the rows have none and are only title and end. */
const sharedColumns = "@xl:col-span-full @xl:grid @xl:grid-cols-subgrid";

/** Around lists of changes: each part of a row is as wide as the widest of all their rows. */
function Changes({ ends, children }: { ends: boolean; children: ReactNode }) {
  return (
    <div
      className={cn(
        "@xl:grid @xl:gap-x-2 @xl:*:col-span-full",
        ends
          ? "@xl:grid-cols-[auto_auto_minmax(0,1fr)_auto_auto]"
          : "@xl:grid-cols-[auto_auto_minmax(0,1fr)_auto]",
      )}
    >
      {children}
    </div>
  );
}

/** One pull request or commit. Its title leads to GitHub, and at the end stands where it belongs. */
function ChangeRow({
  change,
  writable,
  ends,
  onLinked,
}: {
  change: CodeChange;
  writable: boolean;
  /** Whether rows of this list end with an issue. */
  ends: boolean;
  onLinked: () => void;
}) {
  const project = useProject();
  const linkChange = useLinkChange();
  const unlink = useUnlinkChange();
  const name = changeName(change);
  const choose = (issue: IssueChoice | null) => {
    if (!issue) return;
    const input = { change: change.id, issue: issue.id };
    linkChange.mutate(input, {
      onSuccess: () => {
        onLinked();
        toast.success(t("planning.release.linked", { name, key: issue.key }), {
          action: {
            label: t("issues.action.undo"),
            onClick: () => unlink.mutate(input),
          },
        });
      },
    });
  };
  return (
    <li className={cn(issueRowClass, sharedColumns)}>
      <span className="flex size-4 shrink-0 items-center justify-center text-muted-foreground *:size-4">
        <ChangeIcon change={change} plain />
      </span>
      <span className="min-w-16 shrink-0 text-muted-foreground text-xs tabular-nums @max-xl:hidden">
        {name}
      </span>
      <a
        href={change.url}
        target="_blank"
        rel="noreferrer"
        data-change={change.id}
        className="min-w-0 flex-1 truncate rounded-md outline-none after:absolute after:inset-0 after:rounded-md focus-visible:after:ring-2 focus-visible:after:ring-ring"
      >
        {change.title}
      </a>
      <span className="max-w-32 shrink-0 truncate text-right text-muted-foreground text-xs @max-xl:hidden">
        {change.author}
      </span>
      {ends && (
        <span className={cn(quiet, "flex justify-end gap-2 @xl:min-w-16")}>
          {change.issues.slice(0, firstRefs).map((issue) => (
            <PanelLink key={issue.id} issueKey={issue.key} title={issue.title} className={link}>
              {issue.key}
            </PanelLink>
          ))}
          <More count={change.issues.length - firstRefs} />
          {writable && change.issues.length === 0 && change.hidden_issues === 0 && (
            <IssuePicker
              label={t("planning.release.linkChange", { name })}
              query={{ project_id: project.id }}
              onSelect={choose}
              align="end"
              trigger={
                <IconButton
                  size="icon-xs"
                  edge="end"
                  label={t("planning.release.linkToIssue")}
                  aria-label={t("planning.release.linkChange", { name })}
                  disabled={linkChange.isPending}
                  className="relative z-1 text-muted-foreground hover:text-foreground pointer-coarse:after:absolute pointer-coarse:after:-inset-2.75"
                >
                  <Link2 aria-hidden="true" />
                </IconButton>
              }
            />
          )}
        </span>
      )}
    </li>
  );
}

function ChangeRows({
  name,
  label,
  changes,
  first,
  writable,
  ends,
}: {
  name: string;
  label: string;
  changes: CodeChange[];
  first: number;
  writable: boolean;
  /** As around them. */
  ends: boolean;
}) {
  const [all, setAll] = useKeptState(`${name}.all`, false);
  const focusNext = useFocusNext();
  // One or two more are no reason to ask.
  const cut = !all && changes.length > first + 2;
  const nextTo = (at: number) => changes[at + 1] ?? changes[at - 1];
  return (
    <>
      <ul aria-label={label} className={cn("pt-1", sharedColumns)}>
        {(cut ? changes.slice(0, first) : changes).map((change, at) => (
          <ChangeRow
            key={change.id}
            change={change}
            writable={writable}
            ends={ends}
            onLinked={() => {
              const next = nextTo(at);
              focusNext(...(next ? [changeLink(next.id)] : []), issueGroup);
            }}
          />
        ))}
      </ul>
      {cut && (
        <ShowAll
          count={changes.length}
          indented
          onShow={() => {
            setAll(true);
            const next = changes[first];
            if (next) focusNext(changeLink(next.id));
          }}
        />
      )}
    </>
  );
}

/** Bots change much and say little, so their changes stay folded below the others. */
function Updates({
  name,
  first,
  changes,
  ends,
}: {
  name: string;
  first: number;
  changes: CodeChange[];
  /** As around them. */
  ends: boolean;
}) {
  const [open, setOpen] = useKeptState(`${name}.updates`, false);
  const title = t("planning.release.updates");
  const Chevron = open ? ChevronDown : ChevronRight;
  return (
    <>
      <button
        type="button"
        aria-expanded={open}
        onClick={() => setOpen(!open)}
        className="flex h-9 w-full items-center gap-2 rounded-sm text-left text-muted-foreground outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring pointer-coarse:h-11"
      >
        <Chevron aria-hidden="true" className="size-4 shrink-0" />
        <span className="truncate">{title}</span>
        <span className="shrink-0 tabular-nums">{formatNumber(changes.length)}</span>
      </button>
      {open && (
        <ChangeRows
          name={`${name}.updates`}
          label={title}
          changes={changes}
          first={first}
          writable={false}
          ends={ends}
        />
      )}
    </>
  );
}

/** An issue whose code is in the release although it is not. */
function ElsewhereRow({ issue, changes }: { issue: CodeIssue; changes: CodeChange[] }) {
  const project = useProject();
  const status = project.statuses.find((status) => status.id === issue.status_id);
  return (
    <li className={issueRowClass}>
      <span className="flex size-4 shrink-0">{status && <StatusIcon status={status} />}</span>
      <span className="min-w-16 shrink-0 text-muted-foreground text-xs tabular-nums @max-xl:hidden">
        {issue.key}
      </span>
      <PanelLink
        issueKey={issue.key}
        className="min-w-0 flex-1 truncate rounded-md outline-none after:absolute after:inset-0 after:rounded-md focus-visible:after:ring-2 focus-visible:after:ring-ring"
      >
        {issue.title}
      </PanelLink>
      {issue.later && (
        <span className={quiet}>
          {t("planning.release.plannedFor", { name: issue.later.name })}
        </span>
      )}
      <ChangeRefs changes={changes} />
    </li>
  );
}

/** What is in the code and not among the issues of the release. */
export function CodeGroups({
  known,
  name,
  first = 50,
  folded,
  writable,
}: {
  known: KnownCode;
  /** Under which it is remembered what is open. */
  name: string;
  first?: number;
  folded: boolean;
  writable: boolean;
}) {
  const { loose, updates, elsewhere, hidden } = known;
  const title = t("planning.release.loose");
  const also = t("planning.release.elsewhere");
  return (
    <>
      {elsewhere.length + hidden.length > 0 && (
        <Fold
          name={`${name}.elsewhere`}
          title={also}
          count={elsewhere.length + hidden.length}
          folded={folded}
        >
          {elsewhere.length > 0 && (
            <ul aria-label={also} className="pt-1">
              {elsewhere.map((item) => (
                <ElsewhereRow key={item.issue.id} {...item} />
              ))}
            </ul>
          )}
          {hidden.length > 0 && (
            <Changes ends={false}>
              <ChangeRows
                name={`${name}.hidden`}
                label={also}
                changes={hidden}
                first={first}
                writable={false}
                ends={false}
              />
            </Changes>
          )}
        </Fold>
      )}
      {loose.length > 0 && (
        <Fold name={`${name}.loose`} title={title} count={loose.length} folded={folded}>
          <Changes ends={writable}>
            <ChangeRows
              name={`${name}.loose`}
              label={title}
              changes={loose}
              first={first}
              writable={writable}
              ends={writable}
            />
            {updates.length > 0 && (
              <Updates name={name} first={first} changes={updates} ends={writable} />
            )}
          </Changes>
        </Fold>
      )}
      {loose.length === 0 && updates.length > 0 && (
        <Fold
          name={`${name}.updates`}
          title={t("planning.release.updates")}
          count={updates.length}
          folded
        >
          <Changes ends={false}>
            <ChangeRows
              name={`${name}.updates`}
              label={t("planning.release.updates")}
              changes={updates}
              first={first}
              writable={false}
              ends={false}
            />
          </Changes>
        </Fold>
      )}
    </>
  );
}

/** Everything since the last version, while none is planned that it could belong to. */
export function CodeSince({
  loaded: { known, error, retrying, retry },
  first,
  writable,
}: {
  loaded: LoadedCode;
  first: number;
  writable: boolean;
}) {
  const project = useProject();
  if (error) return <CodeError error={error} retrying={retrying} onRetry={retry} />;
  if (!known) return null;
  const { code, updates } = known;
  const changes = code.changes.filter((change) => !updates.includes(change));
  const title = code.since
    ? t("planning.release.since", { tag: code.since })
    : t("planning.release.sinceStart");
  const name = `releases.${project.id}.since`;
  const ends = writable || changes.some((change) => change.issues.length > 0);
  if (code.changes.length === 0) return <CodeFacts code={code} />;
  const all = (
    <Fold name={name} title={title} count={code.changes.length}>
      <Changes ends={ends}>
        {changes.length > 0 && (
          <ChangeRows
            name={name}
            label={title}
            changes={changes}
            first={first}
            writable={writable}
            ends={ends}
          />
        )}
        {updates.length > 0 && <Updates name={name} first={first} changes={updates} ends={ends} />}
      </Changes>
    </Fold>
  );
  return (
    <>
      {all}
      {/* The heading has the number, unless there is more. */}
      <CodeFacts code={code} counted={code.state === "cut"} />
    </>
  );
}

function countText({ since, state, changes }: ReleaseCode): string | undefined {
  const count = changes.length;
  if (state === "waiting" || state === "unrelated" || state === "later") return undefined;
  if (state === "cut") {
    return since
      ? t("planning.release.changesMore", { count, tag: since })
      : t("planning.release.changesAllMore", { count });
  }
  return since
    ? t("planning.release.changes", { count, tag: since })
    : t("planning.release.changesAll", { count });
}

/** One line about the code: how much it is, how its build ended, and the way to GitHub. */
export function CodeFacts({ code, counted = true }: { code: ReleaseCode; counted?: boolean }) {
  const count = counted ? countText(code) : undefined;
  if (!count && !code.build_state && !code.compare_url) return null;
  return (
    <p className="flex min-h-5 flex-wrap items-center gap-x-6 gap-y-2 text-muted-foreground tabular-nums">
      {count && <span>{count}</span>}
      <BuildMark state={code.build_state} url={code.build_url} className="text-sm" />
      {code.compare_url && (
        <a href={code.compare_url} target="_blank" rel="noreferrer" className={factLinkClass}>
          {t("planning.release.compare")}
        </a>
      )}
    </p>
  );
}

/** Stands in the place of the code when it cannot be loaded. The issues are there all the same. */
export function CodeError(props: { error: unknown; retrying: boolean; onRetry: () => void }) {
  return <ErrorState {...props} className="py-4" />;
}
