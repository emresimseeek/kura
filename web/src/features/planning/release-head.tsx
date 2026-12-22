import { Link } from "@tanstack/react-router";
import { CalendarDays, ExternalLink } from "lucide-react";
import { type FormEvent, useId, useState } from "react";
import { useReleaseRepo } from "@/api/git";
import { type usePlanRelease, useSaveRelease } from "@/api/planning";
import { canManageProject, canWriteProject } from "@/api/projects";
import type { Release } from "@/api/types";
import { DatePicker } from "@/components/date-picker";
import { FormError } from "@/components/error-state";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { useProject, useWorkspace } from "@/features/shell";
import { useToday } from "@/hooks/use-today";
import { t } from "@/i18n";
import { formatDay, parseDay } from "@/lib/format";
import { cn } from "@/lib/utils";
import { IssueProgress } from "./progress";
import { gitPlace, ownTitle } from "./release-code";
import { nextName, nextRelease } from "./release-data";
import { ShipReleaseDialog } from "./release-dialogs";
import { ReleaseMenu } from "./release-menu";
import { EditNotes } from "./release-notes";
import { factLinkClass, Head, mainAction } from "./release-parts";

/** A name for a button, or "" when it is too long for one. */
export function shortName(name: string) {
  const short = name.trim();
  return short.length > 16 ? "" : short;
}

/** The day of a planned release and how far away it is. Late ones say so. */
function PlannedDay({
  day,
  onChange,
}: {
  day: string | null;
  /** Without it the day can only be read. */
  onChange?: (day: string | null) => void;
}) {
  const today = useToday();
  const label = t("planning.release.date");
  const days = day ? Math.round((+parseDay(day) - +parseDay(today)) / 86_400_000) : 0;
  const away =
    days < 0
      ? t("planning.release.daysLate", { count: -days })
      : days === 0
        ? t("planning.release.dayToday")
        : t("planning.release.daysLeft", { count: days });
  const text = day ? (
    <>
      {formatDay(day)}
      <span className={cn("font-normal", days < 0 ? "text-destructive" : "text-muted-foreground")}>
        {away}
      </span>
    </>
  ) : (
    t(onChange ? "planning.release.setDate" : "planning.release.noDate")
  );
  if (!onChange) {
    return (
      <span
        className={cn("flex items-center gap-1.5 tabular-nums", !day && "text-muted-foreground")}
      >
        {text}
      </span>
    );
  }
  return (
    <DatePicker
      label={label}
      value={day}
      onChange={onChange}
      trigger={
        <Button
          type="button"
          variant="ghost"
          edge="start"
          aria-label={day ? `${label}: ${formatDay(day)}, ${away}` : t("planning.release.setDate")}
          // Its text ends 11 px before its box, which the gap to the next fact would count too.
          className={cn("-mr-[11px] font-normal tabular-nums", !day && "text-muted-foreground")}
        >
          <CalendarDays aria-hidden="true" className="text-muted-foreground" />
          {text}
        </Button>
      }
    />
  );
}

/** What was entered for the next version, as long as it is not created. */
export interface VersionDraft {
  /** Null while the suggested name stands there. */
  name: string | null;
  day: string | null;
  /** Finished issues that stay out of it. */
  leftOut: ReadonlySet<string>;
}

/** The next version before it is written down: a name to accept, and what is finished for it. */
export function NewVersion({
  releases,
  finished,
  without,
  draft,
  onChange,
  plan,
}: {
  releases: Release[];
  /** How many finished issues are in no release. */
  finished: number;
  /** Those of them that stay out of it. */
  without: string[];
  draft: VersionDraft;
  onChange: (draft: VersionDraft) => void;
  plan: ReturnType<typeof usePlanRelease>;
}) {
  const year = Number(useToday().slice(0, 4));
  const id = useId();
  const name =
    draft.name ??
    nextName(
      releases.map((release) => release.name),
      year,
    );
  const short = shortName(name) || t("planning.release.word");
  const count = finished - without.length;
  const submit = (event: FormEvent) => {
    event.preventDefault();
    plan.mutate({
      name: name.trim(),
      release_date: draft.day ?? "",
      ...(count > 0 && { add_done: true, remove: without }),
    });
  };
  return (
    <form onSubmit={submit} className="grid grid-cols-1 gap-2">
      <Head
        stacked
        name={
          <>
            <label htmlFor={id} className="sr-only">
              {t("planning.release.nameLabel")}
            </label>
            <Input
              id={id}
              value={name}
              maxLength={80}
              required
              autoComplete="off"
              placeholder={t("planning.release.nameLabel")}
              className="h-9 max-w-72 font-semibold text-lg placeholder:font-normal @max-xl:max-w-none md:text-lg"
              onChange={(event) => onChange({ ...draft, name: event.target.value })}
            />
          </>
        }
        facts={<PlannedDay day={draft.day} onChange={(day) => onChange({ ...draft, day })} />}
        actions={
          <Button
            type="submit"
            pending={plan.isPending}
            disabled={!name.trim()}
            className={mainAction}
          >
            {count > 0
              ? t("planning.release.createWith", { name: short, count })
              : t("planning.release.createNamed", { name: short })}
          </Button>
        }
      />
      <FormError error={plan.error} messages={{ exists: t("planning.release.nameTaken") }} />
    </form>
  );
}

