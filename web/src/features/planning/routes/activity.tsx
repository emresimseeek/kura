import { useNavigate, useSearch } from "@tanstack/react-router";
import { History } from "lucide-react";
import { type ReactNode, useState } from "react";
import { type ReportPeriod, useActivity, useReport } from "@/api/activity";
import { useFindUser } from "@/api/members";
import { useProjects } from "@/api/projects";
import { Choice } from "@/components/choice";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { ScrollArea, Toolbar } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { UserPicker } from "@/components/user-picker";
import { TopBar, useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { formatDateTime, toDay } from "@/lib/format";
import { useActivityText } from "../activity-text";
import { DayGroups } from "../day-groups";
import { EntryRow } from "../entry-row";
import type { ActivitySearch } from "../search";
import {
  activityBarClass,
  activityPeriodClass,
  activityPersonClass,
  activityProjectClass,
  EntriesSkeleton,
} from "../skeletons";
import { Summary } from "../summary";

/** /w/$slug/activity: what happened while the person was away, and every single change. */
export default function ActivityRoute() {
  const workspace = useWorkspace();
  const address: ActivitySearch = useSearch({ strict: false });
  const { view, project, person, since } = address;
  const navigate = useNavigate();
  const projects = useProjects(workspace.id);

  const change = (next: ActivitySearch) =>
    void navigate({
      to: ".",
      search: (current: object) => ({ ...current, ...next }),
      replace: true,
    });
  const clear = (project || person) && (
    <Button variant="outline" onClick={() => change({ project: undefined, person: undefined })}>
      {t("planning.clearFilters")}
    </Button>
  );

  return (
    <>
      <TopBar title={t("common.nav.activity")} />
      <Toolbar>
        <div className={activityBarClass}>
          <ToggleGroup
            type="single"
            variant="outline"
            spacing={0}
            value={view ?? "summary"}
            onValueChange={(next) => next && change({ view: next === "all" ? "all" : undefined })}
            aria-label={t("planning.activity.view")}
          >
            <ToggleGroupItem value="summary">{t("planning.activity.summary")}</ToggleGroupItem>
            <ToggleGroupItem value="all">{t("planning.activity.all")}</ToggleGroupItem>
          </ToggleGroup>
          <Choice
            className={activityProjectClass}
            label={t("planning.project")}
            value={project ?? "all"}
            onChange={(value) => change({ project: value === "all" ? undefined : value })}
            options={[
              { value: "all", label: t("planning.search.allProjects") },
              ...(projects.data ?? []).map((item) => ({ value: item.id, label: item.name })),
            ]}
          />
          <UserPicker
            className={activityPersonClass}
            workspaceId={workspace.id}
            label={t("planning.activity.person")}
            noneLabel={t("planning.activity.everybody")}
            value={person ?? null}
            onChange={(id) => change({ person: id ?? undefined })}
          />
          {!view && <Period address={address} onChange={(next) => change({ since: next })} />}
        </div>
      </Toolbar>
      <ScrollArea tabIndex={-1} className="pb-(--gutter)">
        {view ? (
          <AllChanges projectId={project} personId={person} clear={clear} />
        ) : (
          <Summary period={since ?? "visit"} projectId={project} personId={person} clear={clear} />
        )}
      </ScrollArea>
    </>
  );
}

/** "2026-03-02T18:00" in local time, as a field for a time wants it. */
const fieldTime = (time: number) => {
  const date = new Date(time);
  return `${toDay(date)}T${date.toTimeString().slice(0, 5)}`;
};

const day = 24 * 60 * 60_000;
/** As far back as the server looks. */
const longest = 31 * day;

/** From when the summary tells. */
function Period({
  address: { since, project, person },
  onChange,
}: {
  address: ActivitySearch;
  onChange: (since: ActivitySearch["since"]) => void;
}) {
  const workspace = useWorkspace();
  const period: ReportPeriod = since ?? "visit";
  const { data } = useReport(workspace.id, period, { project_id: project, person_id: person });
  const [opened] = useState(Date.now);
  // Yesterday evening, for whoever left then.
  const evening = () => new Date(Date.now() - day).setHours(18, 0, 0, 0);

  return (
    <div className="contents @3xl:ml-auto @3xl:flex @3xl:items-center @3xl:gap-2">
      {period === "visit" && data && (
        <span className="mr-1 text-muted-foreground text-xs tabular-nums @max-4xl:hidden">
          {formatDateTime(data.since)}
        </span>
      )}
      {typeof period === "number" && (
        <Input
          key="time"
          type="datetime-local"
          aria-label={t("planning.report.time")}
          className="w-auto @max-3xl:order-2 @max-3xl:col-span-2 @max-3xl:w-full"
          defaultValue={fieldTime(period)}
          min={fieldTime(opened - longest)}
          max={fieldTime(opened)}
          onChange={({ target }) => {
            const time = new Date(target.value).getTime();
            if (target.validity.valid && Number.isFinite(time)) onChange(time);
          }}
        />
      )}
      <Choice
        className={activityPeriodClass}
        label={t("planning.report.period")}
        value={typeof period === "number" ? "time" : period}
        onChange={(next) =>
          onChange(next === "visit" ? undefined : next === "time" ? evening() : next)
        }
        options={[
          { value: "visit", label: t("planning.report.sinceVisit") },
          { value: "today", label: t("planning.today") },
          { value: "day", label: t("planning.report.lastDay") },
          { value: "week", label: t("planning.report.lastWeek") },
          { value: "time", label: t("planning.report.sinceTime") },
        ]}
      />
    </div>
  );
}

/** Every change of issues and pages, newest first. */
function AllChanges({
  projectId,
  personId,
  clear,
}: {
  projectId: string | undefined;
  personId: string | undefined;
  clear: ReactNode;
}) {
  const workspace = useWorkspace();
  const activity = useActivity(workspace.id, projectId, personId);
  const entries = activity.data?.pages.flat() ?? [];
  const findUser = useFindUser(workspace.id);
  const describe = useActivityText(workspace.id);

  return (
    <>
      {activity.isPending && <EntriesSkeleton />}
      {activity.isError && (
        <ErrorState error={activity.error} onRetry={() => void activity.refetch()} />
      )}
      {activity.data && entries.length === 0 && (
        <EmptyState
          icon={History}
          title={t("planning.activity.emptyTitle")}
          description={t("planning.activity.emptyDescription")}
          action={clear}
        />
      )}
      <DayGroups items={entries} time={(entry) => entry.event.created_at}>
        {(entry) => (
          <li key={entry.event.id}>
            <EntryRow entry={entry} actor={findUser(entry.event.actor_id)} text={describe(entry)} />
          </li>
        )}
      </DayGroups>
      {activity.hasNextPage && (
        <div className="flex justify-center p-3">
          <Button
            variant="outline"
            pending={activity.isFetchingNextPage}
            onClick={() => void activity.fetchNextPage()}
          >
            {t("planning.inbox.more")}
          </Button>
        </div>
      )}
    </>
  );
}