/** A version with its facts and what can be done with it. The same on the list and on its page. */
export function ReleaseHead({
  release,
  releases,
  page = false,
  onShipped,
  onDeleted,
}: {
  release: Release;
  /** All of the project. */
  releases: Release[];
  /** On its own page the name is the heading of the screen, elsewhere it leads there. */
  page?: boolean;
  /** The button that did it is gone then. */
  onShipped?: () => unknown;
  onDeleted?: () => unknown;
}) {
  const workspace = useWorkspace();
  const project = useProject();
  const writable = canWriteProject(project);
  const [shipping, setShipping] = useState(false);
  const planned = release.state === "planned";
  const short = shortName(release.name);
  const title = ownTitle(release);
  return (
    <>
      <Head
        stacked={planned && writable}
        name={
          page ? (
            <span className="min-w-0">
              {/* As high as the line of the buttons, so that both have one center. */}
              <h1 className="break-words py-1 font-semibold text-lg">{release.name}</h1>
              {title && <p className="break-words text-muted-foreground">{title}</p>}
            </span>
          ) : (
            <h2 className="relative flex min-w-0 grow py-1 font-semibold text-lg">
              <Link
                to="/w/$slug/p/$projectKey/releases/$releaseId"
                params={{ slug: workspace.slug, projectKey: project.key, releaseId: release.id }}
                className="line-clamp-2 break-words rounded-sm pointer-coarse:after:absolute pointer-coarse:after:inset-x-0 pointer-coarse:after:-inset-y-1 underline-offset-4 outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring"
              >
                {release.name}
              </Link>
            </h2>
          )
        }
        facts={
          planned ? (
            <PlannedFacts release={release} releases={releases} />
          ) : (
            <ShippedFacts release={release} />
          )
        }
        actions={
          writable && (
            <>
              {!planned && <EditNotes release={release} />}
              <ReleaseMenu
                release={release}
                releases={releases}
                onDeleted={onDeleted}
                className={cn(planned && "@max-xl:pull-end")}
              />
              {planned && (
                <Button className={mainAction} onClick={() => setShipping(true)}>
                  {short
                    ? t("planning.release.shipNamed", { name: short })
                    : t("planning.release.ship")}
                </Button>
              )}
            </>
          )
        }
      />
      {shipping && (
        <ShipReleaseDialog
          release={release}
          releases={releases}
          onShipped={onShipped}
          onClose={() => setShipping(false)}
        />
      )}
    </>
  );
}

function PlannedFacts({ release, releases }: { release: Release; releases: Release[] }) {
  const project = useProject();
  const save = useSaveRelease(project.workspace_id, project.id);
  const setDay = (day: string | null) =>
    save.mutate({ id: release.id, input: { release_date: day ?? "" } });
  return (
    <>
      <PlannedDay
        day={release.release_date}
        onChange={canWriteProject(project) ? setDay : undefined}
      />
      {release.issue_count > 0 && (
        <IssueProgress single done={release.done_count} total={release.issue_count} />
      )}
      {nextRelease(releases)?.id === release.id && <JoinsByItself />}
      <GitFacts release={release} />
    </>
  );
}

function ShippedFacts({ release }: { release: Release }) {
  const day = release.release_date && formatDay(release.release_date);
  const state = release.state === "archived" ? "archived" : "released";
  return (
    <>
      <span className="text-muted-foreground">
        {state === "released" && day
          ? t("planning.release.releasedOn", { date: day })
          : t(`planning.release.${state}`)}
      </span>
      {state === "archived" && day && <span className="text-muted-foreground">{day}</span>}
      <span className="text-muted-foreground">
        {t("planning.release.issueCount", { count: release.issue_count })}
      </span>
      <GitFacts release={release} />
    </>
  );
}

/** What GitHub has of the version. Nothing in a project that follows no repository. */
function GitFacts({ release }: { release: Release }) {
  const project = useProject();
  const repo = useReleaseRepo(project.id);
  const place = gitPlace(release, repo);
  const { git } = release;
  if (!place) return null;
  return (
    <>
      {git?.prerelease && (
        <span className="text-muted-foreground">{t("planning.release.prerelease")}</span>
      )}
      {place === "missing" || place === "gone" || !git ? (
        <span className="text-muted-foreground">
          {t(place === "gone" ? "planning.release.gitHubGone" : "planning.release.gitHubNotYet")}
        </span>
      ) : (
        <a
          href={git.url}
          target="_blank"
          rel="noreferrer"
          className={cn(factLinkClass, "inline-flex min-w-0 items-center gap-1")}
        >
          <span className="truncate">
            {place === "draft"
              ? t("planning.release.gitHubDraft")
              : git.tag === release.name
                ? t("planning.release.gitHub")
                : t("planning.release.gitHubTag", { tag: git.tag })}
          </span>
          <ExternalLink aria-hidden="true" className="size-3.5 shrink-0" />
        </a>
      )}
    </>
  );
}

/** Says that finished issues join by themselves, where that is so. Leads to the switch. */
function JoinsByItself() {
  const workspace = useWorkspace();
  const project = useProject();
  if (!project.release_auto) return null;
  const text = t("planning.release.next");
  if (!canManageProject(project)) return <span className="text-muted-foreground">{text}</span>;
  return (
    <Link
      to="/settings/w/$slug/p/$projectKey/releases"
      params={{ slug: workspace.slug, projectKey: project.key }}
      className={factLinkClass}
    >
      {text}
    </Link>
  );
}
